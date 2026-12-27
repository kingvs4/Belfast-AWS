package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 146: the island's development season. A season task sent through
// CS_20205 (SubmitActiveTaskCommand, which knows no such activity) reached
// claimIslandSeasonTasks, which granted its rewards as is: not taken, not
// done, the items to hand over kept. The season page submits them as island
// tasks (CS_21038 / CS_21041, submitIslandTask, once IsFinish); patch 146
// makes CS_20205 take them on the same terms. Also the season's other two
// requests, never called by a test so far: CS_21022 (point thresholds) and
// CS_21024 (season reset). The season's window is set by the test, not
// today's date; replies can't be read: the island is read back.

const (
	is146Tea      = 80001501 // 提交茶叶*500: item 2014
	is146Orange   = 80001502 // 提交柑橘*500: item 2017
	is146Mango    = 80001503 // 提交芒果*250: item 2019
	is146Fish     = 80001505 // 提交淡水鱼肉*100: item 2521
	is146Orders   = 80001524 // 交付10次岛屿订单: target type 3, counted
	is146ItemDrop = 41       // island item
	is146Season   = 5        // island_set season_now
)

func is146Fixture(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	if got := islandSetInt("season_now"); got != is146Season {
		t.Fatalf("season_now %d", got)
	}
	for id, item := range map[uint32][2]uint32{is146Tea: {2014, 500}, is146Orange: {2017, 500}, is146Mango: {2019, 250}, is146Fish: {2521, 100}, is146Orders: {0, 10}} {
		task, ok := islandTasks[id]
		if !ok || task.Type != islandSeasonTaskType || !slices.Contains(islandSeasons[is146Season].TaskList, id) || len(task.Targets) != 1 {
			t.Fatalf("task %d: %+v", id, task)
		}
		target := islandTaskTargets[task.Targets[0]]
		kind, param := uint32(IslandTargetRecycle), item[0]
		if item[0] == 0 {
			kind = 3
		}
		if target.Type != kind || target.Num != item[1] || item[0] != 0 && !slices.Equal(target.params, []uint32{param}) {
			t.Fatalf("task %d target %+v", id, target)
		}
		if len(is146Rewards(t, id)) == 0 {
			t.Fatalf("task %d gives no island item", id)
		}
	}
	is146Window(t, is146Season, true)
	return g, &connection.Client{CommanderID: player.ID}
}

// is146Window opens (now within) or closes (ended an hour ago) a season
// until the test ends.
func is146Window(t *testing.T, id uint32, open bool) {
	t.Helper()
	original := islandSeasons[id]
	t.Cleanup(func() { islandSeasons[id] = original })
	now := time.Now().In(gamedata.Zone())
	begin, end := now.Add(-time.Hour), now.Add(time.Hour)
	if !open {
		begin, end = now.Add(-2*time.Hour), now.Add(-time.Hour)
	}
	at := func(t time.Time) [2][3]int {
		return [2][3]int{{t.Year(), int(t.Month()), t.Day()}, {t.Hour(), t.Minute(), t.Second()}}
	}
	config := original
	config.Time = [2][2][3]int{at(begin), at(end)}
	islandSeasons[id] = config
	if islandSeasonOpen(config, time.Now()) != open {
		t.Fatalf("season %d open %v", id, !open)
	}
}

// is146Rewards are the island items a task gives.
func is146Rewards(t *testing.T, ids ...uint32) map[uint32]uint32 {
	t.Helper()
	got := map[uint32]uint32{}
	for _, id := range ids {
		for _, drop := range islandTaskDrops(islandTasks[id]) {
			if drop.GetType() == is146ItemDrop {
				got[drop.GetId()] += drop.GetNumber()
			}
		}
	}
	return got
}

func is146Island(t *testing.T, g *Game, c *connection.Client) *islandState {
	t.Helper()
	state, err := readIsland(context.Background(), g.DB.Queries, c.CommanderID)
	must(t, err)
	if state == nil {
		t.Fatal("no island")
	}
	return state
}

func is146Edit(t *testing.T, g *Game, c *connection.Client, fn func(tx *Tx, state *islandState) error) {
	t.Helper()
	must(t, g.tx(context.Background(), c, func(tx *Tx) error {
		state, err := tx.island()
		if err != nil {
			return err
		}
		return fn(tx, state)
	}))
}

