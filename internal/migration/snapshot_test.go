package migration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dkeepersun/BotGuard/internal/store"
)

func applyFirst(t *testing.T, path string, n int) *store.DB {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(store.Config{Driver: "sqlite", DataSource: path})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := Load(store.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Raw()
	if err != nil {
		t.Fatal(err)
	}
	r, err := open(ctx, raw, store.SQLite, ms[:n])
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Up(ctx); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestPrepareSnapshotsBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := applyFirst(t, filepath.Join(dir, "bg.db"), 2)
	ms, _ := Load(store.SQLite)
	var said []string
	warn := func(s string) { said = append(said, s) }
	if _, err := Prepare(ctx, db, warn); err != nil {
		t.Fatal(err)
	}
	copies, _ := filepath.Glob(filepath.Join(dir, "backups", "*"))
	want := filepath.Join(dir, "backups", "before-0008.db")
	if len(copies) != 1 || copies[0] != want || len(said) != 1 || !strings.Contains(said[0], want) {
		t.Fatalf("copies %v, said %v", copies, said)
	}
	bak, err := store.Open(store.Config{Driver: "sqlite", DataSource: want})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := bak.Raw()
	if v, err := Applied(ctx, raw, store.SQLite); err != nil || v != ms[1].Version {
		t.Fatalf("copy is at %d %v", v, err)
	}
	raw.Close()
	// Up to date now: nothing more to copy.
	if p, err := Snapshot(ctx, db); err != nil || p != "" {
		t.Fatal(p, err)
	}
}

func TestSnapshotSkipsAndPrunes(t *testing.T) {
	ctx := context.Background()
	fresh := t.TempDir()
	db, err := store.Open(store.Config{Driver: "sqlite", DataSource: filepath.Join(fresh, "bg.db")})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := Snapshot(ctx, db); err != nil || p != "" {
		t.Fatalf("new database: %q %v", p, err)
	}

	dir := t.TempDir()
	db = applyFirst(t, filepath.Join(dir, "bg.db"), 2)
	t.Setenv(SkipSnapshotEnv, "1")
	if p, err := Snapshot(ctx, db); err != nil || p != "" {
		t.Fatalf("skipped: %q %v", p, err)
	}
	t.Setenv(SkipSnapshotEnv, "")
	bdir := filepath.Join(dir, "backups")
	os.MkdirAll(bdir, 0o700)
	for _, n := range []string{"before-0004.db", "before-0005.db", "before-0006.db", "mine.db"} {
		os.WriteFile(filepath.Join(bdir, n), nil, 0o600)
	}
	if _, err := Snapshot(ctx, db); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(bdir, "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if got := strings.Join(left, " "); got != "before-0005.db before-0006.db before-0008.db mine.db" {
		t.Fatal(got)
	}
}

// A failed copy must not keep a service from starting.
func TestPrepareGoesOnWithoutSnapshot(t *testing.T) {
	dir := t.TempDir()
	db := applyFirst(t, filepath.Join(dir, "bg.db"), 2)
	if err := os.WriteFile(filepath.Join(dir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	warned := false
	done, err := Prepare(context.Background(), db, func(string) { warned = true })
	if err != nil || !warned || len(done) == 0 {
		t.Fatal(done, warned, err)
	}
}
