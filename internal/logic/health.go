package logic

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/metric"
)

// Degrade causes.
const (
	DegradeQuota     = "quota"
	DegradeSaturated = "saturated"
)

// Prometheus metrics, exported by go-zero's DevServer when it is enabled.
var (
	metricRequests = metric.NewCounterVec(&metric.CounterVecOpts{Namespace: "botguard", Subsystem: "gateway",
		Name: "requests_total", Help: "Gateway API requests by route.", Labels: []string{"route"}})
	metricErrors = metric.NewCounterVec(&metric.CounterVecOpts{Namespace: "botguard", Subsystem: "gateway",
		Name: "errors_total", Help: "Gateway error responses by route and contract code.", Labels: []string{"route", "code"}})
	metricDegraded = metric.NewCounterVec(&metric.CounterVecOpts{Namespace: "botguard", Subsystem: "gateway",
		Name: "degraded_total", Help: "Image challenges served as PoW for lack of capacity, by cause.", Labels: []string{"cause"}})
	metricPool = metric.NewGaugeVec(&metric.GaugeVecOpts{Namespace: "botguard", Subsystem: "gateway",
		Name: "puzzle_pool_ready", Help: "Pre-generated puzzles ready, by kind.", Labels: []string{"kind"}})
	metricArgon2id = metric.NewCounterVec(&metric.CounterVecOpts{Namespace: "botguard", Subsystem: "gateway",
		Name: "argon2id_verifications_total", Help: "Argon2id PoW verification checks by outcome.", Labels: []string{"outcome"}})
	metricArgon2idInFlight = metric.NewGaugeVec(&metric.GaugeVecOpts{Namespace: "botguard", Subsystem: "gateway",
		Name: "argon2id_in_flight", Help: "Argon2id PoW verification load currently in flight.", Labels: []string{"resource"}})
)

// Monitor counts what the gateway answers, per minute, for the admin health
// page (and as Prometheus metrics). Counting is in memory; Run writes one
// summary per minute, so a flood costs Redis nothing extra. A nil Monitor
// counts nothing.
type Monitor struct {
	// Instance names this gateway in the summaries, e.g. host:port.
	Instance string
	// Version is reported with every summary.
	Version string
	Store   *repository.HealthStore
	// RateLimitedPerMinute is the RATE_LIMITED count that makes a minute an
	// anomaly; 0 never does.
	RateLimitedPerMinute int64
	// Pool reports the puzzles ready per kind and the per-kind capacity;
	// nil when the pool is off.
	Pool func() (ready map[string]int, size int)
	// Argon2id reports in-flight Argon2id verification slots and KiB; nil disables gauges.
	Argon2id func() (inFlight, memoryKiB int64)
	Now      func() time.Time

	mu              sync.Mutex
	minute          int64
	requests        map[string]int64
	codes           map[string]int64
	degraded        map[string]int64
	argon2Verified  int64
	argon2Saturated int64
}

// Request counts one call to route.
func (m *Monitor) Request(route string) {
	if m == nil {
		return
	}
	metricRequests.Inc(route)
	m.mu.Lock()
	m.bump(&m.requests, route)
	m.mu.Unlock()
}

// Fail counts an error response with its contract code.
func (m *Monitor) Fail(route, code string) {
	if m == nil {
		return
	}
	metricErrors.Inc(route, code)
	m.mu.Lock()
	m.bump(&m.codes, code)
	m.mu.Unlock()
}

// Degraded counts an image challenge served as PoW.
func (m *Monitor) Degraded(cause string) {
	if m == nil {
		return
	}
	metricDegraded.Inc(cause)
	m.mu.Lock()
	m.bump(&m.degraded, cause)
	m.mu.Unlock()
}

// Argon2idVerified counts one Argon2id PoW verification executed.
func (m *Monitor) Argon2idVerified() {
	if m == nil {
		return
	}
	metricArgon2id.Inc("verified")
	m.mu.Lock()
	m.argon2Verified++
	m.mu.Unlock()
}

// Argon2idSaturated counts one Argon2id PoW verification shed due to concurrency or memory limits.
func (m *Monitor) Argon2idSaturated() {
	if m == nil {
		return
	}
	metricArgon2id.Inc("saturated")
	m.mu.Lock()
	m.argon2Saturated++
	m.mu.Unlock()
}

func (m *Monitor) bump(c *map[string]int64, key string) {
	if *c == nil {
		*c = make(map[string]int64)
	}
	(*c)[key]++
}

