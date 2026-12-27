package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 89 (2026-12-11): ACTIVITY_TYPE_TURNTABLE (61), activity 5096
// (activity_event_turning 2: 7 draws, task_table[i] = 19450+2(i-1), 19451+2(i-1)).

const turntableActivity89 = uint32(5096)

func TestTurntableIsServed(t *testing.T) {
	fullManualFixture(t)
	tc, ok := turningOf(activityConfigs[turntableActivity89])
	if !ok || tc.TotalNum != 7 || !slices.Equal(tc.TaskTable[0], []uint32{19450, 19451}) || !slices.Equal(tc.TaskTable[6], []uint32{19462, 19463}) {
		t.Fatalf("config %+v %v", tc, ok)
	}
	if _, ok := turningOf(activityConfigs[airFightActivity86]); ok {
		t.Fatal("another type read as a turntable")
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	if got := newActivityStateAt(activityConfigs[turntableActivity89], start).Data1; got != uint32(start.Unix()) {
		t.Fatalf("data1 %d", got)
	}
	d1 := uint32(start.Unix())
	for _, c := range []struct {
		data1 uint32
		now   time.Time
		want  uint32
	}{
		{0, start, 7},                      // no start: every draw open
		{d1, start.Add(8 * time.Hour), 1},  // day 1
		{d1, start.Add(48 * time.Hour), 3}, // day 3
	} {
		if got := turntableDays(tc, c.data1, c.now); got != c.want {
			t.Fatalf("days(%d, %v) = %d, want %d", c.data1, c.now, got, c.want)
		}
	}
}

func TestTurntableDrawsSubmitsAndFinishes(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	pick := turntablePick
	t.Cleanup(func() { turntablePick = pick })
	turntablePick = func(int) int { return 0 } // the lowest index left

	open := openForTest(t, turntableActivity89)
	start := time.Now()
	open.Time.Start = start
	activityConfigs[turntableActivity89] = open
	if info := activityPTInfo(t, game, player, turntableActivity89); len(info.GetData1List()) != 7 || slices.ContainsFunc(info.GetData1List(), func(v uint32) bool { return v != 0 }) {
		t.Fatalf("at the start data1_list %v", info.GetData1List())
	}
	day := func(n int) time.Time { return start.Add(time.Duration(n-1) * 24 * time.Hour) }
	apply := func(cmd, arg1 uint32, now time.Time) (uint32, error) {
		t.Helper()
		index, err := game.turntableApply(client, open, ops(turntableActivity89, cmd, arg1, 0), now)
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return index, err
	}
	mustRefuse := func(cmd, arg1 uint32, now time.Time, why string) {
		t.Helper()
		if _, err := apply(cmd, arg1, now); !refused(err) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	submit := func(index uint32) {
		t.Helper()
		for _, id := range []uint32{19450 + 2*(index-1), 19451 + 2*(index-1)} {
			if fixtureTask(t, game, player.ID, id).SubmitTime != 0 {
				t.Fatalf("task %d submitted already", id)
			}
			if err := game.DB.AdminTaskSet(ctx, db.AdminTaskSetParams{Progress: 1, SubmitTime: uint32(time.Now().Unix()), CommanderID: player.ID, TaskID: id}); err != nil {
				t.Fatal(err)
			}
		}
	}

	mustRefuse(3, 1, day(1), "cmd 3")
	mustRefuse(2, 0, day(1), "cmd 2 with no list on")
	mustRefuse(1, 0, day(1), "final award before 7 draws")
	mustRefuse(1, 8, day(1), "position 8")
	// through the dispatch (now = day 1): position 3 draws index 1
	if err := game.handleActivityOperation(client, ops(turntableActivity89, 1, 3, 0)); err != nil {
		t.Fatal(err)
	}
	if s := state(t, game, player.ID, turntableActivity89); s.Data3 != 1 || s.Data4 != 1 || len(s.Data1List) != 7 || s.Data1List[2] != 1 || s.Data1 != uint32(start.Unix()) {
		t.Fatalf("after the first draw %+v", s)
	}
	mustRefuse(1, 4, day(2), "draw while a list is on")
	mustRefuse(2, 0, day(1), "cmd 2 before the tasks are submitted")
	submit(1)
	if _, err := apply(2, 0, day(1)); err != nil {
		t.Fatalf("cmd 2: %v", err)
	}
	mustRefuse(1, 4, day(1), "a second draw on day 1")
	mustRefuse(1, 3, day(2), "a position drawn already")
	turntablePick = func(n int) int { return n - 1 } // the highest index left
	if index, err := apply(1, 4, day(2)); err != nil || index != 7 {
		t.Fatalf("day 2: %d %v", index, err)
	}
	submit(7)
	if _, err := apply(2, 0, day(2)); err != nil {
		t.Fatalf("cmd 2 day 2: %v", err)
	}
	turntablePick = func(int) int { return 0 }
	for i, pos := range []uint32{1, 2, 5, 6, 7} { // days 3 to 7: indexes 2 to 6
		if index, err := apply(1, pos, day(3+i)); err != nil || index != uint32(2+i) {
			t.Fatalf("day %d position %d: %d %v", 3+i, pos, index, err)
		}
		mustRefuse(1, 0, day(3+i), "final award while a list is on")
		submit(uint32(2 + i))
		if _, err := apply(2, 0, day(3+i)); err != nil {
			t.Fatalf("cmd 2 day %d: %v", 3+i, err)
		}
	}
	s := state(t, game, player.ID, turntableActivity89)
	if s.Data3 != 7 || s.Data4 != 0 || s.Data2 != 0 || !slices.Equal(s.Data1List, []uint32{2, 3, 1, 7, 4, 5, 6}) {
		t.Fatalf("after 7 draws %+v", s)
	}
	if _, err := apply(1, 0, day(8)); err != nil {
		t.Fatalf("final award: %v", err)
	}
	if s := state(t, game, player.ID, turntableActivity89); s.Data2 != 1 || s.Data3 != 8 {
		t.Fatalf("after the final award %+v", s)
	}
	mustRefuse(1, 0, day(8), "final award twice")
	mustRefuse(2, 0, day(8), "cmd 2 after the end")
}
