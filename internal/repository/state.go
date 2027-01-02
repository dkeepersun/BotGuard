package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Verify outcomes stored in the idempotency record. PassPrefix is followed by
// the verified_at unix second; the others are contract reason codes.
const (
	PassPrefix      = "PASS:"
	ReasonInvalid   = "TOKEN_INVALID"
	ReasonExpired   = "TOKEN_EXPIRED"
	ReasonConsumed  = "TOKEN_CONSUMED"
	ReasonAction    = "ACTION_MISMATCH"
	ReasonOrigin    = "ORIGIN_NOT_ALLOWED"
	ReasonApp       = "APP_MISMATCH"
	ReasonIntent    = "INTENT_MISMATCH"
	ReasonIPChanged = "VERIFY_IP_CHANGED"
)

var ErrIdempotencyConflict = errors.New("request_id reused with a different request")

// verifyScript atomically replays a prior result, or checks and consumes the
// token and records the outcome. Rejections are recorded too, so a retry of
// the same request always gets the same answer.
//
// KEYS[1] result key, KEYS[2] token key
// ARGV[1] request digest, ARGV[2] now, ARGV[3] result ttl, ARGV[4] action,
// ARGV[5] forced rejection reason or ”, ARGV[6] visitor network prefix from
// verify client_ip or ”, ARGV[7] expected intent_hash or ”,
// ARGV[8] visitor exact IP bucket digest or ”, ARGV[9] '1' when action
// rejects exact IP changes else '0', ARGV[10..] allowed origin patterns
//
// A pass is PASS:verified_at:kind:level:reasons:origin; origin is last since
// it contains colons.
const verifyScript = `
local prior = redis.call('GET', KEYS[1])
if prior then
  local sep = string.find(prior, '|', 1, true)
  if string.sub(prior, 1, sep - 1) ~= ARGV[1] then
    return {'CONFLICT', ''}
  end
  return {'REPLAY', string.sub(prior, sep + 1)}
end
local function finish(outcome)
  redis.call('SET', KEYS[1], ARGV[1] .. '|' .. outcome, 'EX', ARGV[3])
  return {'NEW', outcome}
end
if ARGV[5] ~= '' then return finish(ARGV[5]) end
local t = redis.call('HMGET', KEYS[2], 'action', 'origin', 'exp', 'consumed', 'kind', 'level', 'reasons', 'prefix', 'intent', 'bucket')
if not t[1] then return finish('TOKEN_INVALID') end
if t[4] == '1' then return finish('TOKEN_CONSUMED') end
if tonumber(t[3]) <= tonumber(ARGV[2]) then return finish('TOKEN_EXPIRED') end
if t[1] ~= ARGV[4] then return finish('ACTION_MISMATCH') end
if (t[9] or '') ~= ARGV[7] then return finish('INTENT_MISMATCH') end
local function matches(p, o)
  if p == '*' then return true end
  local i = string.find(p, '://*.', 1, true)
  if not i then return p == o end
  local prefix, suffix = string.sub(p, 1, i + 2), string.sub(p, i + 4)
  return #o > #prefix + #suffix and string.sub(o, 1, #prefix) == prefix and string.sub(o, -#suffix) == suffix
end
local allowed = false
for i = 10, #ARGV do
  if matches(ARGV[i], t[2]) then allowed = true break end
end
if not allowed then return finish('ORIGIN_NOT_ALLOWED') end
local reasons = t[7] or ''
local tprefix = t[8] or ''
local tbucket = t[10] or ''
if ARGV[9] == '1' then
  local wrapped = ',' .. reasons .. ','
  if string.find(wrapped, ',EXACT_IP_CHANGED,', 1, true) or string.find(wrapped, ',IP_CHANGED,', 1, true) then
    return finish('VERIFY_IP_CHANGED')
  end
  if tbucket ~= '' and (ARGV[8] == '' or ARGV[8] ~= tbucket) then
    return finish('VERIFY_IP_CHANGED')
  end
  if tprefix ~= '' and tprefix ~= 'unknown' and (ARGV[6] == '' or ARGV[6] ~= tprefix) then
    return finish('VERIFY_IP_CHANGED')
  end
end
redis.call('HSET', KEYS[2], 'consumed', '1')
local function append_reason(r)
  local wrapped = ',' .. reasons .. ','
  if not string.find(wrapped, ',' .. r .. ',', 1, true) then
    if reasons == '' then
      reasons = r
    else
      reasons = reasons .. ',' .. r
    end
  end
end
if ARGV[6] ~= '' and tprefix ~= '' and tprefix ~= 'unknown' and ARGV[6] ~= tprefix then
  append_reason('VERIFY_IP_CHANGED')
elseif ARGV[8] ~= '' and tbucket ~= '' and ARGV[8] ~= tbucket then
  append_reason('EXACT_IP_CHANGED')
end
return finish('PASS:' .. ARGV[2] .. ':' .. (t[5] or '') .. ':' .. (t[6] or '') .. ':' .. reasons .. ':' .. t[2])
`

