package db

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpWeaponBagMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "bag.db")
	// An extension already stored slots before the numbered migration.
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(`CREATE TABLE commander_spweapon_bag (
		commander_id INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE,
		extra INTEGER NOT NULL CHECK (extra BETWEEN 0 AND 1850));
		INSERT INTO commander_spweapon_bag VALUES (1, 20);`)
	if closeErr := conn.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if store != nil {
			store.Close()
		}
	})
	_, err = store.conn.Exec(`INSERT INTO commanders(id, account_id, name, starter_ship, registered_at)
		VALUES (1,1,'Old',101171,1), (2,2,'New',101171,1)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSpWeaponBagExtra(ctx, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("new commander already has an extension: %v", err)
	}
	if err := store.AddSpWeaponBagExtra(ctx, AddSpWeaponBagExtraParams{CommanderID: 1, Extra: 10}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetSpWeaponBagExtra(ctx, 1); err != nil || got != 30 {
		t.Fatalf("reopened slots = %d, err %v", got, err)
	}
	if _, err := store.conn.Exec("DELETE FROM commanders WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSpWeaponBagExtra(ctx, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted commander kept slots: %v", err)
	}
}

func TestSpWeaponBagSchemaConflict(t *testing.T) {
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "conflict.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE commander_spweapon_bag (commander_id INTEGER, extra INTEGER);
		INSERT INTO commander_spweapon_bag VALUES (1, 40); PRAGMA user_version=103;`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(conn); err == nil || !strings.Contains(err.Error(), "0104_spweapon_bag.sql") {
		t.Fatalf("incompatible table: %v", err)
	}
	var version, extra int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 103 {
		t.Fatalf("version %d, err %v", version, err)
	}
	if err := conn.QueryRow("SELECT extra FROM commander_spweapon_bag").Scan(&extra); err != nil || extra != 40 {
		t.Fatalf("old slots %d, err %v", extra, err)
	}
}
