package game

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 140: picking a Capsule Rerun (rerun.go, CS_11214 handleRerunActivate),
// which no test sent before. No change to the game code. The periods are the
// test's own (published over the snapshot, put back after), so the test
// doesn't hang on the day it runs. SC_11215 can't be read: what is checked is
// the picks stored (ListRemasters), the activities started (GetActivity) and
// SC_11213 (rerunState).

func rr140Window(start, end time.Time) rerunTimer {
	return rerunTimer{Timer: gamedata.Window{Start: start, End: end}}
}

// rr140Periods publishes timers as the rerun periods until the test ends.
func rr140Periods(t *testing.T, timers map[uint32]rerunTimer) {
	t.Helper()
	original := activitySnapshot()
	data := original
	data.rerunTimers = timers
	publishActivities(data)
	t.Cleanup(func() { publishActivities(original) })
}

func rr140Client(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	if rows, err := g.DB.ListRemasters(context.Background(), player.ID); err != nil || len(rows) != 0 {
		t.Fatalf("picks before: %v %v", rows, err)
	}
	return g, &connection.Client{CommanderID: player.ID}
}

func rr140Pick(t *testing.T, g *Game, c *connection.Client, id uint32) {
	t.Helper()
	must(t, g.handleRerunActivate(c, &protobuf.CS_11214{ActivityReId: proto.Uint32(id)}))
}

// rr140Picks are the commander's picks: package -> period.
func rr140Picks(t *testing.T, g *Game, c *connection.Client) map[uint32]uint32 {
	t.Helper()
	rows, err := g.DB.ListRemasters(context.Background(), c.CommanderID)
	must(t, err)
	picks := map[uint32]uint32{}
	for _, row := range rows {
		picks[row.RemasterID] = row.TimerID
	}
	return picks
}

func rr140State(t *testing.T, g *Game, c *connection.Client, act uint32) (db.CommanderActivity, bool) {
	t.Helper()
	state, err := g.DB.GetActivity(context.Background(), db.GetActivityParams{CommanderID: c.CommanderID, ActivityID: act})
	if errors.Is(err, sql.ErrNoRows) {
		return state, false
	}
	must(t, err)
	return state, true
}

func rr140WantPicks(t *testing.T, g *Game, c *connection.Client, what string, want map[uint32]uint32) {
	t.Helper()
	if got := rr140Picks(t, g, c); !maps.Equal(got, want) {
		t.Fatalf("%s: picks %v, want %v", what, got, want)
	}
}

func TestRR140Refused(t *testing.T) {
	g, c := rr140Client(t)
	now := time.Now()
	// no period open
	rr140Periods(t, map[uint32]rerunTimer{2: rr140Window(now.Add(480*time.Hour), now.Add(720*time.Hour))})
	if open := openRerunTimer(now); open != 0 {
		t.Fatalf("period %d open", open)
	}
	rr140Pick(t, g, c, 2)
	rr140WantPicks(t, g, c, "no period", map[uint32]uint32{})
	if _, ok := rr140State(t, g, c, 1000002); ok {
		t.Fatal("no period: 1000002 started")
	}
	// an unknown package
	rr140Periods(t, map[uint32]rerunTimer{1: rr140Window(now.Add(-24*time.Hour), now.Add(240*time.Hour))})
	if _, ok := activitySnapshot().rerunConfigs[999999]; ok {
		t.Fatal("package 999999 exists")
	}
	rr140Pick(t, g, c, 999999)
	rr140WantPicks(t, g, c, "unknown package", map[uint32]uint32{})
}