const putTokenScript = `
redis.call('HSET', KEYS[1], 'action', ARGV[1], 'origin', ARGV[2], 'exp', ARGV[3], 'consumed', '0',
  'kind', ARGV[5], 'level', ARGV[6], 'reasons', ARGV[7], 'prefix', ARGV[8], 'intent', ARGV[9], 'bucket', ARGV[10])
redis.call('EXPIRE', KEYS[1], ARGV[4])
return 1
`

// Scripts run with EVAL rather than EVALSHA: go-zero's breaker counts NOSCRIPT
// as a failure, so a cold script cache after a Redis restart would open the
// breaker under concurrent load. The scripts are small enough that resending
// them costs little.

// State is the Redis-backed short-lived verification state.
type State struct {
	rds *redis.Redis
}

func NewState(rds *redis.Redis) *State { return &State{rds: rds} }

func usedKey(challengeID string) string { return "bg:pow:used:" + challengeID }

// Keys for one app share a hash tag so the verify script stays single-slot
// under Redis Cluster.
func tokenKey(appID int64, tokenHash string) string {
	return fmt.Sprintf("bg:{%d}:token:%s", appID, tokenHash)
}

func resultKey(appID int64, requestID string) string {
	return fmt.Sprintf("bg:{%d}:verify:%s", appID, requestID)
}

const failScript = `
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('EXPIRE', KEYS[1], ARGV[1]) end
return n
`

func failKey(ipBucket string) string { return "bg:ipfail:" + ipBucket }

// RecordFailure counts a failed solve for an IP bucket within window.
func (s *State) RecordFailure(ctx context.Context, ipBucket string, window time.Duration) error {
	_, err := s.rds.EvalCtx(ctx, failScript, []string{failKey(ipBucket)}, ceilSeconds(window))
	return err
}

// ladderScript moves a client's rung on the kind ladder: up one on a failure
// (resetting the pass streak), down one after ARGV[2] passes in a row.
//
// KEYS[1] ladder key; ARGV[1] "1" passed / "0" failed, ARGV[2] passes per
// step down, ARGV[3] top rung, ARGV[4] ttl seconds
const ladderScript = `
local level = tonumber(redis.call('HGET', KEYS[1], 'level') or '0')
local streak = tonumber(redis.call('HGET', KEYS[1], 'streak') or '0')
if ARGV[1] == '1' then
  streak = streak + 1
  if streak >= tonumber(ARGV[2]) then
    if level > 0 then level = level - 1 end
    streak = 0
  end
else
  level = math.min(level + 1, tonumber(ARGV[3]))
  streak = 0
end
redis.call('HSET', KEYS[1], 'level', level, 'streak', streak)
redis.call('EXPIRE', KEYS[1], ARGV[4])
return level
`

