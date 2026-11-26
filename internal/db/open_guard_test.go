package db

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRejectsHigherVersionBeforeWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic-private-101.db")
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("CREATE TABLE sentinel(id INTEGER PRIMARY KEY, value TEXT); INSERT INTO sentinel VALUES(1,'keep-progress'); PRAGMA user_version=101;"); err != nil {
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
		if err != nil || version != maximum || maximum != 99 {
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