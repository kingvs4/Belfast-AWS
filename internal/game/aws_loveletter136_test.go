package game

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 136: the love letters (loveletters.go) from their requests, CS_12400
// opening a letter, CS_12404 recording Valentine gifts, CS_12408 the medal's
// level-up, and CS_12406 / 12410 that only answer, which no test sent before
// (CS_12402 is aws_love55_test.go's). No change to the game code. The data:
// group 10000 (exp_up 200, exp_upper_limit 12000, no relate groups) has a
// letter a year, 2018001 (2018, its own gift 41002) ... 2023001; 2019001's
// own gift is 41201, 2020001's 41601; 44001 is a gift of both 2022 and 2023.
// No server love_letters.json, so CS_12410 answers an empty letter. Replies
// can't be read: the tests look at the medals, letters, gifts and the bag.

const (
	ll136Group = 10000
	ll136Other = 10001
)

func ll136Client(t *testing.T) (*Game, *connection.Client, uint32) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return g, &connection.Client{CommanderID: player.ID}, player.ID
}

func ll136SetMedal(t *testing.T, g *Game, id, group, exp, level uint32) {
	t.Helper()
	must(t, g.DB.SetLoveLetterMedal(context.Background(), db.SetLoveLetterMedalParams{CommanderID: id, GroupID: group, Exp: exp, Level: level}))
}

func ll136Letters(t *testing.T, g *Game, id uint32) []uint32 {
	t.Helper()
	letters, err := g.DB.ListLoveLetters(context.Background(), id)
	must(t, err)
	slices.Sort(letters)
	return letters
}

func ll136Gifts(t *testing.T, g *Game, id uint32) []db.ListLoveLetterGiftsRow {
	t.Helper()
	gifts, err := g.DB.ListLoveLetterGifts(context.Background(), id)
	must(t, err)
	return gifts
}

func ll136Gift(item, group, year uint32) *protobuf.PT_OLD_LOVER_ITEM {
	return &protobuf.PT_OLD_LOVER_ITEM{ItemId: proto.Uint32(item), GroupId: proto.Uint32(group), Year: proto.Uint32(year)}
}

func ll136Realize(t *testing.T, g *Game, c *connection.Client, gifts ...*protobuf.PT_OLD_LOVER_ITEM) {
	t.Helper()
	must(t, g.handleRealizeLoveLetterGift(c, &protobuf.CS_12404{ItemList: gifts}))
}

func ll136Unlock(t *testing.T, g *Game, c *connection.Client, letter uint32) {
	t.Helper()
	must(t, g.handleUnlockLoveLetter(c, &protobuf.CS_12400{Id: proto.Uint32(letter)}))
}

func TestLL136Data(t *testing.T) {
	fullManualFixture(t)
	c := loverCharacters[ll136Group]
	if c.ExpUp != 200 || c.ExpUpperLimit != 12000 || len(c.RelateGroupID) != 0 || c.maxLevel() != 60 {
		t.Fatalf("character: %+v", c)
	}
	if got := loveLettersByGroup[ll136Group]; len(got) < 6 || got[0] != 2018001 || got[1] != 2019001 || got[2] != 2020001 {
		t.Fatalf("letters: %v", got)
	}
	for _, w := range []struct{ item, year, letter uint32 }{{41002, 2018, 2018001}, {44011, 2018, 2018001}, {41201, 2019, 2019001}, {41601, 2020, 2020001}, {44001, 2022, 2022001}, {44001, 2023, 2023001}} {
		if group, letter, ok := giftLetter(ll136Gift(w.item, ll136Group, w.year)); !ok || group != ll136Group || letter != w.letter {
			t.Fatalf("gift %d %d: %d %d %v", w.item, w.year, group, letter, ok)
		}
	}
	if _, _, ok := giftLetter(ll136Gift(41002, ll136Group, 2019)); ok {
		t.Fatal("41002 realizes 2019")
	}
	if _, _, ok := giftLetter(ll136Gift(41002, ll136Other, 2018)); ok {
		t.Fatal("41002 recorded for another group")
	}
	if len(loveLetterTexts) != 0 {
		t.Fatalf("%d letter texts", len(loveLetterTexts))
	}
}

