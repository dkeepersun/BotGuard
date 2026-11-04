package repository

import (
	"context"
	"strings"
	"time"

	"github.com/dkeepersun/BotGuard/internal/store"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/sqlx"
)

// EventLog keeps solve and verify events in the database, for search over
// longer periods than the Redis list holds (docs/admin.md 事件检索). Only
// the console writes it, from the queue the gateway fills (EventSync).
type EventLog struct{ db *store.DB }

func NewEventLog(db *store.DB) *EventLog { return &EventLog{db: db} }

// MissingTable reports an error from a database not yet migrated to the
// event table.
func (l *EventLog) MissingTable(err error) bool { return l.db.IsMissingTable(err) }

// AppEvent is an event with the app it belongs to.
type AppEvent struct {
	AppID int64
	Event
}

// StoredEvent is one row of the event log.
type StoredEvent struct {
	ID    int64
	AppID int64
	Event
}

// insertRows bounds one INSERT: 13 columns stay far below both dialects'
// placeholder limits.
const insertRows = 200

const eventColumns = "app_id, at_ms, type, action, kind, result, level, reasons, ip_tag, request_id, pointer, device"

// Insert stores events in one transaction, so a failed call stores none of
// them and can be retried whole. Values longer than their columns are cut,
// so one odd event cannot fail the batch.
func (l *EventLog) Insert(ctx context.Context, evs []AppEvent) error {
	return l.db.TransactCtx(ctx, func(ctx context.Context, tx sqlx.Session) error { return insertEvents(ctx, tx, evs) })
}

func insertEvents(ctx context.Context, tx sqlx.Session, evs []AppEvent) error {
	for len(evs) > 0 {
		n := min(len(evs), insertRows)
		var b strings.Builder
		b.WriteString("INSERT INTO botguard_event (" + eventColumns + ") VALUES ")
		args := make([]any, 0, n*12)
		for i, e := range evs[:n] {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
			args = append(args, e.AppID, e.At, truncate(e.Type, 8), truncate(e.Action, 64), truncate(e.Kind, 32),
				truncate(e.Result, 32), truncate(e.Level, 8), joinReasons(e.Reasons), truncate(e.IP, 12),
				truncate(e.RequestID, 64), truncate(e.Pointer, 8), truncate(e.Device, 64))
		}
		if _, err := tx.ExecCtx(ctx, b.String(), args...); err != nil {
			return err
		}
		evs = evs[n:]
	}
	return nil
}

// joinReasons stores codes as ",A,B," so one can be matched with LIKE
// '%,A,%' without matching a code it is a prefix of. Codes that would not
// fit whole are left out.
func joinReasons(rs []string) string {
	if len(rs) == 0 {
		return ""
	}
	out := ","
	for _, r := range rs {
		if r == "" || strings.ContainsAny(r, ",%") || len(out)+len(r)+1 > 512 {
			continue
		}
		out += r + ","
	}
	if out == "," {
		return ""
	}
	return out
}

func splitReasons(s string) []string {
	s = strings.Trim(s, ",")
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// EventCursor marks where a page of results ended: the next page starts
// after this event.
type EventCursor struct {
	At int64
	ID int64
}

// EventQuery filters the event log; zero fields match everything.
type EventQuery struct {
	// AppIDs limits the search to these apps; empty is every app.
	AppIDs []int64
	// From and To bound the event time in unix milliseconds, [From, To).
	From, To int64
	Type     string
	// Result is "pass", "fail" (anything but pass) or one exact code.
	Result    string
	Level     string
	Reason    string
	Action    string
	Kind      string
	IP        string
	RequestID string
	// After continues from the last event of the previous page.
	After *EventCursor
	Limit int
}

// MaxEventPage bounds one page of search results.
const MaxEventPage = 500

// likeEscape escapes LIKE wildcards with '!', the escape character every
// query here declares.
func likeEscape(s string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s)
}

