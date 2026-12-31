package db

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestRushPaidMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "handover.db")
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	old, err := migrations.ReadFile("migrations/0040_chapter_auto.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec("CREATE TABLE commanders(id INTEGER PRIMARY KEY); INSERT INTO commanders VALUES (1);" + string(old) + `
		INSERT INTO chapter_auto_battles VALUES (1,0,4,1001003,2000,3000,120);
		PRAGMA user_version = 105;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(conn); err != nil {
		t.Fatal(err)
	}
	q := New(conn)
	paid := AddChapterAutoBattleParams{CommanderID: 1, Seq: 1, Type: 4, ChapterID: 1001003,
		FinishAt: 2120, TicketExpireAt: 3000, Seconds: 120, RushPaid: 3}
	if err := q.AddChapterAutoBattle(ctx, paid); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := migrate(reopened); err != nil {
		t.Fatal(err)
	}
	q = New(reopened)
	rows, err := q.ListChapterAutoBattles(ctx, 1)
	if err != nil || len(rows) != 2 || rows[0].RushPaid != 0 || rows[0].TicketExpireAt != 3000 ||
		rows[0].ChapterID != 1001003 || rows[1] != ChapterAutoBattle(paid) {
		t.Fatalf("reopened battles: %+v, err %v", rows, err)
	}
	export, err := q.AdminExportChapterAutoBattles(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var items []map[string]int64
	if err := json.Unmarshal([]byte(export), &items); err != nil || len(items) != 2 {
		t.Fatalf("bad battle export: %s, err %v", export, err)
	}
	for _, item := range items {
		if n, ok := item["rush_paid"]; !ok || n != 3*item["seq"] {
			t.Fatalf("payment missing from battle: %v", item)
		}
	}
	invalid := paid
	invalid.Seq = 2
	invalid.TicketExpireAt = 0
	if err := q.AddChapterAutoBattle(ctx, invalid); err == nil {
		t.Fatal("accepted payment without a permit")
	}
	invalid.TicketExpireAt = 3000
	invalid.Type = 1
	if err := q.AddChapterAutoBattle(ctx, invalid); err == nil {
		t.Fatal("accepted a Rush payment on a campaign sortie")
	}
}
