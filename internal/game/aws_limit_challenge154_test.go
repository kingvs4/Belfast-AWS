package game

import (
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

type limit154 struct {
	g                  *Game
	c                  *connection.Client
	month, other, ship uint32
	levels             []uint32
}

func limit154Fixture(t *testing.T) *limit154 {
	t.Helper()
	g, p, _ := fullManualFixture(t)
	now := serverNow()
	m := uint32(now.Month())
	levels := limitChallengeMonths[m].Stage
	other := limitChallengeMonths[m%12+1].Stage
	if len(levels) < 3 || len(other) == 0 || slices.Contains(levels, other[0]) {
		t.Fatalf("need three levels and an off-month challenge: %v, %v", levels, other)
	}
	for _, id := range append(slices.Clone(levels), other[0]) {
		cfg := limitChallenges[id]
		if cfg.DungeonID == 0 || limitChallengeStages[cfg.DungeonID] != id || len(cfg.AwardDisplay) == 0 {
			t.Fatalf("missing dungeon or reward for %d", id)
		}
		for _, d := range cfg.AwardDisplay {
			if len(d) != 3 || (d[0] != dropTypeIconFrame && d[0] != dropTypeChatFrame) || d[2] != 1 {
				t.Fatalf("unexpected frame reward: %v", d)
			}
		}
	}
	f := &limit154{g: g, c: &connection.Client{CommanderID: p.ID}, month: uint32(now.Year())*100 + m, levels: levels, other: other[0]}
	f.ship = ll79Ship(t, g, p.ID, p.StarterShip)
	t.Logf("month=%d levels=%v off-month=%d", f.month, levels, f.other)
	return f
}

func (f *limit154) pass(id, seconds, month uint32) db.LimitChallenge {
	return db.LimitChallenge{CommanderID: f.c.CommanderID, ChallengeID: id, BestTime: seconds, PassMonth: month}
}

func (f *limit154) seed(t *testing.T, row db.LimitChallenge) {
	t.Helper()
	must(t, f.g.DB.PassLimitChallenge(t.Context(), db.PassLimitChallengeParams{
		CommanderID: row.CommanderID, ChallengeID: row.ChallengeID, BestTime: row.BestTime, PassMonth: row.PassMonth,
	}))
}

// A frame ID can name both an icon and a chat frame. Compare the full set
// from award_display and the saved challenges before and after CS_24020.
func (f *limit154) check(t *testing.T, want ...db.LimitChallenge) {
	t.Helper()
	ctx, who := t.Context(), f.c.CommanderID
	rows := map[uint32]db.LimitChallenge{}
	frames := map[db.AttireFrame]bool{}
	for _, r := range want {
		rows[r.ChallengeID] = r
		if r.Awarded {
			for _, d := range limitChallenges[r.ChallengeID].AwardDisplay {
				frames[db.AttireFrame{CommanderID: who, DropType: d[0], FrameID: d[1]}] = true
			}
		}
	}
	for i := 0; i < 2; i++ {
		if i == 1 {
			must(t, f.g.handleLimitChallenge(f.c, &protobuf.CS_24020{Type: proto.Uint32(0)}))
		}
		got, err := f.g.DB.ListLimitChallenges(ctx, who)
		must(t, err)
		if len(got) != len(rows) || slices.ContainsFunc(got, func(r db.LimitChallenge) bool { return r != rows[r.ChallengeID] }) {
			t.Fatalf("query step %d: rows %+v, want %+v", i, got, want)
		}
		owned, err := f.g.DB.ListAttireFrames(ctx, who)
		must(t, err)
		if len(owned) != len(frames) || slices.ContainsFunc(owned, func(frame db.AttireFrame) bool { return !frames[frame] }) {
			t.Fatalf("query step %d: frames %+v, want %+v", i, owned, slices.Collect(maps.Keys(frames)))
		}
	}
}

func (f *limit154) award(t *testing.T, ids ...uint32) {
	t.Helper()
	must(t, f.g.handleLimitChallengeAward(f.c, &protobuf.CS_24022{Challengeids: ids}))
}

func (f *limit154) finish(t *testing.T, id, score, seconds uint32) {
	t.Helper()
	must(t, f.g.handleFinishStage(f.c, &protobuf.CS_40003{
		System: proto.Uint32(systemLimitChallenge), Data: proto.Uint32(limitChallenges[id].DungeonID),
		Score: proto.Uint32(score), TotalTime: proto.Uint32(seconds),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(f.ship), DamageCause: proto.Uint32(1)}},
	}))
}