func ladderKey(appID int64, ipBucket string) string {
	return fmt.Sprintf("bg:{%d}:ladder:%s", appID, ipBucket)
}

// LadderLevel returns the client's rung on an app's kind ladder, 0 if none.
func (s *State) LadderLevel(ctx context.Context, appID int64, ipBucket string) (int, error) {
	v, err := s.rds.HgetCtx(ctx, ladderKey(appID, ipBucket), "level")
	if errors.Is(err, redis.Nil) || (err == nil && v == "") {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

// RecordLadder moves the client's rung after a solve; the state lives for
// window after the last solve.
func (s *State) RecordLadder(ctx context.Context, appID int64, ipBucket string, passed bool, passesPerStep, top int, window time.Duration) error {
	ok := "0"
	if passed {
		ok = "1"
	}
	_, err := s.rds.EvalCtx(ctx, ladderScript, []string{ladderKey(appID, ipBucket)}, ok, max(1, passesPerStep), top, ceilSeconds(window))
	return err
}

// Failures returns the recent failed solves for an IP bucket.
func (s *State) Failures(ctx context.Context, ipBucket string) (int, error) {
	v, err := s.rds.GetCtx(ctx, failKey(ipBucket))
	if err != nil || v == "" {
		return 0, err
	}
	return strconv.Atoi(v)
}

const grindIncrScript = `
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('EXPIRE', KEYS[1], ARGV[1]) end
return n
`

const grindDecrScript = `
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
if not cur or cur <= 1 then
  redis.call('DEL', KEYS[1])
  return 0
end
return redis.call('DECR', KEYS[1])
`

func grindKey(appID int64, ipBucket string) string {
	return fmt.Sprintf("bg:{%d}:grind:%s", appID, ipBucket)
}

// GrindingCount returns how many consecutive interactive challenges ipBucket
// has requested on appID without completing a solve.
func (s *State) GrindingCount(ctx context.Context, appID int64, ipBucket string) (int, error) {
	v, err := s.rds.GetCtx(ctx, grindKey(appID, ipBucket))
	if errors.Is(err, redis.Nil) || (err == nil && v == "") {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

// IncrGrinding increments the uncompleted interactive challenge counter for ipBucket.
func (s *State) IncrGrinding(ctx context.Context, appID int64, ipBucket string, window time.Duration) (int, error) {
	res, err := s.rds.EvalCtx(ctx, grindIncrScript, []string{grindKey(appID, ipBucket)}, ceilSeconds(window))
	if err != nil {
		return 0, err
	}
	n, _ := res.(int64)
	return int(n), nil
}

// ClearGrinding resets the uncompleted interactive challenge counter upon a valid solve.
func (s *State) ClearGrinding(ctx context.Context, appID int64, ipBucket string) error {
	_, err := s.rds.DelCtx(ctx, grindKey(appID, ipBucket))
	return err
}

// DecrGrinding cancels one issued interactive challenge's grinding increment
// once that challenge has been genuinely attempted (PoW verified), without
// erasing prior abandoned-challenge debt.
func (s *State) DecrGrinding(ctx context.Context, appID int64, ipBucket string) error {
	_, err := s.rds.EvalCtx(ctx, grindDecrScript, []string{grindKey(appID, ipBucket)})
	return err
}

// MarkNonce reports false when this secret already used the nonce within ttl,
// i.e. the signed request is a replay.
func (s *State) MarkNonce(ctx context.Context, secretID, nonce string, ttl time.Duration) (bool, error) {
	return s.rds.SetnxExCtx(ctx, "bg:nonce:"+secretID+":"+nonce, "1", ceilSeconds(ttl))
}

// MarkChallengeUsed reports false when the challenge was already submitted.
func (s *State) MarkChallengeUsed(ctx context.Context, challengeID string, ttl time.Duration) (bool, error) {
	return s.rds.SetnxExCtx(ctx, usedKey(challengeID), "1", ceilSeconds(ttl))
}

type TokenRecord struct {
	Action    string
	Origin    string
	ExpiresAt int64
	// How the token was earned, reported to the business server on verify.
	Kind      string
	RiskLevel string
	Reasons   []string
	// Prefix is the solver's network prefix (IPv4 /24, IPv6 /48), compared
	// against verify's optional client_ip.
	Prefix string
	// ExactBucket is a keyed digest of the solver's exact IP bucket (/32 or /64)
	// for actions with RejectExactIPChange enabled.
	ExactBucket string
	// IntentHash is the optional 64-char hex SHA-256 of the pre-signed bgi1
	// business intent subject sealed into the challenge.
	IntentHash string
}

// PutToken keeps the record for keyTTL (longer than the logical expiry) so
// verify can tell expired and consumed tokens apart from unknown ones.
func (s *State) PutToken(ctx context.Context, appID int64, tokenHash string, rec TokenRecord, keyTTL time.Duration) error {
	_, err := s.rds.EvalCtx(ctx, putTokenScript, []string{tokenKey(appID, tokenHash)},
		rec.Action, rec.Origin, strconv.FormatInt(rec.ExpiresAt, 10), strconv.Itoa(ceilSeconds(keyTTL)),
		rec.Kind, rec.RiskLevel, strings.Join(rec.Reasons, ","), rec.Prefix, rec.IntentHash, rec.ExactBucket)
	return err
}

type ConsumeInput struct {
	AppID           int64
	RequestID       string
	RequestDigest   string
	TokenHash       string
	Action          string
	UserPrefix      string
	UserExactBucket string
	RejectExactIP   bool
	IntentHash      string
	AllowedOrigins  []string
	// Forced records this rejection without touching the token, for tokens
	// rejected before lookup (malformed, other app). It still goes through
	// the idempotency record so request_id conflicts are detected.
	Forced    string
	Now       int64
	ResultTTL time.Duration
}

// Consume returns the stored outcome (PassPrefix+verified_at or a reason) and
// whether it was replayed from an earlier identical request.
func (s *State) Consume(ctx context.Context, in ConsumeInput) (outcome string, replayed bool, err error) {
	rejectExact := "0"
	if in.RejectExactIP {
		rejectExact = "1"
	}
	args := []any{in.RequestDigest, strconv.FormatInt(in.Now, 10), strconv.Itoa(ceilSeconds(in.ResultTTL)), in.Action, in.Forced, in.UserPrefix, in.IntentHash, in.UserExactBucket, rejectExact}
	for _, o := range in.AllowedOrigins {
		args = append(args, o)
	}
	res, err := s.rds.EvalCtx(ctx, verifyScript,
		[]string{resultKey(in.AppID, in.RequestID), tokenKey(in.AppID, in.TokenHash)}, args...)
	if err != nil {
		return "", false, err
	}
	parts, ok := res.([]any)
	if !ok || len(parts) != 2 {
		return "", false, fmt.Errorf("verify script returned %T", res)
	}
	kind, _ := parts[0].(string)
	outcome, _ = parts[1].(string)
	switch kind {
	case "CONFLICT":
		return "", false, ErrIdempotencyConflict
	case "REPLAY", "NEW":
		if outcome == "" {
			return "", false, fmt.Errorf("verify script returned outcome %q", outcome)
		}
		return outcome, kind == "REPLAY", nil
	default:
		return "", false, fmt.Errorf("verify script returned kind %q", kind)
	}
}

// StoreOutcome writes or overwrites the verify idempotency key for requestID
// (used when a durable SQL ledger unique-constraint race overrides Redis).
func (s *State) StoreOutcome(ctx context.Context, appID int64, requestID, requestDigest, outcome string, resultTTL time.Duration) error {
	return s.rds.SetexCtx(ctx, resultKey(appID, requestID), requestDigest+"|"+outcome, ceilSeconds(resultTTL))
}

func (s *State) Ping(ctx context.Context) bool { return s.rds.PingCtx(ctx) }

func ceilSeconds(d time.Duration) int {
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
}

// attackScript counts one picture solve for an app's attack detector and
// raises the app's attack flag when the last two minutes cross both
// thresholds:
//
//   - enough failures, counting at most ARGV[5] per client network, so it
//     takes many networks to get there;
//   - a high enough share of failures among all solves, uncapped and without
//     the failures of the busiest network. Uncapped, because ordinary passes
//     would otherwise hide a large attack from few networks; without the
//     busiest one, so that a single network cannot tip an app whose visitors
//     already make enough ordinary mistakes.
//
// Keys, for this minute and then for the last one: solves, failures, capped
// failures, the most failures of one network, the client network's failures,
// its capped failures. KEYS[13] is the flag.
// ARGV[1] "1" failed / "0" passed, ARGV[2] min failures, ARGV[3] min failure
// ratio in percent, ARGV[4] flag ttl seconds, ARGV[5] cap per network
const attackScript = `
local function incr(k)
  local v = redis.call('INCR', k)
  redis.call('EXPIRE', k, 180)
  return v
end
local function both(i)
  return tonumber(redis.call('GET', KEYS[i]) or '0') + tonumber(redis.call('GET', KEYS[i + 6]) or '0')
end
incr(KEYS[1])
if ARGV[1] ~= '1' then return 0 end
incr(KEYS[2])
local mine = incr(KEYS[5])
if mine > tonumber(redis.call('GET', KEYS[4]) or '0') then
  redis.call('SET', KEYS[4], mine, 'EX', 180)
end
if both(6) < tonumber(ARGV[5]) then
  incr(KEYS[6])
  incr(KEYS[3])
end
local top = both(4)
if both(3) >= tonumber(ARGV[2]) and (both(2) - top) * 100 >= (both(1) - top) * tonumber(ARGV[3]) then
  redis.call('SET', KEYS[13], '1', 'EX', ARGV[4])
  return 1
end
return 0
`

func attackTag(appID int64) string { return "bg:{attack:" + strconv.FormatInt(appID, 10) + "}:" }

func attackKeys(appID, minute int64, network string) []string {
	tag := attackTag(appID)
	keys := make([]string, 0, 13)
	for _, at := range []int64{minute, minute - 1} {
		m := strconv.FormatInt(at, 10)
		keys = append(keys, tag+"n:"+m, tag+"f:"+m, tag+"capped:"+m, tag+"top:"+m, tag+"net:"+m+":"+network, tag+"netcapped:"+m+":"+network)
	}
	return append(keys, tag+"flag")
}

// SolveCount is one answered picture challenge for the attack detector.
type SolveCount struct {
	AppID int64
	// Network is the client's network prefix; at most MaxPerNetwork of its
	// failures count towards MinFailures within the two-minute window.
	Network       string
	Failed        bool
	Now           time.Time
	MinFailures   int
	MaxPerNetwork int
	// MinRatioPercent is the least share of failures among all solves, the
	// busiest network's failures left out.
	MinRatioPercent int
	Hold            time.Duration
}

// CountSolve feeds an app's attack detector. It returns true when this solve
// put the app under attack.
func (s *State) CountSolve(ctx context.Context, c SolveCount) (bool, error) {
	f := "0"
	if c.Failed {
		f = "1"
	}
	v, err := s.rds.EvalCtx(ctx, attackScript, attackKeys(c.AppID, c.Now.Unix()/60, c.Network), f, c.MinFailures, c.MinRatioPercent,
		ceilSeconds(c.Hold), max(1, c.MaxPerNetwork))
	if err != nil {
		return false, err
	}
	n, _ := v.(int64)
	return n == 1, nil
}

// UnderAttack reports whether the app's attack flag is up.
func (s *State) UnderAttack(ctx context.Context, appID int64) (bool, error) {
	v, err := s.rds.GetCtx(ctx, attackTag(appID)+"flag")
	return v == "1", err
}