func TestLL136Unlock(t *testing.T) {
	g, c, id := ll136Client(t)
	check := func(name string, want ...uint32) {
		t.Helper()
		if got := ll136Letters(t, g, id); !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Fatalf("%s: %v (want %v)", name, got, want)
		}
	}
	// no medal: level 0, nothing opens
	ll136Unlock(t, g, c, 2018001)
	check("no medal")
	ll136SetMedal(t, g, id, ll136Group, 400, 2)
	for _, letter := range []uint32{999999, 2020001, 2018002} { // unknown, past the level, another group's
		ll136Unlock(t, g, c, letter)
	}
	check("refused")
	ll136Unlock(t, g, c, 2019001)
	ll136Unlock(t, g, c, 2018001)
	ll136Unlock(t, g, c, 2018001) // again: nothing more
	check("level 2", 2018001, 2019001)
	// a recorded gift's letter comes first: with 2020's gift, 2020001 is the
	// first of the list, so level 1 opens it
	abFundItem(t, g, id, 41601, 1)
	ll136Realize(t, g, c, ll136Gift(41601, ll136Group, 2020))
	ll136SetMedal(t, g, id, ll136Group, 200, 1)
	ll136Unlock(t, g, c, 2020001)
	check("gift first", 2018001, 2019001, 2020001)
}

func TestLL136UnlockOrder(t *testing.T) {
	g, c, id := ll136Client(t)
	abFundItem(t, g, id, 41201, 1)
	ll136Realize(t, g, c, ll136Gift(41201, ll136Group, 2019))
	// the gift made level 1: only the first of the list, 2019001, opens
	if exp, level := llMedal(t, g, id, ll136Group); exp != 200 || level != 1 {
		t.Fatalf("medal %d %d", exp, level)
	}
	ll136Unlock(t, g, c, 2018001)
	if got := ll136Letters(t, g, id); len(got) != 0 {
		t.Fatalf("2018001 opened: %v", got)
	}
	ll136Unlock(t, g, c, 2019001)
	if got := ll136Letters(t, g, id); !slices.Equal(got, []uint32{2019001}) {
		t.Fatalf("2019001: %v", got)
	}
}

func TestLL136LevelUp(t *testing.T) {
	g, c, id := ll136Client(t)
	up := func(group uint32) {
		t.Helper()
		must(t, g.handleLoveLetterLevelUp(c, &protobuf.CS_12408{GroupId: proto.Uint32(group)}))
	}
	medal := func(name string, exp, level uint32) {
		t.Helper()
		if e, l := llMedal(t, g, id, ll136Group); e != exp || l != level {
			t.Fatalf("%s: exp %d level %d (want %d %d)", name, e, l, exp, level)
		}
	}
	up(ll136Group) // no medal
	medal("no medal", 0, 0)
	up(999999) // no such character
	ll136SetMedal(t, g, id, ll136Group, 399, 1)
	up(ll136Group) // 399 < 2 x 200
	medal("short", 399, 1)
	ll136SetMedal(t, g, id, ll136Group, 1000, 1)
	up(ll136Other) // another group's medal doesn't count
	medal("other", 1000, 1)
	up(ll136Group) // every level the exp pays for
	medal("up", 1000, 5)
	up(ll136Group) // 1000 < 6 x 200
	medal("again", 1000, 5)
	ll136SetMedal(t, g, id, ll136Group, 1200, 5)
	up(ll136Group)
	medal("exact", 1200, 6)
	// a level above what the exp pays for is kept, not lowered
	ll136SetMedal(t, g, id, ll136Group, 100, 2)
	up(ll136Group)
	medal("above", 100, 2)
}

