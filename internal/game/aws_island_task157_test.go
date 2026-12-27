package game

import (
	"maps"
	"math"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

type target157 struct{ task, key, goal uint32 }

func pick157(t *testing.T, client bool) target157 {
	t.Helper()
	for _, id := range slices.Sorted(maps.Keys(islandTasks)) {
		for _, key := range islandTasks[id].Targets {
			cfg := islandTaskTargets[key]
			if cfg.Num < 2 {
				continue
			}
			if client && slices.Contains(islandClientTargets, cfg.Type) || !client && cfg.Type == islandTargetOrder && len(cfg.params) == 0 {
				t.Logf("task=%d target=%d kind=%d goal=%d", id, key, cfg.Type, cfg.Num)
				return target157{id, key, cfg.Num}
			}
		}
	}
	t.Fatalf("no multi-step target, client=%t", client)
	return target157{}
}

func seed157(t *testing.T, g *Game, c *connection.Client, ids ...uint32) {
	t.Helper()
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		for _, id := range ids {
			task := &protobuf.PB_TASK{Id: proto.Uint32(id), Timestamp: proto.Uint32(uint32(serverNow().Unix()))}
			for _, key := range islandTasks[id].Targets {
				islandTaskProgress(task, key)
			}
			info := s.public().TaskInfo
			info.TaskList = append(info.TaskList, task)
		}
		return nil
	})
}

func (x target157) check(t *testing.T, g *Game, c *connection.Client, want uint32) {
	t.Helper()
	task := islandTask(is146Island(t, g, c), x.task)
	if task != nil {
		for _, entry := range task.ProcessList {
			if entry.GetTargetId() == x.key {
				if got := entry.GetTargetCount(); got != want {
					t.Fatalf("task %d progress %d, want %d", x.task, got, want)
				}
				return
			}
		}
	}
	t.Fatalf("task %d missing target %d", x.task, x.key)
}

func TestIslandTask157Client(t *testing.T) {
	g, c := il150Fixture(t)
	photo, order := pick157(t, true), pick157(t, false)
	seed157(t, g, c, photo.task, order.task)
	update := func(id, key, n uint32) {
		t.Helper()
		must(t, g.handleIslandTaskUpdate(c, &protobuf.CS_21036{TaskId: proto.Uint32(id), TargetId: proto.Uint32(key), TargetCount: proto.Uint32(n)}))
	}
	update(order.task, photo.key, 1)
	photo.check(t, g, c, 0)
	update(0, order.key, 1)
	order.check(t, g, c, 0)
	update(0, photo.key, 1)
	photo.check(t, g, c, 1)
	update(photo.task, photo.key, math.MaxUint32)
	photo.check(t, g, c, photo.goal)
	update(0, photo.key, math.MaxUint32)
	photo.check(t, g, c, photo.goal)
	order.check(t, g, c, 0)
}

func TestIslandTask157Server(t *testing.T) {
	g, c := il150Fixture(t)
	order := pick157(t, false)
	seed157(t, g, c, order.task)
	event := func(n uint32) {
		t.Helper()
		is146Edit(t, g, c, func(tx *Tx, _ *islandState) error { return tx.islandTaskEvent(islandTargetOrder, n) })
	}
	event(1)
	order.check(t, g, c, 1)
	event(math.MaxUint32)
	order.check(t, g, c, order.goal)
	event(1)
	order.check(t, g, c, order.goal)
}

func TestIslandTask157Trace(t *testing.T) {
	g, c := il150Fixture(t)
	active, other := pick157(t, true), pick157(t, false)
	seed157(t, g, c, active.task)
	trace := func(id, want uint32) {
		t.Helper()
		must(t, g.handleIslandTaskTrace(c, &protobuf.CS_21034{TaskId: proto.Uint32(id)}))
		info := is146Island(t, g, c).public().TaskInfo
		if info.GetFocusId() != want || len(info.TaskList) != 1 || info.TaskList[0].GetId() != active.task {
			t.Fatalf("trace %d want %d: %v", id, want, info)
		}
	}
	trace(active.task, active.task)
	trace(other.task, active.task)
	trace(0, 0)
}

