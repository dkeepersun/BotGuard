package repository

import (
	"context"
	"errors"

	"github.com/dkeepersun/BotGuard/internal/domain"
	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

// ConsumedToken is a durable SQL record of a consumed verification token for
// actions opting into DurableConsume, preventing double-spend or idempotency
// loss across Redis master-replica failover.
type ConsumedToken struct {
	AppID         int64  `db:"app_id"`
	TokenHash     string `db:"token_hash"`
	RequestID     string `db:"request_id"`
	RequestDigest string `db:"request_digest"`
	Outcome       string `db:"outcome"`
	ConsumedAt    int64  `db:"consumed_at"`
	ExpiresAt     int64  `db:"expires_at"`
}

// TokenLedger manages botguard_consumed_token in SQL.
type TokenLedger struct {
	conn *store.DB
}

func NewTokenLedger(conn *store.DB) *TokenLedger {
	if conn == nil {
		return nil
	}
	return &TokenLedger{conn: conn}
}

const consumedColumns = "app_id, token_hash, request_id, request_digest, outcome, consumed_at, expires_at"

// ByRequestID looks up a durable verify record by (appID, requestID).
func (l *TokenLedger) ByRequestID(ctx context.Context, appID int64, requestID string) (*ConsumedToken, error) {
	var row ConsumedToken
	err := l.conn.QueryRowCtx(ctx, &row,
		"SELECT "+consumedColumns+" FROM botguard_consumed_token WHERE app_id = ? AND request_id = ?",
		appID, requestID)
	if errors.Is(err, sqlx.ErrNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ByTokenHash looks up a durable verify record by (appID, tokenHash).
func (l *TokenLedger) ByTokenHash(ctx context.Context, appID int64, tokenHash string) (*ConsumedToken, error) {
	var row ConsumedToken
	err := l.conn.QueryRowCtx(ctx, &row,
		"SELECT "+consumedColumns+" FROM botguard_consumed_token WHERE app_id = ? AND token_hash = ?",
		appID, tokenHash)
	if errors.Is(err, sqlx.ErrNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// Record inserts a consumed token row. A primary-key conflict on
// (app_id, token_hash) or unique-key conflict on (app_id, request_id) returns
// domain.ErrDuplicate so the caller can resolve concurrent failover races.
func (l *TokenLedger) Record(ctx context.Context, rec ConsumedToken) error {
	_, err := l.conn.ExecCtx(ctx,
		"INSERT INTO botguard_consumed_token ("+consumedColumns+") VALUES (?, ?, ?, ?, ?, ?, ?)",
		rec.AppID, rec.TokenHash, rec.RequestID, rec.RequestDigest, rec.Outcome, rec.ConsumedAt, rec.ExpiresAt)
	if l.conn.IsDuplicate(err) {
		return domain.ErrDuplicate
	}
	return err
}

// DeleteExpired removes consumed token ledger rows whose expires_at <= nowUnix.
func (l *TokenLedger) DeleteExpired(ctx context.Context, nowUnix int64) (int64, error) {
	if l == nil || l.conn == nil {
		return 0, nil
	}
	res, err := l.conn.ExecCtx(ctx,
		"DELETE FROM botguard_consumed_token WHERE expires_at <= ?", nowUnix)
	if err != nil {
		if l.conn.IsMissingTable(err) {
			return 0, nil
		}
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
