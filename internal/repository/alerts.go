package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/service/alert"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

// AlertChannel is one destination for alerts; its address stays sealed.
type AlertChannel struct {
	ID         int64     `db:"id"`
	Key        string    `db:"channel_key"`
	Name       string    `db:"name"`
	Kind       string    `db:"kind"`
	Host       string    `db:"host"`
	Signed     bool      `db:"signed"`
	Ciphertext []byte    `db:"config_ciphertext"`
	KEKID      string    `db:"config_kek_id"`
	Muted      string    `db:"muted_rules"` // comma separated
	Enabled    bool      `db:"enabled"`
	Version    int64     `db:"version"`
	CreatedAt  time.Time `db:"created_at"`
}

const alertChannelColumns = "id, channel_key, name, kind, host, signed, config_ciphertext, config_kek_id, muted_rules, enabled, version, created_at"

// AlertChannels stores the destinations. Writes are audited like AppAdmin's.
type AlertChannels struct{ conn *store.DB }

func NewAlertChannels(conn *store.DB) *AlertChannels { return &AlertChannels{conn: conn} }

func (r *AlertChannels) List(ctx context.Context) ([]AlertChannel, error) {
	var out []AlertChannel
	err := r.conn.QueryRowsCtx(ctx, &out, "SELECT "+alertChannelColumns+" FROM botguard_alert_channel ORDER BY id")
	return out, err
}

func (r *AlertChannels) Get(ctx context.Context, id int64) (*AlertChannel, error) {
	var c AlertChannel
	err := r.conn.QueryRowCtx(ctx, &c, "SELECT "+alertChannelColumns+" FROM botguard_alert_channel WHERE id = ?", id)
	if errors.Is(err, sqlx.ErrNotFound) {
		return nil, domain.ErrNotFound
	}
	return &c, err
}

// Create adds c; past limit channels it is ErrTooMany.
func (r *AlertChannels) Create(ctx context.Context, c AlertChannel, limit int) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		var n int
		if err := s.QueryRowCtx(ctx, &n, "SELECT COUNT(*) FROM botguard_alert_channel"); err != nil {
			return err
		}
		if n >= limit {
			return ErrTooMany
		}
		if _, err := s.ExecCtx(ctx, "INSERT INTO botguard_alert_channel (channel_key, name, kind, host, signed, config_ciphertext, config_kek_id, muted_rules, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			c.Key, c.Name, c.Kind, c.Host, c.Signed, c.Ciphertext, c.KEKID, c.Muted, c.Enabled); err != nil {
			return err
		}
		return writeAudit(ctx, s, c.Name)
	})
}

// change runs one UPDATE or DELETE of an existing channel and audits it.
func (r *AlertChannels) change(ctx context.Context, name, query string, args ...any) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		res, err := s.ExecCtx(ctx, query, args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return domain.ErrNotFound
		}
		return writeAudit(ctx, s, name)
	})
}

// Update saves c over the version it was read at; an edit in between makes
// it ErrNotFound.
func (r *AlertChannels) Update(ctx context.Context, c AlertChannel) error {
	return r.change(ctx, c.Name, "UPDATE botguard_alert_channel SET name = ?, host = ?, signed = ?, config_ciphertext = ?, config_kek_id = ?, muted_rules = ?, enabled = ?, version = version + 1 WHERE id = ? AND version = ?",
		c.Name, c.Host, c.Signed, c.Ciphertext, c.KEKID, c.Muted, c.Enabled, c.ID, c.Version)
}

func (r *AlertChannels) Delete(ctx context.Context, c AlertChannel) error {
	return r.change(ctx, c.Name, "DELETE FROM botguard_alert_channel WHERE id = ?", c.ID)
}

// Reseal replaces the ciphertext after a KEK change, unless c was edited
// meanwhile. The settings are the same, so the version stays.
func (r *AlertChannels) Reseal(ctx context.Context, c AlertChannel, kekID string, ciphertext []byte) error {
	_, err := r.conn.ExecCtx(ctx, "UPDATE botguard_alert_channel SET config_ciphertext = ?, config_kek_id = ? WHERE id = ? AND version = ? AND config_kek_id = ?",
		ciphertext, kekID, c.ID, c.Version, c.KEKID)
	return err
}

