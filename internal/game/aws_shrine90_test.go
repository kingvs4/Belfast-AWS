package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 90 (2026-12-11): ACTIVITY_TYPE_SHRINE (63). A shipgirls' wish (mini game
// type 5, op 2) adds 1 to data2 of the running shrine pages; 7 days and 7
// wishes let cmd 1 take the year's invitation once.

const (
	shrineActivity90 = uint32(50298) // WinterFestival2025ShrinePage
	shrineShipGame90 = uint32(79)    // 2025神社舰娘许愿 (hub 67)
)

func TestShrineIsServed(t *testing.T) {
	fullManualFixture(t)
	itemRows, err := gamedata.Table[struct {
		Usage string `json:"usage"`
	}]("item_data_statistics")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uint32]uint32{5142: 60457, 5720: 60519, 50298: 60565} {
		if item, ok := shrineAward(activityConfigs[id]); !ok || item != want {
			t.Fatalf("activity %d: award %d %v, want %d", id, item, ok, want)
		}
		if row, ok := itemRows[want]; !ok || row.Usage != "usage_invitation" {
			t.Fatalf("item %d is not an invitation in item_data_statistics: %+v %v", want, row, ok)
		}
	}
	if _, ok := shrineAward(activityConfigs[turntableActivity89]); ok {
		t.Fatal("another type read as a shrine")
	}
	if g := miniGames[shrineShipGame90]; g.Type != miniGameTypeShrineShips || g.shrineWishes != 1 {
		t.Fatalf("mini game %d: %+v", shrineShipGame90, g)
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	if got := newActivityStateAt(activityConfigs[shrineActivity90], start).Data3; got != uint32(start.Unix()) {
		t.Fatalf("data3 %d", got)
	}
}

func TestShrineWishesAndAward(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, shrineActivity90)
	start := time.Now()
	open.Time.Start = start
	activityConfigs[shrineActivity90] = open
	if s := activityPTInfo(t, game, player, shrineActivity90); s.GetData3() != uint32(start.Unix()) || s.GetData2() != 0 {
		t.Fatalf("at the start data2 %d data3 %d", s.GetData2(), s.GetData3())
	}
	day := func(n int) time.Time { return start.Add(time.Duration(n-1) * 24 * time.Hour) }
	wish := func(now time.Time, slot uint32) error {
		t.Helper()
		_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			_, err := miniGameSpecialOp(tx, miniGames[shrineShipGame90], true, []uint32{shrineShipGame90, miniGameRequestSave, 0, slot, 89}, now)
			return err
		})
		return err
	}
	wishes := func() uint32 { t.Helper(); return state(t, game, player.ID, shrineActivity90).Data2 }
	apply := func(cmd uint32, now time.Time) error {
		t.Helper()
		_, err := game.shrineApply(client, open, ops(shrineActivity90, cmd, 0, 0), now)
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return err
	}

	if err := wish(day(1), 1); err != nil {
		t.Fatalf("wish day 1: %v", err)
	}
	if got := wishes(); got != 1 {
		t.Fatalf("after a wish data2 %d", got)
	}
	if got := state(t, game, player.ID, 5142).Data2; got != 0 {
		t.Fatalf("a closed shrine page counted the wish: %d", got)
	}
	if err := wish(day(1), 2); !refused(err) {
		t.Fatalf("a second wish on day 1: %v", err)
	}
	if got := wishes(); got != 1 {
		t.Fatalf("a refused wish counted: %d", got)
	}
	// through the dispatch (now = day 1): too early
	if err := game.handleActivityOperation(client, ops(shrineActivity90, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if s := state(t, game, player.ID, shrineActivity90); s.Data1 != 0 {
		t.Fatalf("award taken on day 1: %+v", s)
	}
	for d := 2; d <= 6; d++ {
		if err := wish(day(d), uint32(d)); err != nil {
			t.Fatalf("wish day %d: %v", d, err)
		}
	}
	if refused(apply(1, day(8))) == false {
		t.Fatal("award with 6 wishes")
	}
	if err := wish(day(7), 7); err != nil {
		t.Fatalf("wish day 7: %v", err)
	}
	if got := wishes(); got != 7 {
		t.Fatalf("after 7 days data2 %d", got)
	}
	if !refused(apply(1, day(6))) {
		t.Fatal("award before day 7")
	}
	if !refused(apply(2, day(7))) {
		t.Fatal("cmd 2")
	}
	drops, err := game.shrineApply(client, open, ops(shrineActivity90, 1, 0, 0), day(7))
	if err != nil || len(drops) != 1 || drops[0].GetType() != dropTypeItem || drops[0].GetId() != 60565 || drops[0].GetNumber() != 1 {
		t.Fatalf("award: %v %v", drops, err)
	}
	items, err := game.DB.ListItems(ctx, player.ID)
	if got := countOf(t, items, err, 60565, func(r db.ListItemsRow) (uint32, uint32) { return r.ItemID, r.Count }); got != 1 {
		t.Fatalf("item 60565: %d", got)
	}
	if s := state(t, game, player.ID, shrineActivity90); s.Data1 != 1 || s.Data2 != 7 {
		t.Fatalf("after the award %+v", s)
	}
	if !refused(apply(1, day(8))) {
		t.Fatal("award twice")
	}
}
