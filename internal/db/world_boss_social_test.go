package db

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWorldBossSocialLegacyKeyMigrationPreservesState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-assist-only.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if store != nil {
			store.Close()
		}
	}()
	ctx := context.Background()
	owner, err := store.CreateCommander(ctx, CreateCommanderParams{AccountID: 101, Name: "Owner", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	helper, err := store.CreateCommander(ctx, CreateCommanderParams{AccountID: 102, Name: "Helper", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.conn.Exec(`DROP TABLE world_boss_assist_participants_v2;
	DROP TABLE world_boss_assist_participants_v1;
	CREATE TABLE world_boss_assist_participants_v1 (
	owner_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL,commander_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
	damage INTEGER NOT NULL DEFAULT 0,ships BLOB NOT NULL,pending_at INTEGER NOT NULL DEFAULT 0,
	template_id INTEGER NOT NULL,boss_level INTEGER NOT NULL,
	PRIMARY KEY(owner_id,expires_at,commander_id));`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.conn.Exec("INSERT INTO world_boss_assist_participants_v1 VALUES(?,?,?,123,?,999,24,1)", owner.ID, 2000, helper.ID, []byte("[7,8]"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SpendWorldBossAssistAttempt(ctx, helper.ID, 1000); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = nil
	for attempt := 0; attempt < 2; attempt++ {
		store, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := store.PendingWorldBossAssist(ctx, helper.ID)
		if err != nil || entry.Owner != owner.ID || entry.ExpiresAt != 2000 || entry.Damage != 123 ||
			entry.PendingAt != 999 || entry.Template != 24 || entry.Level != 1 || entry.BattleKey != 0 ||
			!reflect.DeepEqual(entry.Ships, []byte("[7,8]")) {
			t.Fatalf("legacy data changed: %+v %v", entry, err)
		}
		count, err := store.WorldBossAssistAttempts(ctx, helper.ID, 1000)
		if err != nil || count != 1 {
			t.Fatal("spent attempt changed", count, err)
		}
		var columns int
		if err := store.conn.QueryRow("SELECT count(*) FROM pragma_table_info('world_boss_assist_participants_v1')").Scan(&columns); err != nil || columns != 8 {
			t.Fatal("legacy positional INSERT shape altered", columns, err)
		}
		var version int
		supported, supportedErr := supportedSchemaVersion()
		if err := store.conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil || supportedErr != nil || version != supported {
			t.Fatal("schema version changed", version, err)
		}
		if attempt == 1 {
			entry.BattleKey = 321
			if err := store.SaveWorldBossAssist(ctx, entry); err != nil {
				t.Fatal(err)
			}
			got, err := store.PendingWorldBossAssist(ctx, helper.ID)
			if err != nil || !reflect.DeepEqual(entry, got) {
				t.Fatal("key/receipt roundtrip", got, err)
			}
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		store = nil
	}
}

func TestWorldBossSocialNineColumnImportOnlyOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nine-column-assist-only.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	owner, err := store.CreateCommander(ctx, CreateCommanderParams{AccountID: 201, Name: "Owner", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	helper, err := store.CreateCommander(ctx, CreateCommanderParams{AccountID: 202, Name: "Helper", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.conn.Exec(`DROP TABLE world_boss_assist_participants_v2;
	ALTER TABLE world_boss_assist_participants_v1 ADD COLUMN battle_key INTEGER NOT NULL DEFAULT 0`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.conn.Exec("INSERT INTO world_boss_assist_participants_v1 VALUES(?,?,?,123,?,999,24,1,321)", owner.ID, 2000, helper.ID, []byte("[7,8]"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.PendingWorldBossAssist(ctx, helper.ID)
	if err != nil || entry.BattleKey != 321 || entry.Damage != 123 || entry.Generation != 0 {
		t.Fatal("nine-column import loss", entry, err)
	}
	lastKey, err := store.LastWorldBossAssistKey(ctx, helper.ID)
	if err != nil || lastKey != 321 {
		t.Fatal("import lost previous key", lastKey, err)
	}
	if err := store.ClearPendingWorldBossAssists(ctx, helper.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.PendingWorldBossAssist(ctx, helper.ID); err == nil {
		t.Fatal("reopen resurrected cleared legacy receipt")
	}
	var damage, pending, key, columns int
	if err := store.conn.QueryRow("SELECT damage,pending_at,battle_key FROM world_boss_assist_participants_v1").Scan(&damage, &pending, &key); err != nil || damage != 123 || pending != 999 || key != 321 {
		t.Fatal("original nine-column evidence modified", err)
	}
	if err := store.conn.QueryRow("SELECT count(*) FROM pragma_table_info('world_boss_assist_participants_v1')").Scan(&columns); err != nil || columns != 9 {
		t.Fatal("existing schema changed", columns, err)
	}
}
