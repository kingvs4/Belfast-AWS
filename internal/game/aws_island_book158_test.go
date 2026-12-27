package game

import (
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// OnFishingEnd and InitFishTypeData mark the fish locally. Neither sends
// CS_21340 before IslandUnlockIllustrationCommand submits the book ID.
func TestIslandBook158Catch(t *testing.T) {
	f := fish156Fixture(t)
	f.join(t)
	f.cast(t, f.id, f.point)
	cast := f.pending(t)
	id, ok := islandBookByLink[[2]uint32{islandBookFish, cast.Fish}]
	if !ok || cast.Fish == 0 {
		t.Fatalf("no fish illustration for cast %+v", cast)
	}
	unlock := func() {
		t.Helper()
		must(t, f.g.handleIslandBookUnlock(f.c, &protobuf.CS_21343{BookIds: []uint32{id}}))
	}
	unlock()
	if b := is146Island(t, f.g, f.c).private().ViewBook; len(b.BookList) != 0 || len(b.BookCollects) != 0 {
		t.Fatalf("pending cast unlocked a fish: %v", b)
	}
	f.end(t, f.id, f.point, islandFishingSuccess)
	saved := is146Island(t, f.g, f.c).private()
	if len(saved.FishSys.FishWeight) != 1 || saved.FishSys.FishWeight[0].GetFishId() != cast.Fish {
		t.Fatal("completed cast did not save the fish")
	}
	unlock()
	book := is146Island(t, f.g, f.c).private().ViewBook
	if !slices.Equal(book.BookList, []uint32{id}) || len(book.BookCollects) != 1 {
		t.Fatalf("saved catch did not unlock fish %d book %d: %v", cast.Fish, id, book)
	}
	if got := book.BookCollects[0]; got.GetId() != id || got.GetBase() != islandBook[id].CollectAdd {
		t.Fatalf("wrong collection base %v", got)
	}
	unlock()
	if !proto.Equal(book, is146Island(t, f.g, f.c).private().ViewBook) {
		t.Fatal("duplicate fish unlock changed the book")
	}
}

func entries158(t *testing.T, kind uint32) []uint32 {
	t.Helper()
	var ids []uint32
	for _, id := range slices.Sorted(maps.Keys(islandBook)) {
		e := islandBook[id]
		if e.Type == kind && e.CollectAdd > 0 && e.UnlockID != 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		t.Fatalf("need two illustrations of kind %d", kind)
	}
	return ids
}

func TestIslandBook158SavedFish(t *testing.T) {
	g, c := il150Fixture(t)
	ids := entries158(t, islandBookFish)
	id, other := ids[0], ids[1]
	e := islandBook[id]
	if len(e.AwardUnlock) != 1 || len(e.AwardUnlock[0]) != 3 || e.AwardUnlock[0][0] != dropTypeIslandAbility || len(e.CollectStar) != 2 {
		t.Fatalf("fish config %+v", e)
	}
	ability := e.AwardUnlock[0][1]
	seed := func(cups uint32) {
		t.Helper()
		is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
			s.private().FishSys.FishWeight = []*protobuf.PB_FISH_WEIGHT{fish156Record(e.UnlockID, 310, 1490, cups)}
			return nil
		})
	}
	seed(1)
	unlock := func(list ...uint32) {
		t.Helper()
		must(t, g.handleIslandBookUnlock(c, &protobuf.CS_21343{BookIds: list}))
	}
	points := func(list ...uint32) {
		t.Helper()
		must(t, g.handleIslandBookPoints(c, &protobuf.CS_21345{BookIds: list}))
	}
	orig := is146Island(t, g, c)
	if slices.Contains(orig.public().AbilityList, ability) {
		t.Fatal("ability already owned")
	}
	for _, bad := range []uint32{other, id} {
		unlock(id, bad)
		got := is146Island(t, g, c)
		if !proto.Equal(orig.private().ViewBook, got.private().ViewBook) || !slices.Equal(orig.public().AbilityList, got.public().AbilityList) {
			t.Fatal("failed batch kept a partial unlock")
		}
	}
	unlock(id)
	saved := is146Island(t, g, c)
	if !slices.Contains(saved.public().AbilityList, ability) || !slices.Equal(saved.private().ViewBook.BookList, []uint32{id}) {
		t.Fatalf("missing fish or ability %d", ability)
	}
	check := func(n int) {
		t.Helper()
		b := is146Island(t, g, c).private().ViewBook
		if len(b.BookCollects) != 1 || b.BookCollects[0].GetId() != id || len(b.BookCollects[0].StarList) != n {
			t.Fatalf("want %d cup steps: %v", n, b)
		}
		for _, step := range e.CollectStar {
			if step[0] <= uint32(n) && !slices.ContainsFunc(b.BookCollects[0].StarList, func(v *protobuf.PB_LV_COLLECT) bool { return v.GetLv() == step[0] && v.GetValue() == step[1] }) {
				t.Fatalf("missing cup %v", step)
			}
		}
	}
	points(id, other)
	check(0)
	points(id, id)
	check(1)
	seed(3)
	points(id)
	points(id)
	check(2)
}

