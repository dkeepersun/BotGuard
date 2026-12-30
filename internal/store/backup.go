package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrInUse reports that another process still has the database open.
var ErrInUse = errors.New("数据库正在使用中")

// Snapshot writes a consistent copy of an open SQLite database to out, which
// must not exist yet. Services may keep writing meanwhile. Copying the file
// by hand is not equivalent: recent commits may still be in the -wal file.
func Snapshot(ctx context.Context, db *DB, out string) (err error) {
	if db.Driver != SQLite {
		return errors.New("只支持 SQLite")
	}
	if _, err := os.Lstat(out); err == nil {
		return fmt.Errorf("%s 已存在", out)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := db.Raw()
	if err != nil {
		return err
	}
	var pages, pageSize uint64
	if err := raw.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		return err
	}
	if err := raw.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		return err
	}
	if err := checkSpace(filepath.Dir(out), pages*pageSize); err != nil {
		return err
	}
	// VACUUM INTO accepts an existing empty file, so create it owner-only
	// first instead of leaving the mode to the umask.
	f, err := os.CreateTemp(filepath.Dir(out), ".snapshot-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Close()
	defer removeDB(tmp)
	if _, err := raw.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return fmt.Errorf("写入快照失败：%w", err)
	}
	if err := settle(ctx, tmp); err != nil {
		return fmt.Errorf("快照校验失败：%w", err)
	}
	if err := os.Rename(tmp, out); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(out)); err != nil {
		_ = os.Remove(out)
		return err
	}
	return nil
}

// Restore replaces the SQLite file at path with the backup in, and returns
// where the previous database went ("" when there was none). Every process
// using the database must be stopped. check sees the backup before anything
// is replaced. in may also be a raw copy that still has its -wal file.
//
// path names a complete database at every moment, so a crash halfway cannot
// make the next start create an empty one.
func Restore(ctx context.Context, path, in, keepAs string, check func(*sql.DB) error) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	src, err := os.Stat(in)
	if err != nil {
		return "", err
	}
	if !src.Mode().IsRegular() {
		return "", fmt.Errorf("%s 不是文件", in)
	}
	cur, err := os.Stat(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if exists && os.SameFile(src, cur) {
		return "", errors.New("备份文件就是当前数据库")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	size := uint64(src.Size())
	if st, err := os.Stat(in + "-wal"); err == nil {
		size += uint64(st.Size())
	}
	if err := checkSpace(filepath.Dir(path), size); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".restore-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer removeDB(tmp)
	err = copyInto(f, in)
	if err == nil {
		var w *os.File
		if _, serr := os.Stat(in + "-wal"); serr == nil {
			if w, err = os.OpenFile(tmp+"-wal", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
				err = copyInto(w, in+"-wal")
			}
		}
	}
	if err != nil {
		return "", err
	}
	if err := settle(ctx, tmp); err != nil {
		return "", fmt.Errorf("备份文件校验失败：%w", err)
	}
	if err := with(tmp, check); err != nil {
		return "", err
	}

	lock, err := lockDir(filepath.Dir(path), true, 0)
	if err != nil {
		return "", err
	}
	if lock != nil {
		defer lock.Close()
	}
	// Leaving WAL mode needs every other connection gone, which also finds
	// programs that do not take the lock. A database too damaged to open
	// cannot answer; replacing it is what restore is for.
	if exists {
		if err := leaveWAL(ctx, path); isBusy(err) {
			return "", ErrInUse
		}
	}
	sidecars := []string{"-wal", "-shm", "-journal"}
	for _, s := range append([]string{""}, sidecars...) {
		if _, err := os.Lstat(keepAs + s); err == nil {
			return "", fmt.Errorf("%s 已存在", keepAs+s)
		}
	}
	// Whatever is left of the old log must go first, even when the database
	// file itself is gone: SQLite would replay it into the restored one.
	var moved []string
	undo := func() {
		for _, s := range moved {
			_ = os.Rename(keepAs+s, path+s)
		}
	}
	for _, s := range sidecars {
		if err := os.Rename(path+s, keepAs+s); err == nil {
			moved = append(moved, s)
		} else if !errors.Is(err, os.ErrNotExist) {
			undo()
			return "", err
		}
	}
	linked := false
	if exists {
		if err := os.Link(path, keepAs); err == nil {
			linked = true
		} else if err := os.Rename(path, keepAs); err == nil { // no hard links here
			moved = append(moved, "")
		} else {
			undo()
			return "", err
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		if linked {
			_ = os.Remove(keepAs)
		}
		undo()
		return "", err
	}
	if !exists && len(moved) == 0 {
		keepAs = ""
	}
	// The new database is in place. Failing now would tell the caller that
	// nothing changed, so this last flush is best effort.
	_ = syncDir(filepath.Dir(path))
	return keepAs, nil
}

// settle folds a -wal file into the database, checks it and flushes it to
// disk, so that the one file is complete.
func settle(ctx context.Context, path string) error {
	if err := leaveWAL(ctx, path); err != nil {
		return err
	}
	if err := with(path, func(db *sql.DB) error {
		var res string
		if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&res); err != nil {
			return err
		}
		if res != "ok" {
			return errors.New(res)
		}
		return nil
	}); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func leaveWAL(ctx context.Context, path string) error {
	return with(path, func(db *sql.DB) error {
		var mode string
		if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
			return err
		}
		if !strings.EqualFold(mode, "delete") {
			return fmt.Errorf("journal_mode 仍为 %s", mode)
		}
		return nil
	})
}

// with runs fn on one plain connection: the service DSN would switch the
// file back to WAL.
func with(path string, fn func(*sql.DB) error) error {
	db, err := sql.Open("sqlite", "file:"+path+"?_busy_timeout=2000")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return fn(db)
}

func isBusy(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	primary := se.Code() & 0xff
	return primary == sqlite3.SQLITE_BUSY || primary == sqlite3.SQLITE_LOCKED
}

func copyInto(dst *os.File, src string) error {
	defer dst.Close()
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if _, err := io.Copy(dst, in); err != nil {
		return err
	}
	return dst.Close()
}

func removeDB(path string) {
	for _, s := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + s)
	}
}

// checkSpace refuses a copy that would nearly fill the disk the live
// database may be on.
func checkSpace(dir string, need uint64) error {
	const reserve = 64 << 20
	free, ok := freeBytes(dir)
	if ok && free < need+reserve {
		return fmt.Errorf("%s 所在磁盘空间不足：需要约 %d MB，可用 %d MB", dir, (need+reserve)>>20, free>>20)
	}
	return nil
}
