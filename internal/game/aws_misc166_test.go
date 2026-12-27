package game

import (
	"context"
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

// Patch 166: chapter drop ships, collection award, compensations, item
// compose and cryptolalia unlock.
type misc166 struct {
	g *Game
	c *connection.Client
}

func misc166Fixture(t *testing.T) *misc166 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return &misc166{g: g, c: &connection.Client{CommanderID: player.ID}}
}

func (f *misc166) gold(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.c.CommanderID, ResourceGold)
}

func (f *misc166) items(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.ListItems(t.Context(), f.c.CommanderID)
	must(t, err)
	for _, row := range rows {
		if row.ItemID == id {
			return row.Count
		}
	}
	return 0
}

func (f *misc166) grantItem(t *testing.T, id, count uint32) {
	t.Helper()
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, func(tx *Tx) error {
		return tx.AddItem(id, count)
	})
	must(t, err)
}

func TestMisc166ChapterDrops(t *testing.T) {
	f := misc166Fixture(t)
	drops := []*protobuf.DROPINFO{
		dropInfo(dropTypeShip, 1001, 1),
		dropInfo(dropTypeResource, ResourceGold, 10),
		dropInfo(dropTypeShip, 1002, 1),
	}
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, func(tx *Tx) error {
		return tx.recordChapterDrops(101, drops)
	})
	must(t, err)
	ships, err := f.g.DB.ListChapterDropShips(t.Context(), db.ListChapterDropShipsParams{
		CommanderID: f.c.CommanderID, ChapterID: 101,
	})
	must(t, err)
	if !slices.Equal(ships, []uint32{1001, 1002}) {
		t.Fatalf("chapter drops %v", ships)
	}
	must(t, f.g.handleChapterDropShips(f.c, &protobuf.CS_13109{Id: proto.Uint32(101)}))
	must(t, f.g.handleChapterDropShips(f.c, &protobuf.CS_13109{Id: proto.Uint32(999)}))
	ships, err = f.g.DB.ListChapterDropShips(t.Context(), db.ListChapterDropShipsParams{
		CommanderID: f.c.CommanderID, ChapterID: 999,
	})
	must(t, err)
	if len(ships) != 0 {
		t.Fatalf("unknown chapter drops %v", ships)
	}
}

