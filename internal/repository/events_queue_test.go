package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Events queue for the database oldest first; a full queue drops the oldest
// and counts them, and requeued events come out first again.
func TestStatsEventQueue(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewStats(redis.New(mr.Addr(), redis.WithIdentity()))
	s.QueueLimit = 4
	ctx := context.Background()
	at := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	for i := 1; i <= 6; i++ {
		if err := s.Record(ctx, 7, at, []string{"solve"}, &Event{At: int64(i), Type: EventSolve, Result: "pass"}); err != nil {
			t.Fatal(err)
		}
	}
	// Counters without an event queue nothing.
	if err := s.Record(ctx, 7, at, []string{"issue"}, nil); err != nil {
		t.Fatal(err)
	}
	if ttl := mr.TTL("bg:{7}:eventq"); ttl <= 0 || ttl > s.QueueTTL {
		t.Fatalf("queue ttl %v", ttl)
	}
	hours, _ := s.Hours(ctx, 7, at, at)
	if got := hours[0].Counts[FieldEventsDropped]; got != 2 {
		t.Fatalf("dropped %d", got)
	}
	got, err := s.TakeQueued(ctx, 7, 3)
	if err != nil || len(got) != 3 || got[0].At != 3 || got[2].At != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.Requeue(ctx, 7, got[1:]); err != nil {
		t.Fatal(err)
	}
	got, _ = s.TakeQueued(ctx, 7, 10)
	if len(got) != 3 || got[0].At != 4 || got[1].At != 5 || got[2].At != 6 {
		t.Fatalf("after requeue %+v", got)
	}
	if got, _ := s.TakeQueued(ctx, 7, 10); len(got) != 0 {
		t.Fatalf("not drained: %+v", got)
	}
	// QueueLimit 0 keeps the recent list but queues nothing.
	s.QueueLimit = 0
	if err := s.Record(ctx, 8, at, nil, &Event{At: 1, Type: EventVerify}); err != nil {
		t.Fatal(err)
	}
	if mr.Exists("bg:{8}:eventq") {
		t.Fatal("queued with limit 0")
	}
	if evs, _ := s.Events(ctx, 8, 10); len(evs) != 1 {
		t.Fatal("recent list missing")
	}
}