func TestLL136Realize(t *testing.T) {
	g, c, id := ll136Client(t)
	medal := func(name string, exp, level uint32) {
		t.Helper()
		if e, l := llMedal(t, g, id, ll136Group); e != exp || l != level {
			t.Fatalf("%s: exp %d level %d (want %d %d)", name, e, l, exp, level)
		}
	}
	gifts := func(name string, want int) {
		t.Helper()
		if got := ll136Gifts(t, g, id); len(got) != want {
			t.Fatalf("%s: gifts %+v (want %d)", name, got, want)
		}
	}
	abFundItem(t, g, id, 41002, 1)
	abFundItem(t, g, id, 41201, 1)
	abFundItem(t, g, id, 44001, 1)
	abFundItem(t, g, id, 44011, 1) // every group's 2018 gift
	// refused, nothing recorded: not in the bag, two of one year, more of an
	// item than owned, a year the item isn't of, another group's record
	for name, list := range map[string][]*protobuf.PT_OLD_LOVER_ITEM{
		"not owned":   {ll136Gift(41601, ll136Group, 2020)},
		"same year":   {ll136Gift(41002, ll136Group, 2018), ll136Gift(44011, ll136Group, 2018)},
		"count":       {ll136Gift(44001, ll136Group, 2022), ll136Gift(44001, ll136Group, 2023)},
		"wrong year":  {ll136Gift(41002, ll136Group, 2019)},
		"wrong group": {ll136Gift(41002, ll136Other, 2018)},
	} {
		ll136Realize(t, g, c, list...)
		gifts(name, 0)
		medal(name, 0, 0)
	}
	// one gift: exp_up and a level
	ll136Realize(t, g, c, ll136Gift(41002, ll136Group, 2018))
	gifts("one", 1)
	medal("one", 200, 1)
	// the list replaces the recorded one: one more
	ll136Realize(t, g, c, ll136Gift(41002, ll136Group, 2018), ll136Gift(41201, ll136Group, 2019))
	gifts("two", 2)
	medal("two", 400, 2)
	// a second 44001: both years
	abFundItem(t, g, id, 44001, 1)
	ll136Realize(t, g, c, ll136Gift(41002, ll136Group, 2018), ll136Gift(41201, ll136Group, 2019), ll136Gift(44001, ll136Group, 2022), ll136Gift(44001, ll136Group, 2023))
	gifts("four", 4)
	medal("four", 800, 4)
	// the items are kept
	for item, want := range map[uint32]uint32{41002: 1, 41201: 1, 44001: 2, 44011: 1} {
		if got := msItem(t, g, id, item); got != want {
			t.Fatalf("item %d: %d (want %d)", item, got, want)
		}
	}
	// the same list again: no change
	ll136Realize(t, g, c, ll136Gift(41002, ll136Group, 2018), ll136Gift(41201, ll136Group, 2019), ll136Gift(44001, ll136Group, 2022), ll136Gift(44001, ll136Group, 2023))
	medal("same", 800, 4)
	// a refused list leaves the recorded one
	ll136Realize(t, g, c, ll136Gift(41601, ll136Group, 2020))
	gifts("refused", 4)
	medal("refused", 800, 4)
	// dropping gifts lowers the medal back, on top of exp earned otherwise
	ll136SetMedal(t, g, id, ll136Group, 1000, 4)
	ll136Realize(t, g, c, ll136Gift(41201, ll136Group, 2019))
	gifts("one left", 1)
	medal("one left", 400, 1)
	// never below 0
	ll136SetMedal(t, g, id, ll136Group, 100, 0)
	ll136Realize(t, g, c)
	gifts("none", 0)
	medal("none", 0, 0)
}

func TestLL136Queries(t *testing.T) {
	g, c, id := ll136Client(t)
	snapshot := func() []any {
		t.Helper()
		medals, err := g.DB.ListLoveLetterMedals(context.Background(), id)
		must(t, err)
		return []any{medals, ll136Letters(t, g, id), ll136Gifts(t, g, id)}
	}
	calls := func() {
		t.Helper()
		must(t, g.handleLoveLetters(c, &protobuf.CS_12406{}))
		for _, letter := range []uint32{2018001, 999999} {
			must(t, g.handleLoveLetterContent(c, &protobuf.CS_12410{LetterId: proto.Uint32(letter)}))
		}
	}
	calls() // nothing yet
	abFundItem(t, g, id, 41201, 1)
	ll136Realize(t, g, c, ll136Gift(41201, ll136Group, 2019))
	ll136SetMedal(t, g, id, ll136Group, 400, 2)
	ll136Unlock(t, g, c, 2018001)
	before := snapshot()
	calls()
	if after := snapshot(); !reflect.DeepEqual(after, before) {
		t.Fatalf("answers changed the state: %v, was %v", after, before)
	}
}
