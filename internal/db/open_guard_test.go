package db

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRejectsHigherVersionBeforeWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic-private-future.db")
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	maximum, err := supportedSchemaVersion()
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	if _, err := conn.Exec(fmt.Sprintf("CREATE TABLE sentinel(id INTEGER PRIMARY KEY, value TEXT); INSERT INTO sentinel VALUES(1,'keep-progress'); PRAGMA user_version=%d;", maximum+1)); err != nil {
		conn.Close()
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if store != nil {
		store.Close()
		t.Fatal("higher-version database opened")
	}
	if err == nil || !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("expected clear schema rejection, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected save changed", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("rejected save created journal sidecar %s: %v", suffix, err)
		}
	}
}

func TestOpenSupportedSchemaReopensWithExistingExtensions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic-current.db")
	for attempt := 0; attempt < 2; attempt++ {
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var version, extensions int
		if err := store.conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			t.Fatal(err)
		}
		maximum, err := supportedSchemaVersion()
		if err != nil || version != maximum {
			t.Fatalf("schema version=%d supported=%d err=%v", version, maximum, err)
		}
		if err := store.conn.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('campaign_battle_beginnings_v1','world_boss_assist_attempts_v1','world_boss_assist_participants_v1')").Scan(&extensions); err != nil || extensions != 3 {
			t.Fatalf("extension schemas=%d err=%v", extensions, err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenExistingCgPaintings(t *testing.T) {
	// An extension may have created this table before numbered migration 0100.
	// Seed it before Open so the normal migration path sees an existing table.
	seed := func(t *testing.T, schema string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "paintings.db")
		conn, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = conn.Exec(schema)
		if closeErr := conn.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("PreservesSelectionAndOwnership", func(t *testing.T) {
		path := seed(t, `CREATE TABLE commander_cg_paintings (
			commander_id INTEGER PRIMARY KEY, current_id INTEGER NOT NULL DEFAULT 0,
			owned TEXT NOT NULL DEFAULT '[]');
			INSERT INTO commander_cg_paintings VALUES (1, 42, '[42,43]');`)
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		row, err := store.GetCgPainting(t.Context(), 1)
		if err != nil || row.CurrentID != 42 || len(row.Owned) != 2 || row.Owned[0] != 42 || row.Owned[1] != 43 {
			t.Fatalf("painting after upgrade: %+v, err %v", row, err)
		}
	})

	t.Run("RejectsUnrelatedSchema", func(t *testing.T) {
		path := seed(t, `CREATE TABLE commander_cg_paintings (legacy_id INTEGER PRIMARY KEY);`)
		store, err := Open(path)
		if store != nil {
			store.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "0100_cg_paintings.sql") {
			t.Fatalf("expected incompatible painting table to stop migration 0100, got %v", err)
		}
	})
}