// is146Items is the warehouse, by item.
func is146Items(state *islandState) map[uint32]uint32 {
	got := map[uint32]uint32{}
	for _, item := range state.private().GetItemList() {
		if item.GetNum() > 0 {
			got[item.GetId()] = item.GetNum()
		}
	}
	return got
}

// is146Plus is items with change added (negative to take), zeros dropped.
func is146Plus(items map[uint32]uint32, change map[uint32]int) map[uint32]uint32 {
	got := maps.Clone(items)
	for id, n := range change {
		got[id] = uint32(int(got[id]) + n)
		if got[id] == 0 {
			delete(got, id)
		}
	}
	return got
}

func is146Gain(rewards map[uint32]uint32) map[uint32]int {
	got := map[uint32]int{}
	for id, n := range rewards {
		got[id] += int(n)
	}
	return got
}

// is146State checks the warehouse and which tasks are running / finished.
func is146State(t *testing.T, g *Game, c *connection.Client, step string, items map[uint32]uint32, running, finished []uint32) {
	t.Helper()
	state := is146Island(t, g, c)
	if got := is146Items(state); !maps.Equal(got, items) {
		t.Fatalf("%s: items %v, want %v", step, got, items)
	}
	info := state.public().GetTaskInfo()
	for _, id := range []uint32{is146Tea, is146Orange, is146Mango, is146Fish, is146Orders} {
		if got := islandTask(state, id) != nil; got != slices.Contains(running, id) {
			t.Fatalf("%s: task %d running %v", step, id, got)
		}
		if got := slices.Contains(info.GetTaskIdListFinish(), id); got != slices.Contains(finished, id) {
			t.Fatalf("%s: task %d finished %v", step, id, got)
		}
	}
}

func is146Submit20205(t *testing.T, g *Game, c *connection.Client, ids ...uint32) {
	t.Helper()
	must(t, g.handleSubmitActivityTasks(c, &protobuf.CS_20205{ActId: proto.Uint32(0), TaskIds: ids}))
}

func is146Accept(t *testing.T, g *Game, c *connection.Client, ids ...uint32) {
	t.Helper()
	must(t, g.handleIslandTaskAccept(c, &protobuf.CS_21032{TaskIdList: ids}))
}

