package logic

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/imagegen"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// poolRetryDelay pauses after a failed generation so a broken generator
	// does not spin a core.
	poolRetryDelay = time.Second
	// maxAppPoolShards bounds demand-activated private-upload micro-ring shards.
	maxAppPoolShards = 16
	maxAppShardCap   = 8
)

var builtinPoolShards = []string{
	domain.BackgroundMixed,
	domain.BackgroundPhoto,
	domain.BackgroundProcedural,
}

type appShardKey struct {
	appID     int64
	version   int64
	mode      string
	noBuiltin bool
}

type appPoolShard struct {
	key    appShardKey
	src    imagegen.Source
	queues map[string]chan any
}

// puzzlePool keeps puzzles of every interactive kind generated ahead of time
// across all three built-in background modes ("mixed", "photo", "procedural")
// plus a bounded LRU micro-ring for apps with private uploaded photos. Each
// puzzle is handed out at most once.
type puzzlePool struct {
	perKind int
	builtin map[string]map[string]chan any
	need    chan struct{}

	mu            sync.Mutex
	appShards     []*appPoolShard
	appShardCount atomic.Int32
}

// StartPuzzlePool fills a multi-background sharded pool with the given number
// of background workers until ctx ends. perKind or workers <= 0 leaves the pool
// off and every puzzle is generated on demand.
func (g *Gateway) StartPuzzlePool(ctx context.Context, perKind, workers int) {
	if perKind <= 0 || workers <= 0 {
		return
	}
	p := &puzzlePool{
		perKind: perKind,
		builtin: make(map[string]map[string]chan any, len(builtinPoolShards)),
		need:    make(chan struct{}, workers),
	}
	for _, shard := range builtinPoolShards {
		capPerKind := perKind
		if shard != domain.BackgroundMixed {
			capPerKind = max(1, (perKind+1)/2)
		}
		qm := make(map[string]chan any, len(domain.InteractiveKinds))
		for _, k := range domain.InteractiveKinds {
			qm[k] = make(chan any, capPerKind)
		}
		p.builtin[shard] = qm
	}
	g.pool = p
	for range workers {
		go g.fillPool(ctx, p)
	}
}

func (p *puzzlePool) wake() {
	select {
	case p.need <- struct{}{}:
	default:
	}
}

// take returns a pooled puzzle from the default "mixed" shard if ready.
func (p *puzzlePool) take(kind string) (any, bool) {
	return p.takeBuiltin(domain.BackgroundMixed, kind)
}

func (p *puzzlePool) takeBuiltin(shard, kind string) (any, bool) {
	if p == nil {
		return nil, false
	}
	qm := p.builtin[shard]
	if qm == nil {
		return nil, false
	}
	select {
	case v := <-qm[kind]:
		p.wake()
		return v, true
	default:
		return nil, false
	}
}

// takeForApp serves from one of the three built-in shards when the app uses
// built-in backgrounds/procedural mode, or from a bounded per-(app, bgVersion)
// micro-ring shard when private uploaded photos are active.
func (p *puzzlePool) takeForApp(app *domain.App, kind string, resolveSrc func() imagegen.Source) (any, bool) {
	if p == nil || app == nil {
		return nil, false
	}
	if shard := app.Background.BuiltinShard(); shard != "" {
		if p.appShardCount.Load() > 0 {
			p.mu.Lock()
			p.appShards = slices.DeleteFunc(p.appShards, func(s *appPoolShard) bool {
				return s.key.appID == app.ID
			})
			p.appShardCount.Store(int32(len(p.appShards)))
			p.mu.Unlock()
		}
		return p.takeBuiltin(shard, kind)
	}
	key := appShardKey{
		appID:     app.ID,
		version:   app.Background.Version,
		mode:      app.Background.Mode,
		noBuiltin: app.Background.NoBuiltin,
	}

	p.mu.Lock()
	// Drop any stale background_version shards for this app immediately.
	p.appShards = slices.DeleteFunc(p.appShards, func(s *appPoolShard) bool {
		return s.key.appID == app.ID && s.key != key
	})
	p.appShardCount.Store(int32(len(p.appShards)))
	var entry *appPoolShard
	for i, s := range p.appShards {
		if s.key == key {
			entry = s
			if i > 0 {
				copy(p.appShards[1:i+1], p.appShards[0:i])
				p.appShards[0] = entry
			}
			break
		}
	}
	if entry != nil {
		if q, ok := entry.queues[kind]; ok {
			p.mu.Unlock()
			select {
			case v := <-q:
				p.wake()
				return v, true
			default:
				p.wake()
				return nil, false
			}
		}
	}
	p.mu.Unlock()

	// Resolve source outside p.mu so DB photo loading never blocks pool lookups.
	src := resolveSrc()
	shardCap := min(p.perKind, maxAppShardCap)

	p.mu.Lock()
	for _, s := range p.appShards {
		if s.key == key {
			entry = s
			break
		}
	}
	if entry == nil {
		entry = &appPoolShard{key: key, src: src, queues: make(map[string]chan any)}
		if len(p.appShards) >= maxAppPoolShards {
			p.appShards = p.appShards[:maxAppPoolShards-1]
		}
		p.appShards = append([]*appPoolShard{entry}, p.appShards...)
		p.appShardCount.Store(int32(len(p.appShards)))
	}
	if _, ok := entry.queues[kind]; !ok {
		entry.queues[kind] = make(chan any, shardCap)
	}
	p.mu.Unlock()
	p.wake()
	return nil, false
}

// short returns a kind whose queue still has room, or "" when all active
// shards are full.
func (p *puzzlePool) short() string {
	kind, _, _ := p.nextWork(nil)
	return kind
}

func (p *puzzlePool) nextWork(b *Backgrounds) (string, imagegen.Source, chan any) {
	for _, shard := range builtinPoolShards {
		qm := p.builtin[shard]
		for _, k := range domain.InteractiveKinds {
			if q := qm[k]; len(q) < cap(q) {
				return k, b.BuiltinSource(shard), q
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.appShards {
		for _, k := range domain.InteractiveKinds {
			if q, ok := s.queues[k]; ok && len(q) < cap(q) {
				return k, s.src, q
			}
		}
	}
	return "", imagegen.Source{}, nil
}

func (g *Gateway) fillPool(ctx context.Context, p *puzzlePool) {
	slots := g.slots()
	for {
		kind, src, dst := p.nextWork(g.Backgrounds)
		if kind == "" {
			select {
			case <-ctx.Done():
				return
			case <-p.need:
				continue
			}
		}
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		v, err := g.generate(kind, src)
		<-slots
		if err != nil {
			logx.Errorf("pool %s: %v", kind, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(poolRetryDelay):
			}
			continue
		}
		select {
		case dst <- v:
		default:
			// Another worker filled it first; drop rather than block.
		}
	}
}
