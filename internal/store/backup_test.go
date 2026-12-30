package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTest(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(Config{Driver: "sqlite", DataSource: path})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func closeTest(t *testing.T, db *DB) {
	t.Helper()
	raw, err := db.Raw()
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if db.lock != nil {
		db.lock.Close()
	}
}

func exec(t *testing.T, db *DB, q string) {
	t.Helper()
	if _, err := db.ExecCtx(context.Background(), q); err != nil {
		t.Fatal(err)
	}
}

func rows(t *testing.T, path string) (n int) {
	t.Helper()
	if err := with(path, func(db *sql.DB) error { return db.QueryRow("SELECT count(*) FROM t").Scan(&n) }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSnapshotAndRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, bak := filepath.Join(dir, "bg.db"), filepath.Join(dir, "bak.db")
	db := openTest(t, path)
	exec(t, db, "CREATE TABLE t (k TEXT)")
	exec(t, db, "INSERT INTO t VALUES ('a'), ('b')")
	// The rows are still in the -wal file: this is what a plain copy loses.
	if st, err := os.Stat(path + "-wal"); err != nil || st.Size() == 0 {
		t.Fatalf("no wal: %v", err)
	}
	if err := Snapshot(ctx, db, bak); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(bak); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if n := rows(t, bak); n != 2 {
		t.Fatalf("backup has %d rows", n)
	}
	if err := Snapshot(ctx, db, bak); err == nil {
		t.Fatal("overwrote a backup")
	}
	exec(t, db, "INSERT INTO t VALUES ('c')")

	keep := filepath.Join(dir, "old.db")
	ok := func(*sql.DB) error { return nil }
	if _, err := Restore(ctx, path, bak, keep, ok); !errors.Is(err, ErrInUse) {
		t.Fatalf("restored under a live connection: %v", err)
	}
	exec(t, db, "INSERT INTO t VALUES ('d')")
	closeTest(t, db)

	if _, err := Restore(ctx, path, bak, keep, func(*sql.DB) error { return errors.New("no") }); err == nil {
		t.Fatal("check ignored")
	}
	if n := rows(t, path); n != 4 {
		t.Fatalf("a rejected restore changed the database: %d rows", n)
	}
	if got, err := Restore(ctx, path, bak, keep, ok); err != nil || got != keep {
		t.Fatal(got, err)
	}
	if a, b := rows(t, path), rows(t, keep); a != 2 || b != 4 {
		t.Fatalf("restored %d, kept %d", a, b)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) > 0 {
		t.Fatalf("left %v", left)
	}
}

// A copy of botguard.db together with its -wal file is still complete.
func TestRestoreRawCopyWithWAL(t *testing.T) {
	dir := t.TempDir()
	path, in := filepath.Join(dir, "bg.db"), filepath.Join(dir, "copy.db")
	db := openTest(t, path)
	exec(t, db, "CREATE TABLE t (k TEXT)")
	exec(t, db, "INSERT INTO t VALUES ('a')")
	for _, s := range []string{"", "-wal"} {
		b, err := os.ReadFile(path + s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in+s, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	closeTest(t, db)
	target := filepath.Join(dir, "new", "bg.db")
	if old, err := Restore(context.Background(), target, in, target+".old", func(*sql.DB) error { return nil }); err != nil || old != "" {
		t.Fatal(old, err)
	}
	if n := rows(t, target); n != 1 {
		t.Fatalf("%d rows", n)
	}
}

func TestRestoreDamaged(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, bak := filepath.Join(dir, "bg.db"), filepath.Join(dir, "bak.db")
	db := openTest(t, path)
	exec(t, db, "CREATE TABLE t (k TEXT)")
	if err := Snapshot(ctx, db, bak); err != nil {
		t.Fatal(err)
	}
	closeTest(t, db)
	junk := []byte(strings.Repeat("not a database ", 1000))
	bad := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(bad, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	ok := func(*sql.DB) error { return nil }
	if _, err := Restore(ctx, path, bad, path+".old", ok); err == nil {
		t.Fatal("restored a damaged backup")
	}
	// Replacing a damaged database is what restore is for.
	if err := os.WriteFile(path, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, path, bak, path+".old", ok); err != nil {
		t.Fatal(err)
	}
	if n := rows(t, path); n != 0 {
		t.Fatalf("%d rows", n)
	}
}

// A leftover log must not be replayed into the restored database.
func TestRestoreIgnoresLeftoverWAL(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, bak := filepath.Join(dir, "bg.db"), filepath.Join(dir, "bak.db")
	db := openTest(t, path)
	exec(t, db, "CREATE TABLE t (k TEXT)")
	if err := Snapshot(ctx, db, bak); err != nil {
		t.Fatal(err)
	}
	exec(t, db, "INSERT INTO t VALUES ('old')")
	target := filepath.Join(dir, "new", "bg.db")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"-wal", "-shm"} { // as after kill -9 with bg.db deleted
		b, err := os.ReadFile(path + s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target+s, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	closeTest(t, db)
	keep := target + ".old"
	if got, err := Restore(ctx, target, bak, keep, func(*sql.DB) error { return nil }); err != nil || got != keep {
		t.Fatal(got, err)
	}
	if n := rows(t, target); n != 0 {
		t.Fatalf("the old log came back: %d rows", n)
	}
	if _, err := os.Stat(keep + "-wal"); err != nil {
		t.Fatal(err)
	}
}

// An idle service has no connection open; the directory lock still counts.
func TestRestoreSeesIdleProcess(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, bak := filepath.Join(dir, "bg.db"), filepath.Join(dir, "bak.db")
	db := openTest(t, path)
	if db.lock == nil {
		t.Skip("no flock here")
	}
	exec(t, db, "CREATE TABLE t (k TEXT)")
	if err := Snapshot(ctx, db, bak); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.Raw()
	raw.Close()
	ok := func(*sql.DB) error { return nil }
	if _, err := Restore(ctx, path, bak, path+".old", ok); !errors.Is(err, ErrInUse) {
		t.Fatalf("restored under an idle process: %v", err)
	}
	db.lock.Close()
	if _, err := Restore(ctx, path, bak, path+".old", ok); err != nil {
		t.Fatal(err)
	}
}
