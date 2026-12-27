package game

import (
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

type fish156 struct {
	g                            *Game
	c                            *connection.Client
	id, point, other, bait, fish uint32
}

func fish156Fixture(t *testing.T) *fish156 {
	t.Helper()
	g, c := il150Fixture(t)
	points := slices.Sorted(maps.Keys(islandFishPoints))
	if len(points) < 2 || points[0] == 0 {
		t.Fatalf("need two known points and unknown 0: %v", points)
	}
	f := &fish156{g: g, c: c, id: c.CommanderID, point: points[0], other: points[1]}
	for _, id := range slices.Sorted(maps.Keys(islandItems)) {
		if id != islandDefaultBait && islandItems[id].Usage == islandUsageFishing {
			f.bait = id
			break
		}
	}
	rod := is146Island(t, g, c).private().GetFishSys().GetFishRod()
	for _, id := range slices.Sorted(maps.Keys(islandFishes)) {
		cfg := islandFishes[id]
		if cfg.Hard > 0 && cfg.Hard <= islandFishRods[rod].Hard && islandItems[cfg.ItemID].Type == islandItemMaterial {
			f.fish = id
			break
		}
	}
	if f.fish == 0 || f.bait == 0 || islandItems[islandFishes[f.fish].ItemID].Usage == islandUsageFishing {
		t.Fatal("need bait and a catchable non-bait material")
	}
	t.Logf("points=%d,%d bait=%d fish=%d rod=%d", f.point, f.other, f.bait, f.fish, rod)
	return f
}

func (f *fish156) join(t *testing.T) {
	t.Helper()
	_, err := f.g.joinIsland(t.Context(), f.c, f.id)
	must(t, err)
}

func (f *fish156) cast(t *testing.T, island, point uint32) {
	t.Helper()
	must(t, f.g.handleIslandFishingCast(f.c, &protobuf.CS_21060{IslandId: proto.Uint32(island), PointId: proto.Uint32(point)}))
}

func (f *fish156) end(t *testing.T, island, point, result uint32) {
	t.Helper()
	must(t, f.g.handleIslandFishingEnd(f.c, &protobuf.CS_21062{IslandId: proto.Uint32(island), PointId: proto.Uint32(point), EndResult: proto.Uint32(result)}))
}

func (f *fish156) pending(t *testing.T) islandCast {
	t.Helper()
	var cast islandCast
	_, err := is146Island(t, f.g, f.c).getExtra(islandFishingKey, &cast)
	must(t, err)
	return cast
}

func (f *fish156) check(t *testing.T, cast islandCast, inventory il151State, records ...*protobuf.PB_FISH_WEIGHT) {
	t.Helper()
	if got := f.pending(t); got != cast {
		t.Fatalf("pending %+v, want %+v", got, cast)
	}
	il151Same(t, "fishing", f.g, f.c, inventory)
	got := is146Island(t, f.g, f.c).private().GetFishSys().GetFishWeight()
	if !slices.EqualFunc(got, records, func(a, b *protobuf.PB_FISH_WEIGHT) bool { return proto.Equal(a, b) }) {
		t.Fatalf("records %v want %v", got, records)
	}
}

func fish156Record(fish, low, high, cup uint32) *protobuf.PB_FISH_WEIGHT {
	return &protobuf.PB_FISH_WEIGHT{FishId: proto.Uint32(fish), MinWeight: proto.Uint32(low), MaxWeight: proto.Uint32(high), GoldState: proto.Uint32(cup)}
}

func TestIslandFish156Bait(t *testing.T) {
	f := fish156Fixture(t)
	s := is146Island(t, f.g, f.c)
	if s.islandBait() != islandDefaultBait || s.private().FishSys.GetOldBait() != 0 {
		t.Fatal("expected default bait")
	}
	il151Store(t, f.g, f.c, map[uint32]uint32{f.bait: 2})
	before := il151Read(t, f.g, f.c)
	for _, id := range []uint32{f.bait, islandFishes[f.fish].ItemID, 0} {
		must(t, f.g.handleIslandFishingBait(f.c, &protobuf.CS_21064{BaitId: proto.Uint32(id)}))
		got := is146Island(t, f.g, f.c)
		if got.islandBait() != f.bait || got.private().FishSys.GetOldBait() != f.bait {
			t.Fatalf("after %d: bait %d", id, got.islandBait())
		}
		f.check(t, islandCast{}, before)
	}
}

func TestIslandFish156Cast(t *testing.T) {
	f := fish156Fixture(t)
	before := il151Read(t, f.g, f.c)
	f.cast(t, f.id, f.point)
	f.check(t, islandCast{}, before)
	f.join(t)
	f.cast(t, f.id+1, f.point)
	f.check(t, islandCast{}, before)
	f.cast(t, f.id, 0)
	f.check(t, islandCast{}, before)
	f.end(t, f.id, f.point, 3)
	f.check(t, islandCast{}, before)
	for _, result := range []uint32{1, 2} {
		f.cast(t, f.id, f.point)
		pending := f.pending(t)
		if pending.Island != f.id || pending.Point != f.point || pending.Fish == 0 || pending.Weight == 0 {
			t.Fatalf("cast %+v", pending)
		}
		f.end(t, f.id+1, f.point, 3)
		f.check(t, pending, before)
		f.end(t, f.id, f.other, 3)
		f.check(t, pending, before)
		f.end(t, f.id, f.point, result)
		f.check(t, islandCast{}, before)
		f.end(t, f.id, f.point, 3)
		f.check(t, islandCast{}, before)
	}
}

func TestIslandFish156Catch(t *testing.T) {
	f := fish156Fixture(t)
	f.join(t)
	var taskID, target uint32
	for _, id := range slices.Sorted(maps.Keys(islandTasks)) {
		for _, key := range islandTasks[id].Targets {
			cfg := islandTaskTargets[key]
			if cfg.Type == islandTaskFishing && cfg.Num > 0 && len(cfg.params) == 0 {
				taskID, target = id, key
				break
			}
		}
		if taskID != 0 {
			break
		}
	}
	if taskID == 0 {
		t.Fatal("need an unrestricted catch task")
	}
	is146Edit(t, f.g, f.c, func(_ *Tx, s *islandState) error {
		running := &protobuf.PB_TASK{Id: proto.Uint32(taskID), Timestamp: proto.Uint32(uint32(serverNow().Unix()))}
		for _, key := range islandTasks[taskID].Targets {
			islandTaskProgress(running, key)
		}
		s.public().TaskInfo.TaskList = append(s.public().TaskInfo.TaskList, running)
		return nil
	})
	progress := func(want uint32) {
		t.Helper()
		running := islandTask(is146Island(t, f.g, f.c), taskID)
		if running == nil || islandTaskProgress(running, target).GetTargetCount() != want {
			t.Fatalf("task %d want %d: %v", taskID, want, running)
		}
	}
	before := il151Read(t, f.g, f.c)
	f.cast(t, f.id, f.point)
	f.end(t, f.id, f.point, 2)
	progress(0)
	f.cast(t, f.id, f.point)
	cast := f.pending(t)
	cfg, known := islandFishes[cast.Fish]
	rod := is146Island(t, f.g, f.c).private().FishSys.GetFishRod()
	if !known || cfg.ItemID == 0 || cfg.Hard > islandFishRods[rod].Hard || cast.Weight == 0 || cast.Cup > 2 {
		t.Fatalf("rod=%d cast=%+v", rod, cast)
	}
	f.check(t, cast, before)
	progress(0)
	f.end(t, f.id, f.point, 3)
	before.items[cfg.ItemID]++
	record := fish156Record(cast.Fish, cast.Weight, cast.Weight, cast.Cup)
	f.check(t, islandCast{}, before, record)
	progress(1)
	f.end(t, f.id, f.point, 3)
	f.check(t, islandCast{}, before, record)
	progress(1)
}

// Seed deterministic catches to test both cup orders without relying on RNG.
func TestIslandFish156Records(t *testing.T) {
	f := fish156Fixture(t)
	f.join(t)
	item := islandFishes[f.fish].ItemID
	il151Store(t, f.g, f.c, nil, [2]uint32{item, 1})
	want := il151Read(t, f.g, f.c)
	for _, first := range []uint32{1, 2} {
		is146Edit(t, f.g, f.c, func(_ *Tx, s *islandState) error { s.private().FishSys.FishWeight = nil; return nil })
		steps := [][2]uint32{{800, 0}, {310, 1}, {1490, 2}, {900, 0}}
		if first == 2 {
			steps[1], steps[2] = steps[2], steps[1]
		}
		low, high, cups := uint32(800), uint32(800), uint32(0)
		for _, step := range steps {
			cast := islandCast{Island: f.id, Point: f.point, Fish: f.fish, Weight: step[0], Cup: step[1]}
			is146Edit(t, f.g, f.c, func(_ *Tx, s *islandState) error { return s.setExtra(islandFishingKey, cast) })
			f.end(t, f.id, f.point, 3)
			low, high, cups = min(low, cast.Weight), max(high, cast.Weight), cups|cast.Cup
			want.overflow[item]++
			f.check(t, islandCast{}, want, fish156Record(f.fish, low, high, cups))
		}
	}
}
