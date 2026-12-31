package db

import (
	"path/filepath"
	"testing"
)

func TestCommanderRecordsBackfill(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "records.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if store != nil {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	exec := func(query string) {
		t.Helper()
		if _, err := store.conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	// Exercise the embedded upgrade with old counters, a player with no
	// history and a pre-existing row. Reapplying must preserve all three.
	exec(`INSERT INTO commanders(id, account_id, name, starter_ship, registered_at)
		VALUES (1,1,'Old',101171,1), (2,2,'New',101171,1), (3,3,'Recorded',101171,1);
		INSERT INTO commander_task_counters (commander_id, sub_type, target, value)
		VALUES (1,27,0,18), (1,27,1,11), (1,80,0,7), (1,80,2,99), (3,27,0,40);
		INSERT INTO commander_exercise (commander_id, season, best_rank, fight_count, refilled_at)
		VALUES (1,1,6,5,1);`)
	if err := store.AddRecords(ctx, AddRecordsParams{CommanderID: 3, Attacks: 8, Wins: 6, BestRank: 9}); err != nil {
		t.Fatal(err)
	}
	migration, err := migrations.ReadFile("migrations/0103_commander_records.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	check := func(want CommanderRecord) {
		t.Helper()
		got, err := store.GetRecords(ctx, want.CommanderID)
		if err != nil || got != want {
			t.Fatalf("records %+v, want %+v, err %v", got, want, err)
		}
	}
	old := CommanderRecord{CommanderID: 1, Exercises: 18, ExerciseWins: 11, Commissions: 7, BestRank: 6}
	check(old)
	if err := store.AddRecords(ctx, AddRecordsParams{CommanderID: 1, Attacks: 1, Wins: 1, BestRank: 1}); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE commander_task_counters SET value = 999")
	exec(string(migration))
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old.Attacks, old.Wins = 1, 1
	check(old)
	check(CommanderRecord{CommanderID: 2, BestRank: 1})
	check(CommanderRecord{CommanderID: 3, Attacks: 8, Wins: 6, BestRank: 9})
}
