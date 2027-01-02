package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

const statusDisabled = 2

// ErrTooManyListEntries means the app already has domain.MaxListEntries active IP/CIDR rules.
var ErrTooManyListEntries = errors.New("too many list entries")

// AppAdmin writes app configuration. Every change that affects issued
// challenges bumps active_policy_version in the same transaction.
type AppAdmin struct {
	conn *store.DB
}

func NewAppAdmin(conn *store.DB) *AppAdmin { return &AppAdmin{conn: conn} }

func (r *AppAdmin) appIDForUpdate(ctx context.Context, s sqlx.Session, appKey string) (int64, error) {
	var id int64
	err := s.QueryRowCtx(ctx, &id, "SELECT id FROM botguard_app WHERE app_key = ?"+r.conn.ForUpdate(), appKey)
	if errors.Is(err, sqlx.ErrNotFound) {
		return 0, domain.ErrNotFound
	}
	return id, err
}

func bumpPolicy(ctx context.Context, s sqlx.Session, appID int64) error {
	_, err := s.ExecCtx(ctx, "UPDATE botguard_app SET active_policy_version = active_policy_version + 1 WHERE id = ?", appID)
	return err
}

func (r *AppAdmin) CreateApp(ctx context.Context, appKey, name, remark string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		_, err := s.ExecCtx(ctx, "INSERT INTO botguard_app (app_key, name, remark, status) VALUES (?, ?, ?, ?)", appKey, name, remark, statusEnabled)
		if r.conn.IsDuplicate(err) {
			return domain.ErrDuplicate
		}
		if err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

func (r *AppAdmin) SetAppEnabled(ctx context.Context, appKey string, enabled bool) error {
	status := statusDisabled
	if enabled {
		status = statusEnabled
	}
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		if _, err := r.appIDForUpdate(ctx, s, appKey); err != nil {
			return err
		}
		if _, err := s.ExecCtx(ctx, "UPDATE botguard_app SET status = ? WHERE app_key = ?", status, appKey); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

// UpdateApp changes the display name and remark; neither affects issued
// challenges, so the policy version stays.
func (r *AppAdmin) UpdateApp(ctx context.Context, appKey, name, remark string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		if _, err := r.appIDForUpdate(ctx, s, appKey); err != nil {
			return err
		}
		if _, err := s.ExecCtx(ctx, "UPDATE botguard_app SET name = ?, remark = ? WHERE app_key = ?", name, remark, appKey); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

func (r *AppAdmin) DeleteAction(ctx context.Context, appKey, action string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		res, err := s.ExecCtx(ctx, "DELETE FROM botguard_app_action WHERE app_id = ? AND action = ?", id, action)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return domain.ErrNotFound
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

func (r *AppAdmin) AddOrigin(ctx context.Context, appKey, origin string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		if _, err := s.ExecCtx(ctx, "INSERT INTO botguard_app_origin (app_id, origin) VALUES (?, ?)", id, origin); err != nil {
			if r.conn.IsDuplicate(err) {
				return domain.ErrDuplicate
			}
			return err
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

func (r *AppAdmin) RemoveOrigin(ctx context.Context, appKey, origin string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		res, err := s.ExecCtx(ctx, "DELETE FROM botguard_app_origin WHERE app_id = ? AND origin = ?", id, origin)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return domain.ErrNotFound
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

// upsertAction completes the INSERT in UpsertAction. The row is already
// locked, so either form only ever updates it in place.
func (r *AppAdmin) upsertAction() string {
	if r.conn.Driver == store.MySQL {
		return `
ON DUPLICATE KEY UPDATE enabled = VALUES(enabled), challenge_mode = VALUES(challenge_mode),
  challenge_kinds = VALUES(challenge_kinds), client_select = VALUES(client_select), pow_puzzles = VALUES(pow_puzzles),
  pow_difficulty = VALUES(pow_difficulty), require_intent = VALUES(require_intent), durable_consume = VALUES(durable_consume),
  security_level = VALUES(security_level), reject_exact_ip_change = VALUES(reject_exact_ip_change)`
	}
	return `
ON CONFLICT (app_id, action) DO UPDATE SET enabled = excluded.enabled, challenge_mode = excluded.challenge_mode,
  challenge_kinds = excluded.challenge_kinds, client_select = excluded.client_select, pow_puzzles = excluded.pow_puzzles,
  pow_difficulty = excluded.pow_difficulty, require_intent = excluded.require_intent, durable_consume = excluded.durable_consume,
  security_level = excluded.security_level, reject_exact_ip_change = excluded.reject_exact_ip_change`
}

func (r *AppAdmin) UpsertAction(ctx context.Context, appKey, action string, p domain.ActionPolicy) error {
	p.SecurityLevel = domain.NormalizeSecurityLevel(p.SecurityLevel)
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		// Saving the same policy again is a no-op: no new policy version, no
		// audit row (seed scripts and retries re-apply configuration).
		var cur []actionRow
		if err := s.QueryRowsCtx(ctx, &cur, "SELECT action, enabled, challenge_mode, challenge_kinds, client_select, pow_puzzles, pow_difficulty, require_intent, durable_consume, security_level, reject_exact_ip_change FROM botguard_app_action WHERE app_id = ? AND action = ?"+r.conn.ForUpdate(), id, action); err != nil {
			return err
		}
		if len(cur) == 1 && cur[0].Enabled == p.Enabled && cur[0].Mode == p.Mode && cur[0].Kinds == strings.Join(p.Kinds, ",") &&
			cur[0].Client == p.ClientSelect && cur[0].Puzzles == p.Puzzles && cur[0].Difficulty == p.Difficulty &&
			cur[0].RequireIntent == p.RequireIntent && cur[0].DurableConsume == p.DurableConsume &&
			domain.NormalizeSecurityLevel(cur[0].SecurityLevel) == p.SecurityLevel && cur[0].RejectExactIPChange == p.RejectExactIPChange {
			return nil
		}
		if _, err := s.ExecCtx(ctx, `INSERT INTO botguard_app_action (app_id, action, enabled, challenge_mode, challenge_kinds, client_select, pow_puzzles, pow_difficulty, require_intent, durable_consume, security_level, reject_exact_ip_change)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`+r.upsertAction(),
			id, action, p.Enabled, p.Mode, strings.Join(p.Kinds, ","), p.ClientSelect, p.Puzzles, p.Difficulty, p.RequireIntent, p.DurableConsume, p.SecurityLevel, p.RejectExactIPChange); err != nil {
			return err
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

// NewSecret is a sealed secret pair ready to store; the plaintext key is
// never passed to the repository.
type NewSecret struct {
	SecretID    string
	Ciphertext  []byte
	KEKID       string
	ExpiresAt   *time.Time
	RotatedFrom string
}

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t.UTC(), Valid: true}
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func (r *AppAdmin) CreateSecret(ctx context.Context, appKey string, k NewSecret) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		if err := r.insertSecret(ctx, s, id, k); err != nil {
			return err
		}
		return writeAudit(ctx, s, k.SecretID)
	})
}

func (r *AppAdmin) insertSecret(ctx context.Context, s sqlx.Session, appID int64, k NewSecret) error {
	_, err := s.ExecCtx(ctx,
		"INSERT INTO botguard_app_secret (secret_id, app_id, secret_ciphertext, kek_id, status, expires_at, rotated_from) VALUES (?, ?, ?, ?, ?, ?, ?)",
		k.SecretID, appID, k.Ciphertext, k.KEKID, statusEnabled, nullTime(k.ExpiresAt), nullString(k.RotatedFrom))
	if r.conn.IsDuplicate(err) {
		return domain.ErrDuplicate
	}
	return err
}

func (r *AppAdmin) RevokeSecret(ctx context.Context, secretID string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		var n int
		if err := s.QueryRowCtx(ctx, &n, "SELECT COUNT(*) FROM botguard_app_secret WHERE secret_id = ?"+r.conn.ForUpdate(), secretID); err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrNotFound
		}
		if _, err := s.ExecCtx(ctx, "UPDATE botguard_app_secret SET status = ? WHERE secret_id = ?", statusDisabled, secretID); err != nil {
			return err
		}
		return writeAudit(ctx, s, secretID)
	})
}

// RotateSecret adds a replacement for an enabled secret pair and shortens the
// old pair's life to oldUntil (never extends it), in one transaction. It
// returns when the old pair actually stops working.
func (r *AppAdmin) RotateSecret(ctx context.Context, oldSecretID string, k NewSecret, oldUntil time.Time) (time.Time, error) {
	until := oldUntil.UTC()
	err := r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		var old secretRow
		err := s.QueryRowCtx(ctx, &old,
			"SELECT "+secretColumns+" FROM botguard_app_secret WHERE secret_id = ?"+r.conn.ForUpdate(), oldSecretID)
		if errors.Is(err, sqlx.ErrNotFound) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		if old.Status != statusEnabled {
			return domain.ErrInvalidState
		}
		k.RotatedFrom = oldSecretID
		if err := r.insertSecret(ctx, s, old.AppID, k); err != nil {
			return err
		}
		if old.ExpiresAt.Valid && old.ExpiresAt.Time.Before(until) {
			until = old.ExpiresAt.Time.UTC()
		}
		if _, err = s.ExecCtx(ctx, "UPDATE botguard_app_secret SET expires_at = ? WHERE secret_id = ?", until, oldSecretID); err != nil {
			return err
		}
		return writeAudit(ctx, s, oldSecretID)
	})
	return until, err
}

