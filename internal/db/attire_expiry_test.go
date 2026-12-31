package db

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestAttireExpiryStorage(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "attire.db")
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
		VALUES (1,1,'First',101171,1), (2,2,'Other',101171,1);
		INSERT INTO attire_frames VALUES (1,14,300), (1,15,300), (2,14,300)`)
	if err != nil {
		t.Fatal(err)
	}
	key := GetAttireFrameEndParams{CommanderID: 1, DropType: 14, FrameID: 300}
	set := SetAttireFrameEndParams{CommanderID: 1, DropType: 14, FrameID: 300, ExpiresAt: 2300000000}
	if err := store.SetAttireFrameEnd(ctx, set); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key GetAttireFrameEndParams
		end uint32
	}{
		{key, set.ExpiresAt},
		{GetAttireFrameEndParams{CommanderID: 1, DropType: 15, FrameID: 300}, 0},
		{GetAttireFrameEndParams{CommanderID: 2, DropType: 14, FrameID: 300}, 0},
	} {
		if got, err := store.GetAttireFrameEnd(ctx, tc.key); err != nil || got != tc.end {
			t.Fatalf("reopened %+v: %d, want %d, err %v", tc.key, got, tc.end, err)
		}
	}
	if _, err := store.ArchivesDeleteAttireFrame(ctx, ArchivesDeleteAttireFrameParams(key)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetAttireFrameEnd(ctx, key); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("revoked frame: %v", err)
	}
	if err := store.SetAttireFrameEnd(ctx, set); err == nil {
		t.Fatal("accepted expiry without ownership")
	}
	if err := store.AddAttireFrame(ctx, AddAttireFrameParams(key)); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetAttireFrameEnd(ctx, key); err != nil || got != 0 {
		t.Fatalf("stale end after removal: %d, err %v", got, err)
	}
}