// Search returns events newest first. It never counts the matches: on a
// large table that would scan every row in range. Ask for one more than a
// page to learn whether another page follows.
func (l *EventLog) Search(ctx context.Context, q EventQuery) ([]StoredEvent, error) {
	where, args := []string{"1=1"}, []any{}
	add := func(cond string, v ...any) { where, args = append(where, cond), append(args, v...) }
	if len(q.AppIDs) > 0 {
		add("app_id IN ("+strings.TrimSuffix(strings.Repeat("?, ", len(q.AppIDs)), ", ")+")", int64sToAny(q.AppIDs)...)
	}
	if q.From > 0 {
		add("at_ms >= ?", q.From)
	}
	if q.To > 0 {
		add("at_ms < ?", q.To)
	}
	for _, f := range [][2]string{{"type", q.Type}, {"level", q.Level}, {"action", q.Action}, {"kind", q.Kind}, {"ip_tag", q.IP}, {"request_id", q.RequestID}} {
		if f[1] != "" {
			add(f[0]+" = ?", f[1])
		}
	}
	switch q.Result {
	case "":
	case "fail":
		add("result <> ?", "pass")
	default:
		add("result = ?", q.Result)
	}
	if q.Reason != "" {
		add("reasons LIKE ? ESCAPE '!'", "%,"+likeEscape(q.Reason)+",%")
	}
	if c := q.After; c != nil {
		add("(at_ms < ? OR (at_ms = ? AND id < ?))", c.At, c.At, c.ID)
	}
	if q.Limit <= 0 || q.Limit > MaxEventPage+1 {
		q.Limit = 50
	}
	type row struct {
		ID        int64  `db:"id"`
		AppID     int64  `db:"app_id"`
		At        int64  `db:"at_ms"`
		Type      string `db:"type"`
		Action    string `db:"action"`
		Kind      string `db:"kind"`
		Result    string `db:"result"`
		Level     string `db:"level"`
		Reasons   string `db:"reasons"`
		IP        string `db:"ip_tag"`
		RequestID string `db:"request_id"`
		Pointer   string `db:"pointer"`
		Device    string `db:"device"`
	}
	var rows []row
	err := l.db.QueryRowsCtx(ctx, &rows, "SELECT id, "+eventColumns+" FROM botguard_event WHERE "+strings.Join(where, " AND ")+
		" ORDER BY at_ms DESC, id DESC LIMIT ?", append(args, q.Limit)...)
	if err != nil {
		return nil, err
	}
	out := make([]StoredEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, StoredEvent{ID: r.ID, AppID: r.AppID, Event: Event{At: r.At, Type: r.Type, Action: r.Action, Kind: r.Kind,
			Result: r.Result, Level: r.Level, Reasons: splitReasons(r.Reasons), IP: r.IP, RequestID: r.RequestID, Pointer: r.Pointer, Device: r.Device}})
	}
	return out, nil
}

func int64sToAny(v []int64) []any {
	out := make([]any, len(v))
	for i, x := range v {
		out[i] = x
	}
	return out
}

// EventSync moves queued events from Redis into the event log. Several
// consoles may run it at once: taking from a queue is atomic, so each event
// is stored by one of them.
type EventSync struct {
	Stats *Stats
	Log   *EventLog
	// Apps lists the ids whose queues are drained.
	Apps func(ctx context.Context) ([]int64, error)
	// Batch is how many events are taken from one queue at a time.
	Batch int
	// PassLimit bounds the events one pass stores per app, so one flooded
	// app cannot hold up the others for long.
	PassLimit int
}

// Once drains every app's queue once and reports how many events it stored.
// Events whose insert fails are put back for the next pass.
func (s *EventSync) Once(ctx context.Context) (int, error) {
	ids, err := s.Apps(ctx)
	if err != nil {
		return 0, err
	}
	batch, limit := max(1, s.Batch), max(1, s.PassLimit)
	stored := 0
	for _, id := range ids {
		for done := 0; done < limit; {
			evs, err := s.Stats.TakeQueued(ctx, id, min(batch, limit-done))
			if err != nil {
				return stored, err
			}
			if len(evs) == 0 {
				break
			}
			rows := make([]AppEvent, len(evs))
			for i, e := range evs {
				rows[i] = AppEvent{AppID: id, Event: e}
			}
			if err := s.Log.Insert(ctx, rows); err != nil {
				if rerr := s.Stats.Requeue(ctx, id, evs); rerr != nil {
					logx.WithContext(ctx).Errorf("requeue %d events of app %d: %v", len(evs), id, rerr)
				}
				return stored, err
			}
			stored += len(evs)
			done += len(evs)
			if len(evs) < batch {
				break
			}
		}
	}
	return stored, nil
}

// Run drains the queues every interval until ctx ends. A database without
// the event table yet (MySQL before "botguard-ctl migrate up") is reported
// once, and the events wait in Redis.
func (s *EventSync) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	reported := false
	for {
		_, err := s.Once(ctx)
		switch {
		case err == nil:
			reported = false
		case s.Log.MissingTable(err):
			if !reported {
				logx.WithContext(ctx).Errorf("event log: table missing, run botguard-ctl migrate up; events wait in Redis")
				reported = true
			}
		default:
			logx.WithContext(ctx).Errorf("event log: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
