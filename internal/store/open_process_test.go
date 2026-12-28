package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/origama/tubo/internal/domain"
)

// A real rollback-mode writer makes the journal switch return typed BUSY.
// Disable the native busy wait here so only our retry timer advances.
func TestEnableWALContention(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.db")
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(0)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		blocker, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Close()
		if _, err := blocker.ExecContext(t.Context(), `CREATE TABLE marker(id); BEGIN IMMEDIATE`); err != nil {
			t.Fatal(err)
		}

		start := time.Now()
		requireSQLiteBusy(t, enableWAL(t.Context(), db))
		if elapsed := time.Since(start); elapsed != 155*time.Millisecond {
			t.Fatalf("retry wait: %v", elapsed)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := enableWAL(ctx, db); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cancellation: %v", err)
		}
		// Release the lock while the next opener is in its first backoff.
		start = time.Now()
		done := make(chan error, 1)
		go func() { done <- enableWAL(t.Context(), db) }()
		synctest.Wait()
		if _, err := blocker.ExecContext(t.Context(), `ROLLBACK`); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil || time.Since(start) != 5*time.Millisecond {
			t.Fatalf("first retry: elapsed=%v err=%v", time.Since(start), err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		start = time.Now()
		if err := enableWAL(t.Context(), db); err == nil || time.Since(start) != 0 {
			t.Fatal("non-BUSY failure must return without retry")
		}
	})
}

func TestWALAndConnectionSettingsAcrossPool(t *testing.T) {
	t.Setenv("TUBO_HOME", t.TempDir())
	state, err := Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	// Holding both handles forces distinct physical SQLite connections.
	for range 2 {
		conn, err := state.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for query, want := range map[string]string{
			`PRAGMA journal_mode`: "wal",
			`PRAGMA foreign_keys`: "1",
			`PRAGMA busy_timeout`: "5000",
		} {
			var got string
			if err := conn.QueryRowContext(t.Context(), query).Scan(&got); err != nil || got != want {
				t.Errorf("%s: got %q, want %q: %v", query, got, want, err)
			}
		}
	}
}

func TestEnableWALRefusesUnsupportedMode(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := enableWAL(t.Context(), db); err == nil {
		t.Fatal("silently accepted non-WAL database")
	}
}

// A goroutine-only test cannot exercise SQLite's cross-process file locks.
// Each child has its own pool. Closing the shared gate releases all the
// already-started processes together, without guessing a startup sleep.
func TestConcurrentProcessOpen(t *testing.T) {
	if name := os.Getenv("TUBO_TEST_OPEN_WORKER"); name != "" {
		ready := os.NewFile(3, "ready")
		if _, err := ready.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		ready.Close()
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		state, err := Open(t.Context())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer state.Close()
		ref, err := domain.NewRef(domain.KindService, name)
		if err != nil {
			t.Fatal(err)
		}
		created, err := state.PutService(t.Context(), domain.ServiceSpec{Ref: ref, Kind: domain.ServiceHTTP, Target: "http://127.0.0.1:8080"})
		if err != nil || !created {
			t.Fatalf("PutService: created=%t err=%v", created, err)
		}
		return
	}
	for _, mode := range []string{"cold", "current", "upgrade"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("TUBO_HOME", home)
			path := filepath.Join(home, "state.db")
			if mode != "cold" {
				s, err := Open(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "upgrade" {
				// Start in rollback mode so competing openers must enable WAL.
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				var journal string
				if err := db.QueryRow(`PRAGMA journal_mode=DELETE`).Scan(&journal); err != nil || journal != "delete" {
					db.Close()
					t.Fatalf("upgrade fixture journal mode=%q: %v", journal, err)
				}
				if _, err = db.Exec(`ALTER TABLE invite_redemptions DROP COLUMN kind;
				UPDATE schema_migrations SET version=13 WHERE version=14;
				INSERT INTO invite_redemptions VALUES ('jti_prior','pip_prior','2026-01-01','ses_prior','client')`); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			const workers = 20
			raceOpenProcesses(t, workers)
			// Inspect without Store.Open: a repair on reopen would mask a failure.
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for query, want := range map[string]string{
				`PRAGMA journal_mode`:                        "wal",
				`PRAGMA integrity_check`:                     "ok",
				`SELECT MAX(version) FROM schema_migrations`: fmt.Sprint(SchemaVersion),
				`SELECT COUNT(*) FROM services`:              fmt.Sprint(workers),
			} {
				var got string
				if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
					t.Errorf("%s: got %q, want %q: %v", query, got, want, err)
				}
			}
			if mode == "upgrade" {
				var kind string
				if err := db.QueryRow(`SELECT kind FROM invite_redemptions WHERE jti='jti_prior'`).Scan(&kind); err != nil || kind != "scoped" {
					t.Fatalf("legacy redemption kind=%q: %v", kind, err)
				}
			}
		})
	}
}

func raceOpenProcesses(t *testing.T, workers int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	gate, release, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	defer release.Close()
	ready, notify, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	defer notify.Close()
	cmds := make([]*exec.Cmd, 0, workers)
	logs := make([]bytes.Buffer, workers)
	defer func() {
		cancel()
		for _, cmd := range cmds {
			if cmd.ProcessState == nil {
				_ = cmd.Wait()
			}
		}
	}()
	for i := range workers {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestConcurrentProcessOpen$")
		cmd.Env = append(os.Environ(), fmt.Sprintf("TUBO_TEST_OPEN_WORKER=worker%d", i), "GOMAXPROCS=2")
		cmd.Stdin = gate
		cmd.ExtraFiles = []*os.File{notify}
		cmd.Stdout, cmd.Stderr = &logs[i], &logs[i]
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	notify.Close()
	if _, err := io.ReadFull(ready, make([]byte, workers)); err != nil {
		t.Fatal(err)
	}
	release.Close()
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("worker %d: %v: %s", i, err, logs[i].String())
		}
	}
}