func TestIS146Claim20205(t *testing.T) {
	g, c := is146Fixture(t)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return nil })
	items := is146Items(is146Island(t, g, c))

	// not taken, the 500 tea there: nothing granted, the tea kept (was:
	// granted); CS_21038 the same. Without the tea the take alone refuses, so
	// the tea is what makes this the not-taken check.
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2014, 500); return nil })
	items = is146Plus(items, map[uint32]int{2014: 500})
	is146Submit20205(t, g, c, is146Tea)
	is146State(t, g, c, "not taken", items, nil, nil)
	must(t, g.handleIslandTaskSubmit(c, &protobuf.CS_21038{TaskId: proto.Uint32(is146Tea)}))
	is146State(t, g, c, "not taken, CS_21038", items, nil, nil)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return state.takeIslandItem(2014, 500) })
	items = is146Plus(items, map[uint32]int{2014: -500})

	all := []uint32{is146Tea, is146Orange, is146Mango, is146Fish, is146Orders}
	is146Accept(t, g, c, all...)
	is146State(t, g, c, "taken", items, all, nil)

	// 499 tea of 500: refused, the tea kept
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2014, 499); return nil })
	items = is146Plus(items, map[uint32]int{2014: 499})
	is146Submit20205(t, g, c, is146Tea)
	is146State(t, g, c, "499 tea", items, all, nil)

	// 500: the tea taken, the rewards given, the task finished
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2014, 1); return nil })
	items = is146Plus(is146Plus(items, map[uint32]int{2014: -499}), is146Gain(is146Rewards(t, is146Tea)))
	is146Submit20205(t, g, c, is146Tea)
	running := []uint32{is146Orange, is146Mango, is146Fish, is146Orders}
	is146State(t, g, c, "500 tea", items, running, []uint32{is146Tea})

	// again: a success that gives nothing more
	is146Submit20205(t, g, c, is146Tea)
	is146State(t, g, c, "tea again", items, running, []uint32{is146Tea})

	// two at once, the mango missing: none of them (the orange kept)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2017, 500); return nil })
	items = is146Plus(items, map[uint32]int{2017: 500})
	is146Submit20205(t, g, c, is146Orange, is146Mango)
	is146State(t, g, c, "no mango", items, running, []uint32{is146Tea})

	// with the mango: both
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2019, 250); return nil })
	items = is146Plus(is146Plus(items, map[uint32]int{2017: -500}), is146Gain(is146Rewards(t, is146Orange, is146Mango)))
	is146Submit20205(t, g, c, is146Orange, is146Mango)
	running = []uint32{is146Fish, is146Orders}
	finished := []uint32{is146Tea, is146Orange, is146Mango}
	is146State(t, g, c, "orange and mango", items, running, finished)

	// 9 orders of 10: refused; the 10th: granted
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return tx.islandTaskEvent(3, 9) })
	is146Submit20205(t, g, c, is146Orders)
	is146State(t, g, c, "9 orders", items, running, finished)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return tx.islandTaskEvent(3, 1) })
	items = is146Plus(items, is146Gain(is146Rewards(t, is146Orders)))
	is146Submit20205(t, g, c, is146Orders)
	running = []uint32{is146Fish}
	finished = append(finished, is146Orders)
	is146State(t, g, c, "10 orders", items, running, finished)

	// the fish there: with a task of no season, then the season closed,
	// refused; once open again, granted
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2521, 100); return nil })
	items = is146Plus(items, map[uint32]int{2521: 100})
	var other uint32
	for id, task := range islandTasks {
		if task.Type != islandSeasonTaskType && (other == 0 || id < other) {
			other = id
		}
	}
	is146Submit20205(t, g, c, is146Fish, other)
	is146State(t, g, c, "with another task", items, running, finished)
	is146Window(t, is146Season, false)
	is146Submit20205(t, g, c, is146Fish)
	is146State(t, g, c, "season closed", items, running, finished)
	is146Window(t, is146Season, true)
	items = is146Plus(is146Plus(items, map[uint32]int{2521: -100}), is146Gain(is146Rewards(t, is146Fish)))
	is146Submit20205(t, g, c, is146Fish)
	is146State(t, g, c, "fish", items, nil, append(finished, is146Fish))
}

// The season page's own way, unchanged: CS_21041 all or none, CS_21038; the
// finished tasks are the same ones CS_20205 sees.
func TestIS146IslandSubmit(t *testing.T) {
	g, c := is146Fixture(t)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return nil })
	items := is146Items(is146Island(t, g, c))
	is146Accept(t, g, c, is146Tea, is146Orange)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2014, 500); return nil })
	items = is146Plus(items, map[uint32]int{2014: 500})

	must(t, g.handleIslandTaskSubmitAll(c, &protobuf.CS_21041{TaskIds: []uint32{is146Tea, is146Orange}}))
	is146State(t, g, c, "no orange", items, []uint32{is146Tea, is146Orange}, nil)

	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { state.addIslandItem(2017, 500); return nil })
	items = is146Plus(is146Plus(items, map[uint32]int{2014: -500}), is146Gain(is146Rewards(t, is146Tea, is146Orange)))
	must(t, g.handleIslandTaskSubmitAll(c, &protobuf.CS_21041{TaskIds: []uint32{is146Tea, is146Orange}}))
	is146State(t, g, c, "both", items, nil, []uint32{is146Tea, is146Orange})

	must(t, g.handleIslandTaskSubmit(c, &protobuf.CS_21038{TaskId: proto.Uint32(is146Tea)}))
	is146Submit20205(t, g, c, is146Tea, is146Orange)
	is146State(t, g, c, "again", items, nil, []uint32{is146Tea, is146Orange})
}