func TestRR140Pick(t *testing.T) {
	g, c := rr140Client(t)
	ctx := context.Background()
	now := time.Now()
	data := activitySnapshot()
	config := data.rerunConfigs[2]
	if config.IsSpecial == 1 || data.rerunConfigs[1].IsSpecial != 1 || !slices.Contains(config.ActID, 1000009) {
		t.Fatalf("packages: 2 %+v, 1 special %d", config, data.rerunConfigs[1].IsSpecial)
	}
	if data.configs[1000009].Type != activityTypeTaskList || data.configs[1000000].Type != activityTypePTBuff {
		t.Fatalf("types %d %d", data.configs[1000009].Type, data.configs[1000000].Type)
	}
	// the PT the commander already holds goes with the PT activity
	var ptAct, ptItem uint32
	for _, act := range config.ActID {
		if pt, ok := ptMark2Config(data.configs[act]); ok {
			ptAct, ptItem = act, pt.PT
		}
	}
	if ptAct == 0 {
		t.Fatal("package 2 has no PT mark2 activity")
	}
	must(t, g.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: c.CommanderID, ItemID: ptItem, Amount: 500}))
	held, err := g.DB.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: c.CommanderID, ItemID: ptItem})
	must(t, err)
	if held == 0 {
		t.Fatal("no PT held")
	}

	start := startOfDay(now).AddDate(0, 0, -1)
	future := rr140Window(now.Add(480*time.Hour), now.Add(720*time.Hour))
	rr140Periods(t, map[uint32]rerunTimer{1: rr140Window(start, now.Add(240*time.Hour)), 2: future})
	for _, act := range append(slices.Clone(config.ActID), 1000000, 1000023) {
		if _, ok := rr140State(t, g, c, act); ok {
			t.Fatalf("%d started before the pick", act)
		}
	}
	rr140Pick(t, g, c, 2)
	rr140WantPicks(t, g, c, "package 2", map[uint32]uint32{2: 1})
	started := 0
	for _, act := range config.ActID {
		activity, ok := data.configs[act]
		if !ok {
			continue
		}
		state, ok := rr140State(t, g, c, act)
		if !ok {
			t.Fatalf("%d not started", act)
		}
		want := newActivityStateAt(activity, start)
		if act == 1000009 {
			// No tasks have been accepted, so the page shows the latest
			// open day of the rerun that started yesterday.
			want.Data3 = 2
		}
		if act == ptAct {
			want.Data4, want.Data1 = held, max(want.Data1, held)
		}
		if state.Data1 != want.Data1 || state.Data2 != want.Data2 || state.Data3 != want.Data3 || state.Data4 != want.Data4 {
			t.Errorf("%d (type %d): %+v, want %+v", act, activity.Type, state, want)
		}
		started++
	}
	if started < 10 {
		t.Fatalf("%d activities started", started)
	}
	// the period's start, not now
	if state, _ := rr140State(t, g, c, 1000009); state.Data1 != uint32(start.Unix()) {
		t.Fatalf("1000009 data1 %d, want %d", state.Data1, start.Unix())
	}
	if state, _ := rr140State(t, g, c, ptAct); state.Data4 != held || state.Data1 != held {
		t.Fatalf("PT %d: %+v, held %d", ptAct, state, held)
	}
	msg, err := rerunState(ctx, g.DB.Queries, c.CommanderID)
	must(t, err)
	if msg.GetActivityReTimerId() != 1 || msg.GetActivityReId() != 2 || !slices.Equal(msg.GetFinishReId(), []uint32{2}) {
		t.Fatalf("SC_11213: %v", msg)
	}

	// one pick a period: neither another package nor the special one
	rr140Pick(t, g, c, 3)
	rr140Pick(t, g, c, 1)
	rr140WantPicks(t, g, c, "same period", map[uint32]uint32{2: 1})
	for _, act := range []uint32{1000023, 1000000} {
		if _, ok := rr140State(t, g, c, act); ok {
			t.Fatalf("same period: %d started", act)
		}
	}
	// the first pick earlier than what follows (activated_at is in seconds)
	manualSQL(t, g, "UPDATE commander_remasters SET activated_at = activated_at - 200 WHERE commander_id = ?", c.CommanderID)

	// the next period: package 2 again refused, the special one picked
	past := rr140Window(now.Add(-720*time.Hour), now.Add(-480*time.Hour))
	start2 := time.Unix(now.Unix()-3600, 0)
	rr140Periods(t, map[uint32]rerunTimer{1: past, 2: rr140Window(start2, now.Add(240*time.Hour))})
	rr140Pick(t, g, c, 2)
	rr140WantPicks(t, g, c, "package 2 again", map[uint32]uint32{2: 1})
	rr140Pick(t, g, c, 1)
	rr140WantPicks(t, g, c, "special", map[uint32]uint32{2: 1, 1: 2})
	if state, ok := rr140State(t, g, c, 1000000); !ok || state.Data2 != uint32(start2.Unix()) {
		t.Fatalf("1000000: %v %+v, want data2 %d", ok, state, start2.Unix())
	}
	manualSQL(t, g, "UPDATE commander_remasters SET activated_at = activated_at - 100 WHERE commander_id = ? AND remaster_id = 1", c.CommanderID)

	// the special one again in a later period, once
	start3 := time.Unix(now.Unix()-60, 0)
	rr140Periods(t, map[uint32]rerunTimer{1: past, 2: rr140Window(now.Add(-400*time.Hour), now.Add(-300*time.Hour)), 3: rr140Window(start3, now.Add(240*time.Hour))})
	rr140Pick(t, g, c, 1)
	rr140WantPicks(t, g, c, "special again", map[uint32]uint32{2: 1, 1: 3})
	rr140Pick(t, g, c, 1)
	rr140WantPicks(t, g, c, "special twice a period", map[uint32]uint32{2: 1, 1: 3})
	msg, err = rerunState(ctx, g.DB.Queries, c.CommanderID)
	must(t, err)
	if msg.GetActivityReTimerId() != 3 || msg.GetActivityReId() != 1 || !slices.Equal(msg.GetFinishReId(), []uint32{2, 1}) {
		t.Fatalf("SC_11213 after the special: %v", msg)
	}
}

