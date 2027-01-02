package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

const (
	MaxPolicySnapshots  = 50
	AutoPreRollbackNote = "回滚前自动快照"
)

type SnapshotAction struct {
	Action              string   `json:"action"`
	Enabled             bool     `json:"enabled"`
	Mode                string   `json:"mode"`
	Kinds               []string `json:"kinds"`
	ClientSelect        bool     `json:"client_select"`
	Puzzles             int      `json:"puzzles"`
	Difficulty          uint64   `json:"difficulty"`
	RequireIntent       bool     `json:"require_intent"`
	DurableConsume      bool     `json:"durable_consume"`
	SecurityLevel       string   `json:"security_level,omitempty"`
	RejectExactIPChange bool     `json:"reject_exact_ip_change,omitempty"`
}

type SnapshotListEntry struct {
	CIDR      string     `json:"cidr"`
	Effect    string     `json:"effect"`
	Remark    string     `json:"remark,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type PolicySnapshotData struct {
	RiskMedium int                 `json:"risk_medium"`
	RiskHigh   int                 `json:"risk_high"`
	BgMode     string              `json:"bg_mode"`
	BgBuiltin  *bool               `json:"bg_builtin,omitempty"`
	UIConfig   domain.AppUI        `json:"ui_config"`
	Origins    []string            `json:"origins"`
	Actions    []SnapshotAction    `json:"actions"`
	IPList     []SnapshotListEntry `json:"ip_list"`
}

type PolicySnapshot struct {
	ID            int64     `db:"id"`
	AppID         int64     `db:"app_id"`
	PolicyVersion int64     `db:"policy_version"`
	Note          string    `db:"note"`
	Actor         string    `db:"actor"`
	SnapshotJSON  string    `db:"snapshot_json"`
	CreatedAt     time.Time `db:"created_at"`
}

func (s PolicySnapshot) ParseData() (PolicySnapshotData, error) {
	var d PolicySnapshotData
	err := json.Unmarshal([]byte(s.SnapshotJSON), &d)
	return d, err
}

type snapshotAppRow struct {
	ID            int64          `db:"id"`
	PolicyVersion int64          `db:"active_policy_version"`
	BgMode        string         `db:"background_mode"`
	BgBuiltin     bool           `db:"background_builtin"`
	UI            sql.NullString `db:"ui_config"`
	RiskMedium    int            `db:"risk_medium"`
	RiskHigh      int            `db:"risk_high"`
}

func (r *AppAdmin) lockSnapshotApp(ctx context.Context, s sqlx.Session, appKey string) (snapshotAppRow, error) {
	var row snapshotAppRow
	err := s.QueryRowCtx(ctx, &row,
		"SELECT id, active_policy_version, background_mode, background_builtin, ui_config, risk_medium, risk_high FROM botguard_app WHERE app_key = ?"+r.conn.ForUpdate(),
		appKey)
	if errors.Is(err, sqlx.ErrNotFound) {
		return snapshotAppRow{}, domain.ErrNotFound
	}
	return row, err
}

func captureSnapshotJSON(ctx context.Context, s sqlx.Session, app snapshotAppRow) (string, error) {
	origins := make([]string, 0)
	if err := s.QueryRowsCtx(ctx, &origins, "SELECT origin FROM botguard_app_origin WHERE app_id = ? ORDER BY origin", app.ID); err != nil {
		return "", err
	}
	var actRows []ActionDetail
	if err := s.QueryRowsCtx(ctx, &actRows,
		"SELECT action, enabled, challenge_mode, challenge_kinds, client_select, pow_puzzles, pow_difficulty, require_intent, durable_consume, security_level, reject_exact_ip_change FROM botguard_app_action WHERE app_id = ? ORDER BY action",
		app.ID); err != nil {
		return "", err
	}
	actions := make([]SnapshotAction, 0, len(actRows))
	for _, a := range actRows {
		actions = append(actions, SnapshotAction{
			Action:              a.Action,
			Enabled:             a.Enabled,
			Mode:                a.Mode,
			Kinds:               ParseKinds(a.Kinds),
			ClientSelect:        a.Client,
			Puzzles:             a.Puzzles,
			Difficulty:          a.Difficulty,
			RequireIntent:       a.RequireIntent,
			DurableConsume:      a.DurableConsume,
			SecurityLevel:       domain.NormalizeSecurityLevel(a.SecurityLevel),
			RejectExactIPChange: a.RejectExactIPChange,
		})
	}
	var listRows []ListEntryDetail
	if err := s.QueryRowsCtx(ctx, &listRows,
		"SELECT id, cidr, effect, remark, expires_at, created_at FROM botguard_list_entry WHERE app_id = ? ORDER BY id",
		app.ID); err != nil {
		return "", err
	}
	ipList := make([]SnapshotListEntry, 0, len(listRows))
	for _, lr := range listRows {
		var exp *time.Time
		if lr.ExpiresAt.Valid {
			t := lr.ExpiresAt.Time.UTC()
			exp = &t
		}
		ipList = append(ipList, SnapshotListEntry{
			CIDR:      lr.CIDR,
			Effect:    lr.Effect,
			Remark:    lr.Remark,
			ExpiresAt: exp,
		})
	}
	var ui domain.AppUI
	if app.UI.Valid && app.UI.String != "" {
		_ = json.Unmarshal([]byte(app.UI.String), &ui)
	}
	builtin := app.BgBuiltin
	data := PolicySnapshotData{
		RiskMedium: app.RiskMedium,
		RiskHigh:   app.RiskHigh,
		BgMode:     app.BgMode,
		BgBuiltin:  &builtin,
		UIConfig:   ui,
		Origins:    origins,
		Actions:    actions,
		IPList:     ipList,
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func insertAndPruneSnapshot(ctx context.Context, s sqlx.Session, appID, policyVersion int64, note, actorName, snapJSON string) (int64, error) {
	res, err := s.ExecCtx(ctx,
		"INSERT INTO botguard_policy_snapshot (app_id, policy_version, note, actor, snapshot_json) VALUES (?, ?, ?, ?, ?)",
		appID, policyVersion, truncate(note, 255), truncate(actorName, 64), snapJSON)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	var cutoff []int64
	if err := s.QueryRowsCtx(ctx, &cutoff,
		"SELECT id FROM botguard_policy_snapshot WHERE app_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?",
		appID, MaxPolicySnapshots-1); err != nil {
		return 0, err
	}
	if len(cutoff) == 1 {
		if _, err := s.ExecCtx(ctx,
			"DELETE FROM botguard_policy_snapshot WHERE app_id = ? AND id < ?",
			appID, cutoff[0]); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func resolveSnapshotActor(ctx context.Context, actorName, clientIP string) (string, string) {
	if a, ok := ctx.Value(actorKey{}).(actor); ok {
		if actorName == "" {
			actorName = a.name
		}
		if clientIP == "" {
			clientIP = a.ip
		}
	}
	if actorName == "" {
		actorName = "system"
	}
	return actorName, clientIP
}

// SavePolicySnapshot captures the app's current policy configuration into
// botguard_policy_snapshot, prunes snapshots older than MaxPolicySnapshots,
// and writes a botguard_audit_log entry in the same transaction.
func (r *AppAdmin) SavePolicySnapshot(ctx context.Context, appKey, note, actorName, clientIP, reqID string) (*PolicySnapshot, error) {
	actorName, clientIP = resolveSnapshotActor(ctx, actorName, clientIP)
	var out PolicySnapshot
	err := r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		app, err := r.lockSnapshotApp(ctx, s, appKey)
		if err != nil {
			return err
		}
		snapJSON, err := captureSnapshotJSON(ctx, s, app)
		if err != nil {
			return err
		}
		id, err := insertAndPruneSnapshot(ctx, s, app.ID, app.PolicyVersion, note, actorName, snapJSON)
		if err != nil {
			return err
		}
		detail := map[string]any{
			"snapshot_id":    id,
			"policy_version": app.PolicyVersion,
		}
		if note != "" {
			detail["note"] = note
		}
		if reqID != "" {
			detail["request_id"] = reqID
		}
		if err := writeAudit(WithAudit(ctx, AuditEntry{
			Actor:     actorName,
			Operation: "policy.snapshot",
			Target:    appKey,
			Detail:    detail,
			IP:        clientIP,
		}), s, appKey); err != nil {
			return err
		}
		return s.QueryRowCtx(ctx, &out,
			"SELECT id, app_id, policy_version, note, actor, snapshot_json, created_at FROM botguard_policy_snapshot WHERE id = ?",
			id)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPolicySnapshots lists an app's saved policy snapshots, newest first.
func (r *AppAdmin) ListPolicySnapshots(ctx context.Context, appKey string) ([]PolicySnapshot, error) {
	var appID int64
	err := r.conn.QueryRowCtx(ctx, &appID, "SELECT id FROM botguard_app WHERE app_key = ?", appKey)
	if errors.Is(err, sqlx.ErrNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var out []PolicySnapshot
	err = r.conn.QueryRowsCtx(ctx, &out,
		"SELECT id, app_id, policy_version, note, actor, snapshot_json, created_at FROM botguard_policy_snapshot WHERE app_id = ? ORDER BY id DESC",
		appID)
	return out, err
}

func validateSnapshotData(d *PolicySnapshotData) error {
	if !(d.RiskMedium == 0 && d.RiskHigh == 0) && !(d.RiskMedium >= 1 && d.RiskMedium < d.RiskHigh && d.RiskHigh <= 101) {
		return fmt.Errorf("invalid snapshot risk thresholds (%d/%d)", d.RiskMedium, d.RiskHigh)
	}
	if d.BgMode == "" {
		d.BgMode = domain.BackgroundMixed
	}
	if !domain.ValidBackgroundMode(d.BgMode) {
		return fmt.Errorf("invalid snapshot background mode %q", d.BgMode)
	}
	if err := d.UIConfig.Validate(); err != nil {
		return fmt.Errorf("invalid snapshot ui_config: %w", err)
	}
	for i, o := range d.Origins {
		n, ok := domain.NormalizeOriginPattern(o)
		if !ok {
			return fmt.Errorf("invalid snapshot origin %q", o)
		}
		d.Origins[i] = n
	}
	for i := range d.Actions {
		a := &d.Actions[i]
		if !domain.ValidAction(a.Action) || !domain.ValidMode(a.Mode) || a.Puzzles < 1 || a.Difficulty < 1 {
			return fmt.Errorf("invalid snapshot action %q", a.Action)
		}
		if a.SecurityLevel == "" {
			a.SecurityLevel = domain.SecurityStandard
		} else if !domain.ValidSecurityLevel(a.SecurityLevel) {
			return fmt.Errorf("invalid snapshot action security_level %q", a.SecurityLevel)
		}
		a.Kinds = ParseKinds(strings.Join(a.Kinds, ","))
	}
	for i := range d.IPList {
		le := &d.IPList[i]
		p, ok := domain.NormalizeCIDR(le.CIDR)
		if !ok || !domain.ValidListEffect(le.Effect) {
			return fmt.Errorf("invalid snapshot list entry %q (%s)", le.CIDR, le.Effect)
		}
		le.CIDR = p.String()
	}
	return nil
}

// RollbackPolicySnapshot atomically saves a pre-rollback snapshot
// ("回滚前自动快照"), restores the target snapshot's configuration onto the app,
// increments active_policy_version, and records an audit log entry.
func (r *AppAdmin) RollbackPolicySnapshot(ctx context.Context, appKey string, snapshotID int64, actorName, clientIP, reqID string) error {
	actorName, clientIP = resolveSnapshotActor(ctx, actorName, clientIP)
	return r.conn.TransactCtx(ctx, func(ctx context.Context, s sqlx.Session) error {
		app, err := r.lockSnapshotApp(ctx, s, appKey)
		if err != nil {
			return err
		}
		var target PolicySnapshot
		err = s.QueryRowCtx(ctx, &target,
			"SELECT id, app_id, policy_version, note, actor, snapshot_json, created_at FROM botguard_policy_snapshot WHERE id = ? AND app_id = ?",
			snapshotID, app.ID)
		if errors.Is(err, sqlx.ErrNotFound) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		data, err := target.ParseData()
		if err != nil {
			return fmt.Errorf("parse snapshot %d: %w", snapshotID, err)
		}
		if err := validateSnapshotData(&data); err != nil {
			return err
		}

		preJSON, err := captureSnapshotJSON(ctx, s, app)
		if err != nil {
			return err
		}
		preID, err := insertAndPruneSnapshot(ctx, s, app.ID, app.PolicyVersion, AutoPreRollbackNote, actorName, preJSON)
		if err != nil {
			return err
		}

		var uiVal any
		if !data.UIConfig.Empty() {
			b, err := json.Marshal(data.UIConfig)
			if err != nil {
				return err
			}
			uiVal = string(b)
		}
		bgBuiltin := app.BgBuiltin
		if data.BgBuiltin != nil {
			bgBuiltin = *data.BgBuiltin
		}
		if _, err := s.ExecCtx(ctx,
			"UPDATE botguard_app SET risk_medium = ?, risk_high = ?, background_mode = ?, background_builtin = ?, ui_config = ?, active_policy_version = active_policy_version + 1 WHERE id = ?",
			data.RiskMedium, data.RiskHigh, data.BgMode, bgBuiltin, uiVal, app.ID); err != nil {
			return err
		}

		if _, err := s.ExecCtx(ctx, "DELETE FROM botguard_app_origin WHERE app_id = ?", app.ID); err != nil {
			return err
		}
		for _, o := range data.Origins {
			if _, err := s.ExecCtx(ctx, "INSERT INTO botguard_app_origin (app_id, origin) VALUES (?, ?)", app.ID, o); err != nil {
				return err
			}
		}

		if _, err := s.ExecCtx(ctx, "DELETE FROM botguard_app_action WHERE app_id = ?", app.ID); err != nil {
			return err
		}
		for _, a := range data.Actions {
			if _, err := s.ExecCtx(ctx,
				`INSERT INTO botguard_app_action (app_id, action, enabled, challenge_mode, challenge_kinds, client_select, pow_puzzles, pow_difficulty, require_intent, durable_consume, security_level, reject_exact_ip_change)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				app.ID, a.Action, a.Enabled, a.Mode, strings.Join(a.Kinds, ","), a.ClientSelect, a.Puzzles, a.Difficulty, a.RequireIntent, a.DurableConsume, domain.NormalizeSecurityLevel(a.SecurityLevel), a.RejectExactIPChange); err != nil {
				return err
			}
		}

		if _, err := s.ExecCtx(ctx, "DELETE FROM botguard_list_entry WHERE app_id = ?", app.ID); err != nil {
			return err
		}
		for _, le := range data.IPList {
			if _, err := s.ExecCtx(ctx,
				"INSERT INTO botguard_list_entry (app_id, cidr, effect, remark, expires_at) VALUES (?, ?, ?, ?, ?)",
				app.ID, le.CIDR, le.Effect, le.Remark, nullTime(le.ExpiresAt)); err != nil {
				return err
			}
		}

		detail := map[string]any{
			"snapshot_id":     snapshotID,
			"target_version":  target.PolicyVersion,
			"pre_snapshot_id": preID,
			"policy_version":  app.PolicyVersion + 1,
		}
		if reqID != "" {
			detail["request_id"] = reqID
		}
		return writeAudit(WithAudit(ctx, AuditEntry{
			Actor:     actorName,
			Operation: "policy.rollback",
			Target:    appKey,
			Detail:    detail,
			IP:        clientIP,
		}), s, appKey)
	})
}
