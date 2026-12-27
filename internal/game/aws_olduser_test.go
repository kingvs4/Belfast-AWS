package game

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 44 (2026-12-08): the "olduser" window part (gamedata.NewUser.Old):
// activities 8086/8088/8097/8099/8108/8110/8122/8124 run for the commanders
// registered before the part's date, over the window's timer.

const ouRaw = `[["olduser",[[2024,11,7],[0,0,0]]],["timer",[[2024,11,21],[0,0,0]],[[2024,12,12],[23,59,59]]]]`

func TestOldUserWindowParses(t *testing.T) {
	var window gamedata.Window
	if err := json.Unmarshal([]byte(ouRaw), &window); err != nil {
		t.Fatal(err)
	}
	if window.NewUser == nil || !window.NewUser.Old || window.Start.IsZero() || window.Open(time.Date(2024, 11, 25, 0, 0, 0, 0, gamedata.Zone())) {
		t.Fatalf("window %+v", window)
	}
	registered := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, gamedata.Zone()) }
	if _, end, ok := window.NewUser.Span(registered(2023, 5, 1), window.End); !ok || !end.Equal(window.End) {
		t.Fatalf("an old commander: end %v ok=%v", end, ok)
	}
	if _, _, ok := window.NewUser.Span(registered(2024, 11, 8), window.End); ok {
		t.Fatal("a commander registered after the date is an old user")
	}
	// the new commander side is untouched
	var fresh gamedata.Window
	if err := json.Unmarshal([]byte(`[["newuser",0,21,[[2024,11,7],[0,0,0]]],["timer",[[2024,11,21],[0,0,0]],[[2025,4,16],[23,59,59]]]]`), &fresh); err != nil || fresh.NewUser == nil || fresh.NewUser.Old {
		t.Fatalf("newuser window %+v err=%v", fresh, err)
	}
	if _, _, ok := fresh.NewUser.Span(registered(2023, 5, 1), fresh.End); ok {
		t.Fatal("newuser opened for a commander registered before")
	}
}

// the commander's own activity list: an old commander gets it, a newer one does not
func TestOldUserActivityPerCommander(t *testing.T) {
	game, player, now := fullManualFixture(t)
	const id = 8088
	original, ok := activityConfigs[id]
	if !ok {
		t.Fatalf("activity %d is not in the table", id)
	}
	t.Cleanup(func() { activityConfigs[id] = original })
	run := func(since time.Time) bool {
		pinned := original
		pinned.Time = gamedata.Window{Start: now.Add(-time.Hour), End: now.Add(time.Hour), NewUser: &gamedata.NewUser{Since: since, Old: true}}
		activityConfigs[id] = pinned
		own, err := newUserActivities(context.Background(), game.DB.Queries, player.ID, now)
		if err != nil {
			t.Fatal(err)
		}
		_, has := own[id]
		return has
	}
	// the fixture commander registered an hour ago
	if !run(now) {
		t.Fatal("a commander registered before the date did not get the old user activity")
	}
	if run(now.Add(-2 * time.Hour)) {
		t.Fatal("a commander registered after the date got the old user activity")
	}
}