func TestRR140Stops(t *testing.T) {
	g, c := rr140Client(t)
	now := time.Now()
	config := activitySnapshot().rerunConfigs[2]
	if config.hours[1000006] != -12 || config.hours[1000003] != 0 || config.hours[1000001] != 156 {
		t.Fatalf("hours %v", config.hours)
	}
	// 6 hours left: what ends 12 hours before the period doesn't start
	rr140Periods(t, map[uint32]rerunTimer{1: rr140Window(now.Add(-24*time.Hour), now.Add(6*time.Hour))})
	rr140Pick(t, g, c, 2)
	rr140WantPicks(t, g, c, "package 2", map[uint32]uint32{2: 1})
	if _, ok := rr140State(t, g, c, 1000006); ok {
		t.Fatal("1000006 started although it ended")
	}
	for _, act := range []uint32{1000001, 1000003} {
		if _, ok := rr140State(t, g, c, act); !ok {
			t.Fatalf("%d not started", act)
		}
	}
}

func TestRR140Withheld(t *testing.T) {
	g, c := rr140Client(t)
	now := time.Now()
	data := activitySnapshot()
	if !slices.Contains(data.rerunConfigs[9].ActID, 1000150) || !rerunWithheld[1000150] {
		t.Fatal("1000150 is not a withheld activity of package 9")
	}
	if _, ok := data.configs[1000150]; !ok {
		t.Fatal("1000150 is not in activity_template")
	}
	rr140Periods(t, map[uint32]rerunTimer{1: rr140Window(now.Add(-24*time.Hour), now.Add(240*time.Hour))})
	rr140Pick(t, g, c, 9)
	rr140WantPicks(t, g, c, "package 9", map[uint32]uint32{9: 1})
	if _, ok := rr140State(t, g, c, 1000150); ok {
		t.Fatal("1000150 started")
	}
	if _, ok := rr140State(t, g, c, 1000141); !ok {
		t.Fatal("1000141 not started")
	}
}
