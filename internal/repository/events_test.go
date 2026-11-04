package repository_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/dkeepersun/BotGuard/internal/repository"
	"github.com/dkeepersun/BotGuard/internal/testdb"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestEventLogSearch(t *testing.T) {
	_, db := testdb.Open(t)
	ctx := context.Background()
	log := repository.NewEventLog(db)
	base := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC).UnixMilli()
	var evs []repository.AppEvent
	// 250 events: more than one INSERT, two apps, every tenth one failed
	// with reasons, and a few sharing one millisecond.
	for i := range 250 {
		e := repository.Event{At: base + int64(i/2)*1000, Type: repository.EventSolve, Action: "login", Kind: "slider", Result: "pass",
			Level: "low", IP: "aaaaaaaaaaaa", Pointer: "mouse", Device: "Windows · Chrome"}
		if i%10 == 0 {
			e.Result, e.Level, e.Reasons = "ANSWER_INVALID", "high", []string{"CDP", "IP_CHANGED"}
		}
		if i == 7 {
			e.Type, e.RequestID, e.Reasons = repository.EventVerify, "req-7", []string{"IP_CHANGED_X"}
		}
		evs = append(evs, repository.AppEvent{AppID: int64(1 + i%2), Event: e})
	}
	// Long values are cut to their columns instead of failing the batch.
	evs = append(evs, repository.AppEvent{AppID: 1, Event: repository.Event{At: base - 1, Type: "solve", Result: strings.Repeat("X", 80), Device: strings.Repeat("d", 200)}})
	if err := log.Insert(ctx, evs); err != nil {
		t.Fatal(err)
	}

	all, err := log.Search(ctx, repository.EventQuery{Limit: repository.MaxEventPage})
	if err != nil || len(all) != 251 {
		t.Fatalf("all: %d %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].At > all[i-1].At || all[i].At == all[i-1].At && all[i].ID > all[i-1].ID {
			t.Fatalf("order at %d", i)
		}
	}
	if all[0].Reasons != nil || all[0].Device != "Windows · Chrome" {
		t.Fatalf("newest: %+v", all[0])
	}

	count := func(q repository.EventQuery) int {
		q.Limit = repository.MaxEventPage
		got, err := log.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	for name, c := range map[string]struct {
		q    repository.EventQuery
		want int
	}{
		"app":          {repository.EventQuery{AppIDs: []int64{2}}, 125},
		"apps":         {repository.EventQuery{AppIDs: []int64{1, 2}}, 251},
		"fail":         {repository.EventQuery{Result: "fail"}, 26},
		"code":         {repository.EventQuery{Result: "ANSWER_INVALID"}, 25},
		"pass":         {repository.EventQuery{Result: "pass"}, 225},
		"reason":       {repository.EventQuery{Reason: "IP_CHANGED"}, 25},
		"reason exact": {repository.EventQuery{Reason: "IP_CHANGED_X"}, 1},
		"wildcard":     {repository.EventQuery{Reason: "IP%"}, 0},
		"underscore":   {repository.EventQuery{Reason: "IP_CHANGE_"}, 0},
		"level":        {repository.EventQuery{Level: "high"}, 25},
		"verify":       {repository.EventQuery{Type: "verify", RequestID: "req-7"}, 1},
		"time":         {repository.EventQuery{From: base + 10_000, To: base + 20_000}, 20},
		"ip":           {repository.EventQuery{IP: "aaaaaaaaaaaa", Kind: "slider", Action: "login"}, 250},
	} {
		if got := count(c.q); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}

	// Pages follow the cursor without gaps or repeats, also across events
	// in the same millisecond.
	seen := map[int64]bool{}
	q := repository.EventQuery{Limit: 7}
	for {
		page, err := log.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page {
			if seen[e.ID] {
				t.Fatalf("repeat %d", e.ID)
			}
			seen[e.ID] = true
		}
		if len(page) < 7 {
			break
		}
		last := page[len(page)-1]
		q.After = &repository.EventCursor{At: last.At, ID: last.ID}
	}
	if len(seen) != 251 {
		t.Fatalf("paged %d", len(seen))
	}

	// Retention deletes events by event time, in batches.
	day := 24 * time.Hour
	now := time.UnixMilli(base + 60_000).Add(30 * day)
	p, err := repository.NewRetention(db, 0, 0, 30*day).Purge(ctx, now)
	if err != nil || p.Events != 121 {
		t.Fatalf("purge %+v %v", p, err)
	}
	if n := count(repository.EventQuery{}); n != 130 {
		t.Fatalf("left %d", n)
	}
}

// EventSync moves every app's queue into the database, and puts a batch
// back when the database refuses it.
func TestEventSync(t *testing.T) {
	_, db := testdb.Open(t)
	ctx := context.Background()
	mr := miniredis.RunT(t)
	stats := repository.NewStats(redis.New(mr.Addr(), redis.WithIdentity()))
	at := time.Now()
	for i := range 25 {
		app := int64(1 + i%2)
		if err := stats.Record(ctx, app, at, nil, &repository.Event{At: int64(1000 + i), Type: repository.EventSolve, Result: "pass"}); err != nil {
			t.Fatal(err)
		}
	}
	log := repository.NewEventLog(db)
	apps := []int64{1, 2, 3}
	sync := &repository.EventSync{Stats: stats, Log: log, Batch: 4, PassLimit: 10,
		Apps: func(context.Context) ([]int64, error) { return apps, nil }}
	// PassLimit bounds each app per pass, so 25 events take two passes.
	n, err := sync.Once(ctx)
	if err != nil || n != 20 {
		t.Fatalf("first pass %d %v", n, err)
	}
	if n, err = sync.Once(ctx); err != nil || n != 5 {
		t.Fatalf("second pass %d %v", n, err)
	}
	got, _ := log.Search(ctx, repository.EventQuery{AppIDs: []int64{1}, Limit: 100})
	if len(got) != 13 || got[0].At != 1024 || got[len(got)-1].At != 1000 {
		t.Fatalf("app 1: %d", len(got))
	}

	// Without the table the batch goes back to the queue, and nothing is
	// lost once the table is back.
	if err := stats.Record(ctx, 1, at, nil, &repository.Event{At: 2000, Type: repository.EventVerify, Result: "pass"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecCtx(ctx, "ALTER TABLE botguard_event RENAME TO botguard_event_away"); err != nil {
		t.Fatal(err)
	}
	if _, err := sync.Once(ctx); err == nil || !log.MissingTable(err) {
		t.Fatalf("missing table: %v", err)
	}
	if _, err := db.ExecCtx(ctx, "ALTER TABLE botguard_event_away RENAME TO botguard_event"); err != nil {
		t.Fatal(err)
	}
	if n, err := sync.Once(ctx); err != nil || n != 1 {
		t.Fatalf("after restore %d %v", n, err)
	}

	sync.Apps = func(context.Context) ([]int64, error) { return nil, errors.New("db down") }
	if _, err := sync.Once(ctx); err == nil {
		t.Fatal("apps error ignored")
	}
}