// take returns the counts so far and starts a new minute.
func (m *Monitor) take(at time.Time) repository.HealthMinute {
	m.mu.Lock()
	out := repository.HealthMinute{
		At:                at.Unix(),
		Instance:          m.Instance,
		Version:           m.Version,
		Requests:          m.requests,
		Codes:             m.codes,
		Degraded:          m.degraded,
		Argon2idVerified:  m.argon2Verified,
		Argon2idSaturated: m.argon2Saturated,
	}
	m.requests, m.codes, m.degraded = nil, nil, nil
	m.argon2Verified, m.argon2Saturated = 0, 0
	m.mu.Unlock()
	if m.Pool != nil {
		out.Pool, out.PoolSize = m.Pool()
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	out.Goroutines, out.HeapMB = runtime.NumGoroutine(), int(ms.HeapAlloc>>20)
	return out
}

// anomalies applies the rules to a finished minute.
func (m *Monitor) anomalies(h repository.HealthMinute) []repository.HealthAnomaly {
	var out []repository.HealthAnomaly
	add := func(kind, detail string) {
		out = append(out, repository.HealthAnomaly{At: h.At, Instance: h.Instance, Kind: kind, Detail: detail})
	}
	if n := h.Codes["UNAVAILABLE"]; n > 0 {
		detail := fmt.Sprintf("返回 503 共 %d 次（Redis / MySQL 故障或过载）", n)
		if h.Argon2idSaturated > 0 {
			detail = fmt.Sprintf("返回 503 共 %d 次（含 Argon2id 校验满载 %d 次）", n, h.Argon2idSaturated)
		}
		add(repository.AnomalyUnavailable, detail)
	} else if h.Argon2idSaturated > 0 {
		add(repository.AnomalyUnavailable, fmt.Sprintf("Argon2id 校验满载拒绝 %d 次", h.Argon2idSaturated))
	}
	if q, s := h.Degraded[DegradeQuota], h.Degraded[DegradeSaturated]; q+s > 0 {
		add(repository.AnomalyDegraded, fmt.Sprintf("图片题降级为 PoW 共 %d 次：应用超配额 %d 次，生成满载 %d 次", q+s, q, s))
	}
	if n := h.Codes["RATE_LIMITED"]; m.RateLimitedPerMinute > 0 && n >= m.RateLimitedPerMinute {
		add(repository.AnomalyRateLimited, fmt.Sprintf("限流拒绝 %d 次（阈值 %d）", n, m.RateLimitedPerMinute))
	}
	return out
}

// Run writes a summary at the end of every minute and refreshes the pool
// gauge every 15 seconds, until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	now := m.Now
	if now == nil {
		now = time.Now
	}
	start := now().Truncate(time.Minute)
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		m.refreshPoolGauge()
		t := now().Truncate(time.Minute)
		if !t.After(start) {
			continue
		}
		h := m.take(start)
		start = t
		found := m.anomalies(h)
		for _, a := range found {
			logx.Alert(fmt.Sprintf("health anomaly on %s: %s", a.Instance, a.Detail))
		}
		if m.Store == nil {
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := m.Store.Put(wctx, h, found); err != nil {
			logx.Errorf("store health minute: %v", err)
		}
		cancel()
	}
}

func (m *Monitor) refreshPoolGauge() {
	if m.Argon2id != nil {
		inFlight, memKiB := m.Argon2id()
		metricArgon2idInFlight.Set(float64(inFlight), "slots")
		metricArgon2idInFlight.Set(float64(memKiB), "memory_kib")
	}
	if m.Pool == nil {
		return
	}
	ready, _ := m.Pool()
	for k, n := range ready {
		metricPool.Set(float64(n), k)
	}
}

// Argon2idLoad reports the current in-flight Argon2id verification count and
// reserved memory in KiB for the Monitor.
func (g *Gateway) Argon2idLoad() (inFlight, memoryKiB int64) {
	l := g.powLimiter()
	return l.InFlight(), l.MemoryInUseKiB()
}

// PoolLevels reports the pooled puzzles ready per kind in the primary built-in
// shard, for the Monitor; nil maps and zero size when the pool is off.
func (g *Gateway) PoolLevels() (map[string]int, int) {
	p := g.pool
	if p == nil {
		return nil, 0
	}
	qm := p.builtin[domain.BackgroundMixed]
	ready := make(map[string]int, len(qm))
	size := p.perKind
	for _, k := range domain.InteractiveKinds {
		q := qm[k]
		ready[k] = len(q)
	}
	return ready, size
}
