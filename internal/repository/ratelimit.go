package repository

import (
	"context"
	"fmt"
	"hash/maphash"
	"strconv"
	"sync"
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

const rateTakeScript = `
local limit = tonumber(ARGV[1])
local sec = tonumber(ARGV[2])
local rem = tonumber(ARGV[3])
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
local prev = tonumber(redis.call('GET', KEYS[2]) or '0')
local weighted = math.floor((prev * rem + sec - 1) / sec)
local eff = cur + weighted
if eff >= limit then
  return {eff + 1, cur, prev}
end
cur = redis.call('INCR', KEYS[1])
if cur == 1 then
  redis.call('EXPIRE', KEYS[1], sec * 2)
end
return {cur + weighted, cur, prev}
`

const rateCountScript = `
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
local prev = tonumber(redis.call('GET', KEYS[2]) or '0')
return {cur, prev}
`

// RateLimiter is a dual-key sliding-window counter (previous window weighted
// by remaining current-window fraction + current window), eliminating the 2x
// boundary burst of a single fixed window. Both keys share a hash tag so Lua
// scripts stay single-slot on Redis Cluster. It runs its scripts with EVAL for
// the same breaker reason as State.
//
// Subjects already over their limit are answered from a per-process shadow
// until the exact second their sliding-window estimate drops below limit, so
// a flood from one subject costs Redis one command per sub-window instead of
// one per request while never refusing a hit Redis would allow.
type RateLimiter struct {
	rds    *redis.Redis
	now    func() time.Time
	shadow *rateShadow
}

func NewRateLimiter(rds *redis.Redis) *RateLimiter {
	return &RateLimiter{rds: rds, now: time.Now, shadow: newRateShadow()}
}

// Allow counts one hit for subject and reports whether it fits within limit.
// retryAfter is the number of seconds until the sliding window has room again.
func (l *RateLimiter) Allow(ctx context.Context, dimension, subject string, limit int, window time.Duration) (ok bool, retryAfter int, err error) {
	n, retryAfter, err := l.Take(ctx, dimension, subject, limit, window)
	return err == nil && n <= int64(limit), retryAfter, err
}

// Count returns the sliding-window hits so far without adding one.
// Once the count has reached limit it may be answered from the shadow until
// the sliding weight decays below limit, so callers must treat count >= limit
// as over.
func (l *RateLimiter) Count(ctx context.Context, dimension, subject string, limit int, window time.Duration) (count int64, retryAfter int, err error) {
	curKey, prevKey, now, end, sec, rem := l.window(dimension, subject, window)
	lim := int64(limit)
	n, shadowEnd, gen := l.shadow.get(curKey, lim, now)
	if n >= lim {
		return n, int(shadowEnd - now), nil
	}
	res, err := l.rds.EvalCtx(ctx, rateCountScript, []string{curKey, prevKey})
	if err != nil {
		return 0, 0, err
	}
	vals, err := parseRateTuple(res, 2)
	if err != nil {
		return 0, 0, err
	}
	cur, prev := vals[0], vals[1]
	weighted := (prev*rem + sec - 1) / sec
	count = cur + weighted
	unblock := end
	if count >= lim {
		unblock = unblockEnd(now, end, sec, lim, cur, prev)
		l.shadow.observe(curKey, count, lim, unblock, now, gen)
	}
	return count, int(unblock - now), nil
}

// Take counts one hit when under limit and returns the sliding-window count.
// Rejected hits do not inflate the Redis bucket so flood traffic cannot starve
// the next window. Once the count is over limit the hit may be answered from
// the shadow, so callers must treat count > limit as over. Monotonic counters
// should use Allow/Take; counters paired with Refund across multiple replicas
// should use Reserve instead so peer replicas never cache a pre-refund block.
func (l *RateLimiter) Take(ctx context.Context, dimension, subject string, limit int, window time.Duration) (count int64, retryAfter int, err error) {
	curKey, prevKey, now, end, sec, rem := l.window(dimension, subject, window)
	lim := int64(limit)
	n, shadowEnd, gen := l.shadow.get(curKey, lim, now)
	if n > lim {
		return n, int(shadowEnd - now), nil
	}
	count, cur, prev, err := l.evalTake(ctx, curKey, prevKey, limit, sec, rem)
	if err != nil {
		return 0, 0, err
	}
	unblock := end
	if count >= lim {
		unblock = unblockEnd(now, end, sec, lim, cur, prev)
		l.shadow.observe(curKey, count, lim, unblock, now, gen)
	}
	return count, int(unblock - now), nil
}

// Reserve counts one refundable hit directly in Redis without consulting or
// populating the per-process shadow, so a subsequent Refund on any replica is
// immediately visible to all other replicas sharing Redis.
func (l *RateLimiter) Reserve(ctx context.Context, dimension, subject string, limit int, window time.Duration) (count int64, retryAfter int, err error) {
	curKey, prevKey, now, end, sec, rem := l.window(dimension, subject, window)
	count, cur, prev, err := l.evalTake(ctx, curKey, prevKey, limit, sec, rem)
	if err != nil {
		return 0, 0, err
	}
	unblock := end
	if count >= int64(limit) {
		unblock = unblockEnd(now, end, sec, int64(limit), cur, prev)
	}
	return count, int(unblock - now), nil
}

func (l *RateLimiter) evalTake(ctx context.Context, curKey, prevKey string, limit int, sec, rem int64) (count, cur, prev int64, err error) {
	res, err := l.rds.EvalCtx(ctx, rateTakeScript, []string{curKey, prevKey}, limit, sec, rem)
	if err != nil {
		return 0, 0, 0, err
	}
	vals, err := parseRateTuple(res, 3)
	if err != nil {
		return 0, 0, 0, err
	}
	return vals[0], vals[1], vals[2], nil
}

func parseRateTuple(res any, want int) ([]int64, error) {
	items, ok := res.([]any)
	if !ok || len(items) != want {
		return nil, fmt.Errorf("rate script returned %T", res)
	}
	out := make([]int64, want)
	for i, item := range items {
		n, isInt := item.(int64)
		if !isInt {
			return nil, fmt.Errorf("rate script element %d returned %T", i, item)
		}
		out[i] = n
	}
	return out, nil
}

// unblockEnd returns the exact Unix second within the current bucket when
// ceil(prev * (end - t) / sec) + cur drops below limit, or end when cur alone
// already reaches limit.
func unblockEnd(now, end, sec, limit, cur, prev int64) int64 {
	if cur >= limit || prev <= 0 {
		return end
	}
	need := limit - cur
	remAllow := ((need - 1) * sec) / prev
	u := end - remAllow
	if u <= now {
		return now + 1
	}
	if u > end {
		return end
	}
	return u
}

// refundScript takes back one hit without going below zero, falling back to
// the previous bucket when a check crossed a bucket boundary.
const refundScript = `
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
if cur > 0 then
  redis.call('DECR', KEYS[1])
  return 1
end
local prev = tonumber(redis.call('GET', KEYS[2]) or '0')
if prev > 0 then
  redis.call('DECR', KEYS[2])
end
return 1
`

// Refund takes back one hit in the current (or just-rolled) window, for an
// attempt that was counted up front (so concurrent requests cannot all pass
// the check) and turned out legitimate.
func (l *RateLimiter) Refund(ctx context.Context, dimension, subject string, window time.Duration) error {
	curKey, prevKey, _, _, _, _ := l.window(dimension, subject, window)
	_, err := l.rds.EvalCtx(ctx, refundScript, []string{curKey, prevKey})
	l.shadow.clear(curKey, prevKey)
	return err
}

// window returns the Redis keys of the current and previous buckets along with
// timing parameters for sliding-window weighting.
func (l *RateLimiter) window(dimension, subject string, window time.Duration) (curKey, prevKey string, now, end, sec, rem int64) {
	sec = int64(ceilSeconds(window))
	now = l.now().Unix()
	bucket := now / sec
	end = (bucket + 1) * sec
	rem = end - now
	tag := fmt.Sprintf("bg:rate:{%s:%s}:", dimension, subject)
	return tag + strconv.FormatInt(bucket, 10), tag + strconv.FormatInt(bucket-1, 10), now, end, sec, rem
}

const (
	rateShadowShards = 64
	// rateShadowShardSize caps each shard; only subjects at or over their
	// limit are kept, so the cap is reached only by a flood of offenders.
	rateShadowShardSize = 2048
)

// rateShadow remembers the highest count Redis has returned for a window key,
// for monotonic keys at or over their limit. A monotonic Redis counter only
// grows within its window, so a shadow over the limit means Redis is over it
// too: answering from the shadow never refuses a hit Redis would allow,
// however many replicas share the counter. (If Redis loses its data
// mid-window, a subject already over stays refused until the window ends.)
type rateShadow struct {
	seed   maphash.Seed
	shards [rateShadowShards]rateShadowShard
}

type rateShadowShard struct {
	mu      sync.Mutex
	entries map[string]rateShadowEntry
	// swept is the Unix second of the last purge of ended windows.
	swept int64
	// gen increments on Refund so an in-flight Redis read started before a
	// refund never writes a stale pre-refund count back into the shadow.
	gen uint64
}

type rateShadowEntry struct {
	count, limit, end int64
}

func newRateShadow() *rateShadow {
	s := &rateShadow{seed: maphash.MakeSeed()}
	for i := range s.shards {
		s.shards[i].entries = make(map[string]rateShadowEntry)
	}
	return s
}

func (s *rateShadow) shard(key string) *rateShadowShard {
	return &s.shards[maphash.String(s.seed, key)%rateShadowShards]
}

// get returns the remembered count, unblock timestamp, and shard generation
// for key at limit, or (0, 0, gen) when missing, computed for another limit,
// or past its unblock time.
func (s *rateShadow) get(key string, limit, now int64) (int64, int64, uint64) {
	sh := s.shard(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	e, ok := sh.entries[key]
	if !ok || e.limit != limit || e.end <= now {
		return 0, 0, sh.gen
	}
	return e.count, e.end, sh.gen
}

func (s *rateShadow) clear(keys ...string) {
	for _, key := range keys {
		sh := s.shard(key)
		sh.mu.Lock()
		sh.gen++
		delete(sh.entries, key)
		sh.mu.Unlock()
	}
}

// observe records a count Redis returned for limit when no Refund intervened
// since gen was read. Counts below limit are not kept: the shadow is only
// consulted at or over the limit, and expires at end (the exact second the
// sliding window drops below limit).
func (s *rateShadow) observe(key string, count, limit, end, now int64, gen uint64) {
	if count < limit || end <= now {
		return
	}
	sh := s.shard(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.gen != gen {
		return
	}
	if e, ok := sh.entries[key]; ok && e.limit == limit && e.end > now {
		if count > e.count || (count == e.count && end > e.end) {
			sh.entries[key] = rateShadowEntry{count: count, limit: limit, end: end}
		}
		return
	}
	if _, exists := sh.entries[key]; !exists && len(sh.entries) >= rateShadowShardSize {
		// Unblock timestamps are whole seconds, so purging more than once a
		// second finds nothing new.
		if now > sh.swept {
			sh.swept = now
			for k, e := range sh.entries {
				if e.end <= now {
					delete(sh.entries, k)
				}
			}
		}
		if len(sh.entries) >= rateShadowShardSize {
			// Full of live offenders: this one keeps going to Redis.
			return
		}
	}
	sh.entries[key] = rateShadowEntry{count: count, limit: limit, end: end}
}