func TestIslandTask157Refresh(t *testing.T) {
	g, c := il150Fixture(t)
	var daily, weekly, normal []uint32
	for _, id := range slices.Sorted(maps.Keys(islandTasks)) {
		switch islandTasks[id].Type {
		case islandTaskDaily:
			daily = append(daily, id)
		case islandTaskWeekly:
			weekly = append(weekly, id)
		case islandTaskMain:
			normal = append(normal, id)
		}
	}
	if len(daily) < 2 || len(weekly) < 2 || len(normal) < 2 {
		t.Fatalf("task pools %d %d %d", len(daily), len(weekly), len(normal))
	}
	now := serverNow()
	day, weekStart := startOfDay(now).Unix(), periodStart(now, week).Unix()
	seed157(t, g, c, daily[0], weekly[0], normal[0])
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		info := s.public().TaskInfo
		info.TaskIdListFinish = []uint32{daily[1], weekly[1], normal[1]}
		info.WeekDailyTaskNum = proto.Uint32(2)
		return s.setExtra("tasks", islandTaskExtra{DailyRefresh: day - 1, WeeklyRefresh: weekStart})
	})
	refresh := func() *protobuf.PB_ISLAND_TASK {
		t.Helper()
		must(t, g.handleIslandTaskRefresh(c, &protobuf.CS_21030{Type: proto.Uint32(0)}))
		s := is146Island(t, g, c)
		var extra islandTaskExtra
		ok, err := s.getExtra("tasks", &extra)
		must(t, err)
		if !ok || extra.DailyRefresh != day || extra.WeeklyRefresh != weekStart {
			t.Fatalf("refresh dates %+v", extra)
		}
		return s.public().TaskInfo
	}
	info := refresh()
	if len(info.TaskList) != 2 || info.TaskList[0].GetId() != weekly[0] || info.TaskList[1].GetId() != normal[0] || !slices.Equal(info.TaskIdListFinish, []uint32{weekly[1], normal[1]}) || info.GetWeekDailyTaskNum() != 2 {
		t.Fatalf("daily reset: %v", info)
	}
	// Seed another daily task after the daily refresh. A weekly-only reset
	// must not drop it, and another refresh in the same period is a no-op.
	seed157(t, g, c, daily[0])
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		return s.setExtra("tasks", islandTaskExtra{DailyRefresh: day, WeeklyRefresh: weekStart - 1})
	})
	info = refresh()
	if len(info.TaskList) != 2 || info.TaskList[0].GetId() != normal[0] || info.TaskList[1].GetId() != daily[0] || !slices.Equal(info.TaskIdListFinish, []uint32{normal[1]}) || info.GetWeekDailyTaskNum() != 0 {
		t.Fatalf("weekly reset: %v", info)
	}
	if !proto.Equal(info, refresh()) {
		t.Fatal("same-period refresh changed tasks")
	}
}

func TestIslandTask157Achievement(t *testing.T) {
	g, c := il150Fixture(t)
	var ids []uint32
	for _, id := range slices.Sorted(maps.Keys(islandAchievements)) {
		a := islandAchievements[id]
		if a.TargetType == islandAchievementFinishTypeTask && a.TargetArg == islandTaskDaily && a.TargetNum > 1 && len(a.Award) == 1 && len(a.Award[0]) == 3 && a.Award[0][0] == dropTypeIslandItem && a.Award[0][2] > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		t.Fatal("need two daily task milestones with item rewards")
	}
	a, b := ids[0], ids[1]
	low, high := islandAchievements[a], islandAchievements[b]
	if low.TargetNum >= high.TargetNum {
		t.Fatal("expected ascending milestones")
	}
	t.Logf("milestones %d/%d goals %d/%d", a, b, low.TargetNum, high.TargetNum)
	before := il151Read(t, g, c)
	var finished []uint32
	check := func(value uint32) {
		t.Helper()
		sys := is146Island(t, g, c).private().AchievementSys
		if !slices.Equal(sys.FinishList, finished) || len(sys.AchieveList) != 1 || sys.AchieveList[0].GetValue() != value || sys.AchieveList[0].GetEventType() != low.TargetType || sys.AchieveList[0].GetEventArg() != low.TargetArg {
			t.Fatalf("achievement state %v want %v at %d", sys, finished, value)
		}
		il151Same(t, "achievement", g, c, before)
	}
	add := func(n uint32) {
		t.Helper()
		is146Edit(t, g, c, func(tx *Tx, _ *islandState) error { return tx.islandAchievementEvent(low.TargetType, low.TargetArg, n) })
	}
	claim := func(list ...uint32) {
		t.Helper()
		must(t, g.handleIslandAchievementAward(c, &protobuf.CS_21050{IdList: list}))
	}
	add(low.TargetNum - 1)
	check(low.TargetNum - 1)
	// Type 37 has no configured argument in this dataset. Neither an
	// unconfigured report nor a server-counted target may advance it.
	if len(islandAchievementRecords[37]) != 0 {
		t.Fatal("review new photo achievement records")
	}
	must(t, g.handleIslandAchievementRecords(c, &protobuf.CS_21052{EventList: []*protobuf.PB_ISLAND_ACHIEVENT{
		{EventType: proto.Uint32(37), EventArg: proto.Uint32(low.TargetArg), Value: proto.Uint32(1)},
		{EventType: proto.Uint32(low.TargetType), EventArg: proto.Uint32(low.TargetArg), Value: proto.Uint32(1)},
	}}))
	check(low.TargetNum - 1)
	claim(a)
	check(low.TargetNum - 1)
	add(1)
	claim(a, b)
	check(low.TargetNum)
	claim(a, a)
	check(low.TargetNum)
	claim(a)
	finished = append(finished, a)
	before.items[low.Award[0][1]] += low.Award[0][2]
	check(low.TargetNum)
	add(high.TargetNum - low.TargetNum)
	claim(b, a)
	check(high.TargetNum)
	claim(b)
	finished = append(finished, b)
	before.items[high.Award[0][1]] += high.Award[0][2]
	check(high.TargetNum)
}