// CS_21022: the point thresholds reached, one (target_pt) or all (0), once.
func TestIS146SeasonPt(t *testing.T) {
	g, c := is146Fixture(t)
	config := islandSeasons[is146Season]
	if len(config.Target) < 3 || config.Target[0] != 200 || config.Target[1] != 400 || config.Target[2] != 600 || len(config.Rewards) < 3 {
		t.Fatalf("season %d: %v", is146Season, config.Target)
	}
	reward := func(i int) map[uint32]int {
		got := map[uint32]int{}
		for _, drop := range configDrops([][]uint32{config.Rewards[i]}) {
			if drop.GetType() != is146ItemDrop {
				t.Fatalf("threshold %d gives %v", i, drop)
			}
			got[drop.GetId()] += int(drop.GetNumber())
		}
		return got
	}
	claim := func(target uint32) {
		t.Helper()
		must(t, g.handleIslandSeasonPtAward(c, &protobuf.CS_21022{TargetPt: proto.Uint32(target)}))
	}
	check := func(step string, items map[uint32]uint32, fetched []uint32) {
		t.Helper()
		state := is146Island(t, g, c)
		season := state.private().GetSeason()
		if season.GetId() != is146Season || !slices.Equal(season.GetFetchList(), fetched) {
			t.Fatalf("%s: season %d fetched %v, want %v", step, season.GetId(), season.GetFetchList(), fetched)
		}
		if got := is146Items(state); !maps.Equal(got, items) {
			t.Fatalf("%s: items %v, want %v", step, got, items)
		}
	}
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return nil })
	items := is146Items(is146Island(t, g, c))

	claim(0)
	check("no points", items, nil)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error {
		state.private().Season.Pt = proto.Uint32(450)
		return nil
	})
	claim(600)
	check("600 at 450", items, nil)
	claim(0)
	items = is146Plus(is146Plus(items, reward(0)), reward(1))
	check("all at 450", items, []uint32{200, 400})
	claim(0)
	claim(200)
	check("again", items, []uint32{200, 400})
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error {
		state.private().Season.Pt = proto.Uint32(1000)
		return nil
	})
	claim(600)
	items = is146Plus(items, reward(2))
	check("600 at 1000", items, []uint32{200, 400, 600})
}

// CS_21024: an ended season to the reviews, the current one started with
// no points; not while it runs, not to the same season.
func TestIS146SeasonReset(t *testing.T) {
	g, c := is146Fixture(t)
	reset := func() {
		t.Helper()
		must(t, g.handleIslandSeasonReset(c, &protobuf.CS_21024{}))
	}
	counts := []*protobuf.KVDATA{{Key: proto.Uint32(1), Value: proto.Uint32(7)}}
	check := func(step string, id, pt uint32, reviews []uint32) {
		t.Helper()
		private := is146Island(t, g, c).private()
		if private.GetSeason().GetId() != id || private.GetSeason().GetPt() != pt {
			t.Fatalf("%s: season %d pt %d, want %d %d", step, private.GetSeason().GetId(), private.GetSeason().GetPt(), id, pt)
		}
		var got []uint32
		for _, review := range private.GetSeasonReviewList() {
			got = append(got, review.GetId())
			if review.GetId() == is146Season-1 && (len(review.GetCountList()) != 1 || !proto.Equal(review.GetCountList()[0], counts[0])) {
				t.Fatalf("%s: review counts %v", step, review.GetCountList())
			}
		}
		if !slices.Equal(got, reviews) {
			t.Fatalf("%s: reviews %v, want %v", step, got, reviews)
		}
	}

	// the island stored first (a refused request saves nothing, not even
	// the island it made)
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return nil })
	// the current season: nothing to reset
	reset()
	check("current", is146Season, 0, nil)

	is146Edit(t, g, c, func(tx *Tx, state *islandState) error {
		state.private().Season = &protobuf.PB_ISLAND_SEASON{Id: proto.Uint32(is146Season - 1), Pt: proto.Uint32(1234), FetchList: []uint32{200}, CountList: counts}
		return nil
	})
	// the old season still running: refused
	is146Window(t, is146Season-1, true)
	reset()
	check("old running", is146Season-1, 1234, nil)

	// ended: to the reviews, the current one with no points
	is146Window(t, is146Season-1, false)
	reset()
	check("reset", is146Season, 0, []uint32{is146Season - 1})
	reset()
	check("again", is146Season, 0, []uint32{is146Season - 1})

	// the current season ended too, season_now not moved on yet: still not
	// to the same season (its points kept, no review). While it runs, the
	// running check alone refuses, so it is ended here.
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error {
		state.private().Season.Pt = proto.Uint32(55)
		return nil
	})
	is146Window(t, is146Season, false)
	reset()
	check("current ended", is146Season, 55, []uint32{is146Season - 1})
	is146Window(t, is146Season, true)
}