// SealedSample is the newest secret sealed under one KEK id, used to check
// that an operator's KEK is the one the gateway decrypts with.
type SealedSample struct {
	SecretID   string `db:"secret_id"`
	Ciphertext []byte `db:"secret_ciphertext"`
}

// SampleSealed returns the newest secret sealed under kekID, and whether any
// secret is sealed under another id (normal during a KEK rotation).
func (r *AppAdmin) SampleSealed(ctx context.Context, kekID string) (*SealedSample, bool, error) {
	var others int
	if err := r.conn.QueryRowCtx(ctx, &others,
		"SELECT COUNT(*) FROM botguard_app_secret WHERE secret_ciphertext IS NOT NULL AND kek_id <> ?", kekID); err != nil {
		return nil, false, err
	}
	var s SealedSample
	err := r.conn.QueryRowCtx(ctx, &s,
		"SELECT secret_id, secret_ciphertext FROM botguard_app_secret WHERE kek_id = ? AND secret_ciphertext IS NOT NULL ORDER BY id DESC LIMIT 1", kekID)
	if errors.Is(err, sqlx.ErrNotFound) {
		return nil, others > 0, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &s, others > 0, nil
}

type AppSummary struct {
	ID            int64     `db:"id"`
	AppKey        string    `db:"app_key"`
	Name          string    `db:"name"`
	Remark        string    `db:"remark"`
	Enabled       bool      `db:"enabled"`
	PolicyVersion int64     `db:"active_policy_version"`
	CreatedAt     time.Time `db:"created_at"`
}

func (r *AppAdmin) ListApps(ctx context.Context) ([]AppSummary, error) {
	var out []AppSummary
	err := r.conn.QueryRowsCtx(ctx, &out,
		"SELECT id, app_key, name, remark, status = 1 AS enabled, active_policy_version, created_at FROM botguard_app ORDER BY id")
	return out, err
}

type ActionDetail struct {
	Action              string `db:"action"`
	Enabled             bool   `db:"enabled"`
	Mode                string `db:"challenge_mode"`
	Kinds               string `db:"challenge_kinds"`
	Client              bool   `db:"client_select"`
	Puzzles             int    `db:"pow_puzzles"`
	Difficulty          uint64 `db:"pow_difficulty"`
	RequireIntent       bool   `db:"require_intent"`
	DurableConsume      bool   `db:"durable_consume"`
	SecurityLevel       string `db:"security_level"`
	RejectExactIPChange bool   `db:"reject_exact_ip_change"`
}

type SecretDetail struct {
	SecretID    string         `db:"secret_id"`
	Enabled     bool           `db:"enabled"`
	ExpiresAt   sql.NullTime   `db:"expires_at"`
	RotatedFrom sql.NullString `db:"rotated_from"`
	CreatedAt   time.Time      `db:"created_at"`
}

type ListEntryDetail struct {
	ID        int64        `db:"id"`
	CIDR      string       `db:"cidr"`
	Effect    string       `db:"effect"`
	Remark    string       `db:"remark"`
	ExpiresAt sql.NullTime `db:"expires_at"`
	CreatedAt time.Time    `db:"created_at"`
}

type NewListEntry struct {
	CIDR      string
	Effect    string
	Remark    string
	ExpiresAt *time.Time
}

type AppDetail struct {
	AppSummary
	Origins     []string
	Actions     []ActionDetail
	Secrets     []SecretDetail
	Background  BackgroundSetting
	Backgrounds []BackgroundPhoto
	UI          domain.AppUI
	RiskMedium  int
	RiskHigh    int
	ListEntries []ListEntryDetail
}

// BackgroundSetting is where the app's pictures come from (domain.Background
// without the derived fields).
type BackgroundSetting struct {
	Mode    string `db:"background_mode"`
	Builtin bool   `db:"background_builtin"`
}

// AppDetail never returns secret keys or ciphertexts.
func (r *AppAdmin) AppDetail(ctx context.Context, appKey string) (*AppDetail, error) {
	var d AppDetail
	var id int64
	err := r.conn.QueryRowCtx(ctx, &id, "SELECT id FROM botguard_app WHERE app_key = ?", appKey)
	if errors.Is(err, sqlx.ErrNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := r.conn.QueryRowCtx(ctx, &d.AppSummary,
		"SELECT id, app_key, name, remark, status = 1 AS enabled, active_policy_version, created_at FROM botguard_app WHERE id = ?", id); err != nil {
		return nil, err
	}
	if err := r.conn.QueryRowsCtx(ctx, &d.Origins, "SELECT origin FROM botguard_app_origin WHERE app_id = ? ORDER BY origin", id); err != nil {
		return nil, err
	}
	if err := r.conn.QueryRowsCtx(ctx, &d.Actions,
		"SELECT action, enabled, challenge_mode, challenge_kinds, client_select, pow_puzzles, pow_difficulty, require_intent, durable_consume, security_level, reject_exact_ip_change FROM botguard_app_action WHERE app_id = ? ORDER BY action", id); err != nil {
		return nil, err
	}
	if err := r.conn.QueryRowsCtx(ctx, &d.Secrets,
		"SELECT secret_id, status = 1 AS enabled, expires_at, rotated_from, created_at FROM botguard_app_secret WHERE app_id = ? ORDER BY id", id); err != nil {
		return nil, err
	}
	if err := r.conn.QueryRowCtx(ctx, &d.Background, "SELECT background_mode, background_builtin FROM botguard_app WHERE id = ?", id); err != nil {
		return nil, err
	}
	var ui struct {
		Config sql.NullString `db:"ui_config"`
	}
	if err := r.conn.QueryRowCtx(ctx, &ui, "SELECT ui_config FROM botguard_app WHERE id = ?", id); err != nil {
		return nil, err
	}
	if ui.Config.Valid && ui.Config.String != "" {
		// A broken value shows as empty and is replaced on the next save.
		_ = json.Unmarshal([]byte(ui.Config.String), &d.UI)
	}
	backgrounds, err := r.Backgrounds(ctx, appKey)
	if err != nil {
		return nil, err
	}
	d.Backgrounds = backgrounds
	var riskCfg struct {
		Medium int `db:"risk_medium"`
		High   int `db:"risk_high"`
	}
	if err := r.conn.QueryRowCtx(ctx, &riskCfg, "SELECT risk_medium, risk_high FROM botguard_app WHERE id = ?", id); err != nil {
		return nil, err
	}
	d.RiskMedium, d.RiskHigh = riskCfg.Medium, riskCfg.High
	if err := r.conn.QueryRowsCtx(ctx, &d.ListEntries,
		"SELECT id, cidr, effect, remark, expires_at, created_at FROM botguard_list_entry WHERE app_id = ? ORDER BY id", id); err != nil {
		return nil, err
	}
	return &d, nil
}

// SetAppRisk stores per-app custom risk thresholds (0/0 restores gateway defaults).
func (r *AppAdmin) SetAppRisk(ctx context.Context, appKey string, medium, high int) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		if _, err := s.ExecCtx(ctx, "UPDATE botguard_app SET risk_medium = ?, risk_high = ? WHERE id = ?", medium, high, id); err != nil {
			return err
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

// AddListEntry inserts one normalized IP/CIDR allow or block rule. An already
// expired rule for the same CIDR is replaced in place; an active one answers
// domain.ErrDuplicate. Active rules per app are bounded by domain.MaxListEntries.
func (r *AppAdmin) AddListEntry(ctx context.Context, appKey string, e NewListEntry, now time.Time) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		var cur []struct {
			ID        int64        `db:"id"`
			CIDR      string       `db:"cidr"`
			ExpiresAt sql.NullTime `db:"expires_at"`
		}
		if err := s.QueryRowsCtx(ctx, &cur, "SELECT id, cidr, expires_at FROM botguard_list_entry WHERE app_id = ?", id); err != nil {
			return err
		}
		active := 0
		for _, row := range cur {
			expired := row.ExpiresAt.Valid && !row.ExpiresAt.Time.After(now)
			if row.CIDR == e.CIDR {
				if !expired {
					return domain.ErrDuplicate
				}
				if _, err := s.ExecCtx(ctx, "DELETE FROM botguard_list_entry WHERE id = ?", row.ID); err != nil {
					return err
				}
				continue
			}
			if !expired {
				active++
			}
		}
		if active >= domain.MaxListEntries {
			return ErrTooManyListEntries
		}
		if _, err := s.ExecCtx(ctx,
			"INSERT INTO botguard_list_entry (app_id, cidr, effect, remark, expires_at) VALUES (?, ?, ?, ?, ?)",
			id, e.CIDR, e.Effect, e.Remark, nullTime(e.ExpiresAt)); err != nil {
			if r.conn.IsDuplicate(err) {
				return domain.ErrDuplicate
			}
			return err
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

func (r *AppAdmin) RemoveListEntry(ctx context.Context, appKey, cidr string) error {
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		id, err := r.appIDForUpdate(ctx, s, appKey)
		if err != nil {
			return err
		}
		res, err := s.ExecCtx(ctx, "DELETE FROM botguard_list_entry WHERE app_id = ? AND cidr = ?", id, cidr)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return domain.ErrNotFound
		}
		if err := bumpPolicy(ctx, s, id); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}

// SetUI stores how the app's widgets look; an empty setting clears it.
// Widgets read it when they load, so issued challenges are unaffected.
func (r *AppAdmin) SetUI(ctx context.Context, appKey string, ui domain.AppUI) error {
	var value any
	if !ui.Empty() {
		b, err := json.Marshal(ui)
		if err != nil {
			return err
		}
		value = string(b)
	}
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		if _, err := r.appIDForUpdate(ctx, s, appKey); err != nil {
			return err
		}
		if _, err := s.ExecCtx(ctx, "UPDATE botguard_app SET ui_config = ? WHERE app_key = ?", value, appKey); err != nil {
			return err
		}
		return writeAudit(ctx, s, appKey)
	})
}