// AlertStore keeps what the alert watcher remembers in Redis, so a restart
// neither repeats messages nor forgets recoveries, and the lease that lets
// one console of several send.
type AlertStore struct{ rds *redis.Redis }

func NewAlertStore(rds *redis.Redis) *AlertStore { return &AlertStore{rds: rds} }

const (
	alertLeaseKey = "bg:{alert}:leader"
	alertStateKey = "bg:{alert}:state"
	alertLogKey   = "bg:{alert}:log"
	alertHandKey  = "bg:{alert}:handover"

	alertStateTTL = 7 * 24 * time.Hour
	alertLogTTL   = 30 * 24 * time.Hour
	alertLogMax   = 200
)

const alertLeaseScript = `
local holder = redis.call('GET', KEYS[1])
if holder and holder ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
`

// Lease takes or renews the right to send for ttl; false: another console
// has it.
func (s *AlertStore) Lease(ctx context.Context, me string, ttl time.Duration) (bool, error) {
	v, err := s.rds.EvalCtx(ctx, alertLeaseScript, []string{alertLeaseKey}, me, ceilSeconds(ttl))
	n, _ := v.(int64)
	return n == 1, err
}

// HandOver leaves alerts this console announced on its own, while it could
// not reach Redis, for the console that sends.
func (s *AlertStore) HandOver(ctx context.Context, alerts []*alert.Alert) error {
	b, err := json.Marshal(alerts)
	if err != nil {
		return err
	}
	_, err = s.rds.EvalCtx(ctx, `redis.call('RPUSH', KEYS[1], ARGV[1]) redis.call('EXPIRE', KEYS[1], ARGV[2]) return 1`,
		[]string{alertHandKey}, string(b), ceilSeconds(alertStateTTL))
	return err
}

// TakeOver returns what was handed over, once.
func (s *AlertStore) TakeOver(ctx context.Context) ([]*alert.Alert, error) {
	v, err := s.rds.EvalCtx(ctx, `local l = redis.call('LRANGE', KEYS[1], 0, -1) redis.call('DEL', KEYS[1]) return l`, []string{alertHandKey})
	if err != nil {
		return nil, err
	}
	var out []*alert.Alert
	list, _ := v.([]any)
	for _, x := range list {
		raw, _ := x.(string)
		var part []*alert.Alert
		if json.Unmarshal([]byte(raw), &part) == nil {
			out = append(out, part...)
		}
	}
	return out, nil
}

// Load returns the saved state, empty when there is none.
func (s *AlertStore) Load(ctx context.Context) (*alert.State, error) {
	raw, err := s.rds.GetCtx(ctx, alertStateKey)
	if err != nil {
		return nil, err
	}
	st := &alert.State{}
	if raw != "" && json.Unmarshal([]byte(raw), st) != nil {
		// Another release's format: start over rather than stop alerting.
		st = &alert.State{}
	}
	return st, nil
}

func (s *AlertStore) Save(ctx context.Context, st *alert.State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.rds.SetexCtx(ctx, alertStateKey, string(b), ceilSeconds(alertStateTTL))
}

const alertLogScript = `
for i = 3, #ARGV do redis.call('LPUSH', KEYS[1], ARGV[i]) end
redis.call('LTRIM', KEYS[1], 0, tonumber(ARGV[1]) - 1)
redis.call('EXPIRE', KEYS[1], ARGV[2])
return 1
`

// Append adds alerts that began or ended to the history.
func (s *AlertStore) Append(ctx context.Context, notices []alert.Notice) error {
	args := []any{alertLogMax, ceilSeconds(alertLogTTL)}
	for _, n := range notices {
		b, err := json.Marshal(n)
		if err != nil {
			return err
		}
		args = append(args, string(b))
	}
	_, err := s.rds.EvalCtx(ctx, alertLogScript, []string{alertLogKey}, args...)
	return err
}

// History returns up to n of the latest entries, newest first.
func (s *AlertStore) History(ctx context.Context, n int) ([]alert.Notice, error) {
	raw, err := s.rds.LrangeCtx(ctx, alertLogKey, 0, n-1)
	if err != nil {
		return nil, err
	}
	out := make([]alert.Notice, 0, len(raw))
	for _, r := range raw {
		var a alert.Notice
		if json.Unmarshal([]byte(r), &a) == nil {
			out = append(out, a)
		}
	}
	return out, nil
}