func TestLimitChallenge154Progress(t *testing.T) {
	f := limit154Fixture(t)
	a, b, c := f.levels[0], f.levels[1], f.levels[2]
	first := f.pass(a, 90, f.month-100)
	f.seed(t, first)
	f.check(t, first)
	open := func(id uint32, want bool) {
		t.Helper()
		got, ok, err := openLimitChallenge(t.Context(), f.g.DB.Queries, f.c.CommanderID, limitChallenges[id].DungeonID)
		must(t, err)
		if ok != want || (ok && got != id) {
			t.Fatalf("challenge %d: got %d open=%t, want open=%t", id, got, ok, want)
		}
	}
	open(a, true)
	open(f.other, false)
	open(b, false)
	f.finish(t, f.other, scoreS, 30)
	f.finish(t, b, scoreS, 30)
	f.finish(t, a, scoreC, 30)
	f.check(t, first)
	f.finish(t, a, scoreC+1, 110)
	first.PassMonth = f.month
	f.check(t, first) // slower win updates the month but not the best time
	open(b, false)
	f.award(t, a)
	first.Awarded = true
	f.check(t, first)
	open(b, true)
	open(c, false)
	f.finish(t, a, scoreS, 60)
	first.BestTime = 60
	f.check(t, first)
	f.finish(t, b, scoreA, 80)
	second := f.pass(b, 80, f.month)
	f.check(t, first, second)
	open(c, false)
	f.award(t, b)
	second.Awarded = true
	f.check(t, first, second)
	open(c, true)
}

func TestLimitChallenge154Batch(t *testing.T) {
	f := limit154Fixture(t)
	a, b, c := f.levels[0], f.levels[1], f.levels[2]
	first, second, third := f.pass(a, 55, f.month), f.pass(b, 66, f.month-100), f.pass(c, 77, f.month)
	f.seed(t, first)
	f.seed(t, second)
	f.check(t, first, second)
	// The first update happens before the invalid entry. Neither it nor
	// any frame should survive refusal of the whole batch.
	for _, tail := range []uint32{a, b, c} {
		f.award(t, a, tail)
		f.check(t, first, second)
	}
	f.award(t, a)
	first.Awarded = true
	second.PassMonth = f.month
	f.seed(t, second)
	f.seed(t, third)
	f.check(t, first, second, third)
	f.award(t, b, a)
	f.check(t, first, second, third)
	f.award(t, c, b)
	second.Awarded, third.Awarded = true, true
	f.check(t, first, second, third)
	f.award(t, b, c)
	f.check(t, first, second, third)
}

func TestLimitChallenge154Entry(t *testing.T) {
	f := limit154Fixture(t)
	a, b := f.levels[0], f.levels[1]
	first := f.pass(a, 70, f.month)
	f.seed(t, first)
	count := func() uint32 {
		t.Helper()
		counters, err := listTaskCounters(t.Context(), f.g.DB.Queries, f.c.CommanderID)
		must(t, err)
		return counters[taskCounterKey{subType: 113}]
	}
	start := count()
	begin := func(id, ship, delta uint32) {
		t.Helper()
		must(t, f.g.handleBeginStage(f.c, &protobuf.CS_40001{
			System: proto.Uint32(systemLimitChallenge), Data: proto.Uint32(limitChallenges[id].DungeonID), ShipIdList: []uint32{ship},
		}))
		if got := count(); got != start+delta {
			t.Fatalf("entry %d ship %d: counter=%d want %d", id, ship, got, start+delta)
		}
	}
	begin(a, f.ship+1, 0) // only one ship in this fixture
	begin(f.other, f.ship, 0)
	begin(b, f.ship, 0)
	begin(a, f.ship, 1)
	f.check(t, first)
	f.award(t, a)
	first.Awarded = true
	begin(b, f.ship, 1)
	begin(a, f.ship, 2)
	f.check(t, first)
}