func TestMisc166CollectionAward(t *testing.T) {
	f := misc166Fixture(t)
	ids := slices.Sorted(maps.Keys(storeupConfigs))
	if len(ids) < 2 {
		t.Fatal("need storeup configs")
	}
	id, gated := ids[0], ids[1]
	old, oldGated := storeupConfigs[id], storeupConfigs[gated]
	t.Cleanup(func() { storeupConfigs[id], storeupConfigs[gated] = old, oldGated })
	storeupConfigs[id] = storeupConfig{
		Level:        []uint32{0, 0},
		AwardDisplay: [][]uint32{{dropTypeResource, ResourceGold, 10}, {dropTypeResource, ResourceGold, 20}},
	}
	storeupConfigs[gated] = storeupConfig{
		Level:        []uint32{1},
		AwardDisplay: [][]uint32{{dropTypeResource, ResourceGold, 10}},
	}
	claim := func(id, index uint32) {
		t.Helper()
		must(t, f.g.handleCollectionAward(f.c, &protobuf.CS_17005{
			Id: proto.Uint32(id), AwardIndex: proto.Uint32(index),
		}))
	}
	gold := f.gold(t)
	claim(gated, 1) // stars below its level
	claim(id, 0)
	claim(id, 2) // out of order
	claim(id, 3) // past the last award
	claim(999999, 1)
	if f.gold(t) != gold {
		t.Fatal("refused collection award paid")
	}
	claim(id, 1)
	if f.gold(t) != gold+10 {
		t.Fatalf("first award gold %d, want %d", f.gold(t), gold+10)
	}
	claim(id, 1) // duplicate
	if f.gold(t) != gold+10 {
		t.Fatal("duplicate collection award paid")
	}
	claim(id, 2)
	if f.gold(t) != gold+30 {
		t.Fatalf("second award gold %d, want %d", f.gold(t), gold+30)
	}
	awards, err := collectionAwards(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if len(awards) != 1 || awards[0].GetId() != id || !slices.Equal(awards[0].GetAwardIndex(), []uint32{1, 2}) {
		t.Fatalf("collection awards %+v", awards)
	}
}

func TestMisc166Compensation(t *testing.T) {
	f := misc166Fixture(t)
	now := time.Now()
	mail := Mail{
		Title: "t", Sender: "s", Content: "c",
		Attachments: []*protobuf.DROPINFO{dropInfo(dropTypeResource, ResourceGold, 10)},
	}
	id, err := SendCompensation(t.Context(), f.g.DB.Queries, f.c.CommanderID, mail, now, now.Add(time.Hour))
	must(t, err)
	if _, err := SendCompensation(t.Context(), f.g.DB.Queries, f.c.CommanderID, mail, now, now); err == nil {
		t.Fatal("compensation expiring at send time accepted")
	}
	attachments, err := mail.check()
	must(t, err)
	expired, err := f.g.DB.CreateCompensation(t.Context(), db.CreateCompensationParams{
		CommanderID: f.c.CommanderID, Date: now.Add(-2 * time.Hour).Unix(),
		Expires: now.Add(-time.Hour).Unix(), Title: "old", Sender: "s", Content: "c",
		Attachments: attachments,
	})
	must(t, err)
	state, err := compensationState(t.Context(), f.g.DB.Queries, f.c.CommanderID, now)
	must(t, err)
	if state.GetNumber() != 1 || state.GetMaxTimestamp() == 0 {
		t.Fatalf("compensation state %+v", state)
	}
	must(t, f.g.handleCompensations(f.c, &protobuf.CS_30102{}))
	claim := func(id uint32) {
		t.Helper()
		must(t, f.g.handleClaimCompensation(f.c, &protobuf.CS_30104{RewardId: proto.Uint32(id)}))
	}
	gold := f.gold(t)
	claim(expired)
	claim(999999)
	if f.gold(t) != gold {
		t.Fatal("refused compensation paid")
	}
	claim(id)
	if f.gold(t) != gold+10 {
		t.Fatalf("compensation gold %d, want %d", f.gold(t), gold+10)
	}
	claim(id) // duplicate
	if f.gold(t) != gold+10 {
		t.Fatal("duplicate compensation paid")
	}
	state, err = compensationState(t.Context(), f.g.DB.Queries, f.c.CommanderID, now)
	must(t, err)
	if state.GetNumber() != 0 {
		t.Fatalf("compensation state after claim %+v", state)
	}
}

func TestMisc166Compose(t *testing.T) {
	f := misc166Fixture(t)
	var id uint32
	var compose itemCompose
	for _, candidate := range slices.Sorted(maps.Keys(itemComposes)) {
		if _, ok := itemUses[itemComposes[candidate].target]; ok {
			id, compose = candidate, itemComposes[candidate]
			break
		}
	}
	if id == 0 {
		t.Fatal("need a composable item")
	}
	run := func(id, num uint32) {
		t.Helper()
		must(t, f.g.handleComposeItem(f.c, &protobuf.CS_15006{
			Id: proto.Uint32(id), Num: proto.Uint32(num),
		}))
	}
	before, targetBefore := f.items(t, id), f.items(t, compose.target)
	run(id, 0)
	run(999999, 1)
	run(id, 1) // not enough yet, unless the fixture already holds some
	if f.items(t, id) >= compose.number {
		t.Skip("fixture already holds enough to compose")
	}
	if f.items(t, id) != before || f.items(t, compose.target) != targetBefore {
		t.Fatal("refused compose changed items")
	}
	f.grantItem(t, id, compose.number-before)
	run(id, 1)
	if f.items(t, id) != 0 || f.items(t, compose.target) != targetBefore+1 {
		t.Fatalf("compose left %d -> %d", f.items(t, id), f.items(t, compose.target))
	}
	run(id, 1<<30) // cost overflow / not enough
	if f.items(t, compose.target) != targetBefore+1 {
		t.Fatal("overflow compose paid")
	}
}

func TestMisc166Cryptolalia(t *testing.T) {
	f := misc166Fixture(t)
	ids := slices.Sorted(maps.Keys(cryptolaliaStories))
	if len(ids) == 0 {
		t.Fatal("need cryptolalia stories")
	}
	id := ids[0]
	old := cryptolaliaStories[id]
	t.Cleanup(func() { cryptolaliaStories[id] = old })
	story := old
	story.Time = gamedata.Window{Always: true}
	story.Cost1 = []uint32{dropTypeResource, ResourceGold, 5}
	story.Cost2 = []uint32{dropTypeResource, ResourceGold, 3}
	cryptolaliaStories[id] = story
	unlock := func(id, costType uint32) {
		t.Helper()
		must(t, f.g.handleUnlockCryptolalia(f.c, &protobuf.CS_16205{
			Id: proto.Uint32(id), CostType: proto.Uint32(costType),
		}))
	}
	must(t, f.g.DB.AddResource(t.Context(), db.AddResourceParams{
		CommanderID: f.c.CommanderID, ResourceID: ResourceGold, Amount: 100,
	}))
	gold := f.gold(t)
	unlock(999999, cryptolaliaCostGem)
	unlock(id, 99)
	if f.gold(t) != gold {
		t.Fatal("refused cryptolalia unlock paid")
	}
	unlock(id, cryptolaliaCostTicket)
	if f.gold(t) != gold-3 {
		t.Fatalf("ticket cost gold %d, want %d", f.gold(t), gold-3)
	}
	unlock(id, cryptolaliaCostGem) // duplicate
	if f.gold(t) != gold-3 {
		t.Fatal("duplicate cryptolalia unlock paid")
	}
	unlocked, err := f.g.DB.ListCryptolalia(t.Context(), f.c.CommanderID)
	must(t, err)
	if !slices.Contains(unlocked, id) {
		t.Fatalf("cryptolalia unlocks %v", unlocked)
	}
}
