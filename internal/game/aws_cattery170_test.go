package game

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 170: cattery home, scene, housing, daily ops and slot style.
type cattery170 struct {
	g *Game
	c *connection.Client
}

func cattery170Fixture(t *testing.T) *cattery170 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return &cattery170{g: g, c: &connection.Client{CommanderID: player.ID}}
}

func (f *cattery170) grant(t *testing.T, fn func(tx *Tx) error) {
	t.Helper()
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, fn)
	must(t, err)
}

func (f *cattery170) mkCat(t *testing.T, template uint32) db.Meowfficer {
	t.Helper()
	tpl, ok := meowfficerTemplates[template]
	if !ok {
		t.Fatalf("template %d unknown", template)
	}
	var cat db.Meowfficer
	f.grant(t, func(tx *Tx) error {
		var err error
		cat, err = tx.createMeowfficer(tpl)
		return err
	})
	return cat
}

func (f *cattery170) slots(t *testing.T) []db.MeowfficerCattery {
	t.Helper()
	slots, err := f.g.DB.ListMeowfficerCatteries(t.Context(), f.c.CommanderID)
	must(t, err)
	return slots
}

func (f *cattery170) state(t *testing.T) db.MeowfficerState {
	t.Helper()
	state, err := meowfficerState(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	return state
}

func (f *cattery170) cat(t *testing.T, id uint32) db.Meowfficer {
	t.Helper()
	cat, err := f.g.DB.GetMeowfficer(t.Context(), db.GetMeowfficerParams{
		CommanderID: f.c.CommanderID, ID: id,
	})
	must(t, err)
	return cat
}

func TestCattery170HomeSceneStyle(t *testing.T) {
	f := cattery170Fixture(t)
	// New home: level 1, one nest, style 1 only.
	must(t, f.g.handleCommanderHome(f.c, &protobuf.CS_25026{Type: proto.Uint32(0)}))
	if got := f.state(t); got.HomeLevel != 1 || got.HomeExp != 0 {
		t.Fatalf("initial state %+v", got)
	}
	// Scene open/close is a no-op either way.
	for _, open := range []uint32{0, 1, 999999} {
		must(t, f.g.handleCatteryScene(f.c, &protobuf.CS_25036{IsOpen: proto.Uint32(open)}))
	}
	home := cattery(1)
	if home.NestNumber != 1 || len(home.NestStyles) != 1 {
		t.Fatalf("level 1 home %+v", home)
	}
	style := func(slot, style uint32) {
		t.Helper()
		must(t, f.g.handleChangeCatteryStyle(f.c, &protobuf.CS_25032{
			Slotidx: proto.Uint32(slot), Styleidx: proto.Uint32(style),
		}))
	}
	// Locked style, unopened slot and slot 0 are refused, nothing stored.
	style(1, 999999)
	style(2, home.NestStyles[0])
	style(0, home.NestStyles[0])
	if slots := f.slots(t); len(slots) != 0 {
		t.Fatalf("refused style stored %+v", slots)
	}
	// Same style as the default is refused too.
	style(1, home.NestStyles[0])
	if slots := f.slots(t); len(slots) != 0 {
		t.Fatalf("same style stored %+v", slots)
	}
}

func TestCattery170Housing(t *testing.T) {
	f := cattery170Fixture(t)
	cat := f.mkCat(t, 10011)
	put := func(slot, catID uint32) {
		t.Helper()
		must(t, f.g.handlePutMeowfficerInCattery(f.c, &protobuf.CS_25030{
			Slotidx: proto.Uint32(slot), CommanderId: proto.Uint32(catID),
		}))
	}
	// Empty slot take-out, unopened slot, unknown cat refused.
	put(1, 0)
	put(2, cat.ID)
	put(0, cat.ID)
	put(1, 999999)
	if slots := f.slots(t); len(slots) != 0 {
		t.Fatalf("refused housing stored %+v", slots)
	}
	put(1, cat.ID)
	slots := f.slots(t)
	if len(slots) != 1 || slots[0].MeowfficerID != cat.ID || slots[0].ExpTime == 0 {
		t.Fatalf("housed slots %+v", slots)
	}
	// Same cat again refused; home view settles without error.
	put(1, cat.ID)
	must(t, f.g.handleCommanderHome(f.c, &protobuf.CS_25026{Type: proto.Uint32(0)}))
	// Take out, then take out again refused.
	put(1, 0)
	if slots := f.slots(t); len(slots) != 1 || slots[0].MeowfficerID != 0 {
		t.Fatalf("after take-out %+v", slots)
	}
	put(1, 0)
	// Re-house works after take-out.
	put(1, cat.ID)
	if slots := f.slots(t); slots[0].MeowfficerID != cat.ID {
		t.Fatalf("re-housed %+v", slots)
	}
}

func TestCattery170Ops(t *testing.T) {
	f := cattery170Fixture(t)
	op := func(typ uint32) {
		t.Helper()
		must(t, f.g.handleCatteryOp(f.c, &protobuf.CS_25028{Type: proto.Uint32(typ)}))
	}
	// No housed cat: every op, valid or not, is refused and grants nothing.
	for _, typ := range []uint32{0, catteryClean, catteryFeed, catteryPlay, 999999} {
		op(typ)
	}
	if got := f.state(t); got.HomeExp != 0 || got.HomeClean != 0 {
		t.Fatalf("empty ops granted %+v", got)
	}
	cat := f.mkCat(t, 10011)
	must(t, f.g.handlePutMeowfficerInCattery(f.c, &protobuf.CS_25030{
		Slotidx: proto.Uint32(1), CommanderId: proto.Uint32(cat.ID),
	}))
	home := cattery(1)
	// Clean: home exp +CleanExp, cleanliness +flower[0], times recorded.
	op(catteryClean)
	state := f.state(t)
	if state.HomeExp != home.CleanExp {
		t.Fatalf("after clean home exp %d, want %d", state.HomeExp, home.CleanExp)
	}
	if state.HomeClean == 0 {
		t.Fatalf("after clean cleanliness %+v", state)
	}
	if got := f.cat(t, cat.ID); got.HomeCleanTime == 0 {
		t.Fatalf("cat clean time not recorded %+v", got)
	}
	if slots := f.slots(t); slots[0].CleanTime == 0 {
		t.Fatalf("slot clean time not recorded %+v", slots)
	}
	// Second clean same day refused, no double grant.
	op(catteryClean)
	if got := f.state(t); got.HomeExp != state.HomeExp || got.HomeClean != state.HomeClean {
		t.Fatalf("second clean granted %+v -> %+v", state, got)
	}
	// Feed: home exp +feed_level[3], cat exp grows, second feed refused.
	beforeCat := f.cat(t, cat.ID)
	op(catteryFeed)
	state = f.state(t)
	wantExp := home.CleanExp + nth(home.FeedLevel, 3)
	// Home may level up and carry exp over; only check it moved or levelled.
	if state.HomeLevel == 1 && state.HomeExp != wantExp {
		t.Fatalf("after feed home exp %d, want %d", state.HomeExp, wantExp)
	}
	afterCat := f.cat(t, cat.ID)
	if afterCat.HomeFeedTime == 0 {
		t.Fatalf("cat feed time not recorded %+v", afterCat)
	}
	if afterCat.Level == beforeCat.Level && afterCat.Exp <= beforeCat.Exp {
		t.Fatalf("feed gave cat no exp %+v -> %+v", beforeCat, afterCat)
	}
	op(catteryFeed)
	if got := f.state(t); got.HomeExp != state.HomeExp || got.HomeLevel != state.HomeLevel {
		t.Fatalf("second feed granted %+v -> %+v", state, got)
	}
	// Play: recorded once, second play refused.
	op(catteryPlay)
	if got := f.cat(t, cat.ID); got.HomePlayTime == 0 {
		t.Fatalf("cat play time not recorded %+v", got)
	}
	if slots := f.slots(t); slots[0].PlayTime == 0 {
		t.Fatalf("slot play time not recorded %+v", slots)
	}
	state = f.state(t)
	op(catteryPlay)
	if got := f.state(t); got.HomeExp != state.HomeExp || got.HomeLevel != state.HomeLevel {
		t.Fatalf("second play granted %+v -> %+v", state, got)
	}
	// Invalid op type still refused after housing.
	op(999999)
}