func TestIslandBook158Item(t *testing.T) {
	g, c := il150Fixture(t)
	var id uint32
	for _, key := range entries158(t, islandBookItem) {
		e := islandBook[key]
		if len(e.CollectStar) >= 2 && e.CollectStar[0][0] > 1 && e.CollectStar[1][0] > e.CollectStar[0][0] && islandItems[e.UnlockID].Type == islandItemMaterial && len(e.AwardUnlock) == 0 {
			id = key
			break
		}
	}
	if id == 0 {
		t.Fatal("need a material with two collection steps")
	}
	e := islandBook[id]
	threshold := e.CollectStar[0][0]
	give := func(n uint32) {
		t.Helper()
		is146Edit(t, g, c, func(tx *Tx, _ *islandState) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeIslandItem, e.UnlockID, n)})
		})
	}
	points := func() { t.Helper(); must(t, g.handleIslandBookPoints(c, &protobuf.CS_21345{BookIds: []uint32{id}})) }
	give(threshold - 1)
	must(t, g.handleIslandBookUnlock(c, &protobuf.CS_21343{BookIds: []uint32{id}}))
	points()
	b := is146Island(t, g, c).private().ViewBook
	if len(b.BookCollects) != 1 || b.BookCollects[0].GetId() != id || len(b.BookCollects[0].StarList) != 0 {
		t.Fatalf("below threshold: %v", b)
	}
	// Collection counts are historical, not the number still in storage.
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error { return s.takeIslandItem(e.UnlockID, threshold-1) })
	give(1)
	points()
	points()
	b = is146Island(t, g, c).private().ViewBook
	if len(b.ItemList) != 1 || b.ItemList[0].GetId() != e.UnlockID || b.ItemList[0].GetNum() != threshold {
		t.Fatalf("history: %v", b.ItemList)
	}
	steps := b.BookCollects[0].StarList
	if len(steps) != 1 || steps[0].GetLv() != threshold || steps[0].GetValue() != e.CollectStar[0][1] {
		t.Fatalf("item stars: %v", steps)
	}
}

func TestIslandBook158Award(t *testing.T) {
	g, c := il150Fixture(t)
	ids := entries158(t, islandBookNpc)
	id, other := ids[0], ids[1]
	e := islandBook[id]
	var level, wrong uint32
	for _, key := range slices.Sorted(maps.Keys(islandBookRewards)) {
		r := islandBookRewards[key]
		if r.NeedExp != e.CollectAdd || len(r.Award) != 3 || r.Award[0] != dropTypeIslandItem || r.Award[2] == 0 {
			continue
		}
		if r.Type == e.Type {
			level = key
		} else {
			wrong = key
		}
	}
	if level == 0 || wrong == 0 {
		t.Fatal("need matching and unrelated point rewards")
	}
	award := func(n uint32) {
		t.Helper()
		must(t, g.handleIslandBookAward(c, &protobuf.CS_21347{Lv: proto.Uint32(n)}))
	}
	condition := func(link uint32) {
		t.Helper()
		must(t, g.handleIslandBookCondition(c, &protobuf.CS_21340{Type: proto.Uint32(e.Type), CondId: proto.Uint32(link)}))
	}
	before := il151Read(t, g, c)
	check := func(want ...uint32) {
		t.Helper()
		b := is146Island(t, g, c).private().ViewBook
		if !slices.Equal(b.BookAwards, want) {
			t.Fatalf("awards %v want %v", b.BookAwards, want)
		}
		il151Same(t, "book award", g, c, before)
	}
	condition(0)
	condition(e.UnlockID)
	condition(e.UnlockID)
	b := is146Island(t, g, c).private().ViewBook
	if len(b.CondList) != 1 || b.CondList[0].GetType() != e.Type || !slices.Equal(b.CondList[0].UnlockIds, []uint32{e.UnlockID}) {
		t.Fatalf("conditions %v", b.CondList)
	}
	award(level)
	check()
	must(t, g.handleIslandBookUnlock(c, &protobuf.CS_21343{BookIds: []uint32{other}}))
	if len(is146Island(t, g, c).private().ViewBook.BookList) != 0 {
		t.Fatal("unrelated NPC unlocked")
	}
	must(t, g.handleIslandBookUnlock(c, &protobuf.CS_21343{BookIds: []uint32{id}}))
	award(wrong)
	check()
	award(level)
	drop := islandBookRewards[level].Award
	before.items[drop[1]] += drop[2]
	check(level)
	award(level)
	check(level)
}
