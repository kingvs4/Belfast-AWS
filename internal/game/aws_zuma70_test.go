package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 70 (2026-12-10): 4990, the 6th anniversary ball-launching minigame
// (activityzuma.go).

const zumaActivity = uint32(4990)

type zumaFixture struct {
	g      *Game
	client *connection.Client
	player db.Commander
}

// newZumaFixture opens 4990 as it would be on its day-th day.
func newZumaFixture(t *testing.T, day int) zumaFixture {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	msStart(t, zumaActivity, day-1)
	return zumaFixture{g: g, client: &connection.Client{CommanderID: player.ID}, player: player}
}

// onDay moves the activity's start so that now is its day-th day.
func (f zumaFixture) onDay(t *testing.T, day int) {
	t.Helper()
	msStart(t, zumaActivity, day-1)
}

func (f zumaFixture) op(t *testing.T, cmd, arg1, arg2 uint32) {
	t.Helper()
	if err := f.g.handleActivityOperation(f.client, ops(zumaActivity, cmd, arg1, arg2)); err != nil {
		t.Fatal(err)
	}
}

func (f zumaFixture) pt(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.player.ID, zumaPTResource)
}
func (f zumaFixture) oil(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.player.ID, 2)
}
func (f zumaFixture) vitem(t *testing.T, id uint32) uint32 {
	t.Helper()
	return walletPT(t, f.g, f.player.ID, id)
}

func (f zumaFixture) item(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.ListItems(context.Background(), f.player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ItemID == id {
			return row.Count
		}
	}
	return 0
}

func (f zumaFixture) furniture(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.Queries.ListFurniture(context.Background(), f.player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.FurnitureID == id {
			return row.Count
		}
	}
	return 0
}

func (f zumaFixture) give(t *testing.T, kind, id, n uint32) {
	t.Helper()
	if _, _, err := f.g.commit(context.Background(), f.player.ID, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(kind, id, n)})
	}); err != nil {
		t.Fatal(err)
	}
}

func (f zumaFixture) info(t *testing.T) *protobuf.ACTIVITYINFO {
	t.Helper()
	return activityPTInfo(t, f.g, f.player, zumaActivity)
}

// allRounds plays the seven story rounds on the 7th day.
func (f zumaFixture) allRounds(t *testing.T) {
	t.Helper()
	f.onDay(t, 1)
	f.op(t, 1, zumaRoundStory, 1)
	f.onDay(t, 7)
	for round := uint32(2); round <= 7; round++ {
		f.op(t, 1, zumaRoundStory, round)
	}
	if got := f.info(t).GetData1(); got != 7 {
		t.Fatalf("data1 %d after the 7 rounds, want 7", got)
	}
}

func TestZumaSetupIsServed(t *testing.T) {
	fullManualFixture(t)
	setup, ok := zumaOf(activityConfigs[zumaActivity])
	if !ok {
		t.Fatal("4990 is not served")
	}
	if !slices.Equal(setup.rounds, []uint32{900599, 900600, 900601, 900602, 900603, 900604, 900605}) ||
		!slices.Equal(setup.tickets, []uint32{59488, 59489, 59490}) || setup.extra != 900610 || setup.invitation != 900608 || len(setup.steps) != 8 {
		t.Fatalf("setup %+v", setup)
	}
	// another type is not this activity
	if _, ok := zumaOf(activityConfigs[5691]); ok {
		t.Fatal("5691 is served as a zuma")
	}
}

// the wiki's seven days
func TestZumaStoryRoundsPayTheWikiTableOnePerDay(t *testing.T) {
	f := newZumaFixture(t, 1)
	oil := f.oil(t)
	// day 1: round 1 (樱花符 150, 未知教材T3, 温泉手牌)
	f.op(t, 1, zumaRoundStory, 2) // not the next round
	f.op(t, 1, zumaRoundStory, 0)
	if f.pt(t) != 0 || f.info(t).GetData1() != 0 {
		t.Fatalf("a wrong round paid: pt %d data1 %d", f.pt(t), f.info(t).GetData1())
	}
	f.op(t, 1, zumaRoundStory, 1)
	if f.pt(t) != 150 || f.vitem(t, zumaItemUnknownBook) != 1 || f.vitem(t, zumaItemHotSpringCard) != 1 || f.info(t).GetData1() != 1 {
		t.Fatalf("round 1: pt %d book %d card %d data1 %d", f.pt(t), f.vitem(t, zumaItemUnknownBook), f.vitem(t, zumaItemHotSpringCard), f.info(t).GetData1())
	}
	// one a day: the second waits for day 2, and playing round 1 again is not the next round
	f.op(t, 1, zumaRoundStory, 2)
	f.op(t, 1, zumaRoundStory, 1)
	if f.pt(t) != 150 || f.info(t).GetData1() != 1 {
		t.Fatalf("a second round on day 1: pt %d data1 %d", f.pt(t), f.info(t).GetData1())
	}
	// day 7: rounds 2..7 can all be taken (the client's clock says so), in order
	f.onDay(t, 7)
	f.op(t, 1, zumaRoundStory, 3) // skipping round 2
	f.op(t, 1, zumaRoundStory, 1) // round 1 again, its prize is not for a second time
	if f.info(t).GetData1() != 1 || f.pt(t) != 150 {
		t.Fatalf("a wrong round went through: data1 %d, pt %d", f.info(t).GetData1(), f.pt(t))
	}
	for round := uint32(2); round <= 7; round++ {
		f.op(t, 1, zumaRoundStory, round)
	}
	if got := f.info(t).GetData1(); got != 7 {
		t.Fatalf("data1 %d, want 7", got)
	}
	if got := f.pt(t); got != 7*150 {
		t.Fatalf("樱花符 %d, want %d", got, 7*150)
	}
	checks := []struct {
		what      string
		got, want uint32
	}{
		{"海军咖喱 (9.15)", f.item(t, zumaItemCurry), 5},
		{"石油 (9.16)", f.oil(t) - oil, 300},
		{"科技箱T4 (9.17)", mysteryInventory(t, f.g, f.player.ID, zumaItemUnknownTech), 1},
		{"喵箱SSR型 (9.18)", f.item(t, zumaItemMeowSSR), 1},
		{"未知改造图纸T3 (9.19)", mysteryInventory(t, f.g, f.player.ID, zumaItemUnknownDesign), 1},
		{"科技箱占位", f.vitem(t, zumaItemUnknownTech), 0},
		{"图纸占位", f.vitem(t, zumaItemUnknownDesign), 0},
		{"温泉青行灯 (9.20)", f.furniture(t, zumaFurnitureLantern), 1},
		{"温泉手牌 (9.14 9.16 9.18 9.20)", f.vitem(t, zumaItemHotSpringCard), 4},
		{"未知教材T3 (9.14 only)", f.vitem(t, zumaItemUnknownBook), 1},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", c.what, c.got, c.want)
		}
	}
	// all seven done and no new day: nothing more today
	f.op(t, 1, zumaRoundStory, 1)
	f.op(t, 1, zumaRoundStory, 8)
	if f.pt(t) != 7*150 || f.info(t).GetData1() != 7 {
		t.Fatalf("a round on a day with none left: pt %d data1 %d", f.pt(t), f.info(t).GetData1())
	}
	// the next day: one more play, 150 PT, once
	f.onDay(t, 8)
	f.op(t, 1, zumaRoundStory, 1)
	if f.pt(t) != 8*150 || f.info(t).GetData1() != 8 || f.vitem(t, zumaItemUnknownBook) != 1 {
		t.Fatalf("the daily play after the 7: pt %d data1 %d book %d", f.pt(t), f.info(t).GetData1(), f.vitem(t, zumaItemUnknownBook))
	}
	f.op(t, 1, zumaRoundStory, 1)
	if f.pt(t) != 8*150 {
		t.Fatalf("two daily plays on one day: pt %d", f.pt(t))
	}
}

func TestZumaEndlessPaysEachStepOnce(t *testing.T) {
	f := newZumaFixture(t, 1)
	// not before the 7 rounds
	f.op(t, 1, zumaRoundEndless, 1200)
	if f.pt(t) != 0 || f.info(t).GetData2() != 0 {
		t.Fatalf("endless before the rounds: pt %d data2 %d", f.pt(t), f.info(t).GetData2())
	}
	f.allRounds(t)
	base := f.pt(t)
	f.op(t, 1, zumaRoundEndless, 900) // no step
	if f.pt(t) != base || f.info(t).GetData2() != 0 {
		t.Fatalf("a score under the first step paid: %d", f.pt(t)-base)
	}
	f.op(t, 1, zumaRoundEndless, 1200)
	if f.pt(t) != base+150 || f.info(t).GetData2() != 1200 {
		t.Fatalf("1000: %d, data2 %d", f.pt(t)-base, f.info(t).GetData2())
	}
	f.op(t, 1, zumaRoundEndless, 1200) // the same score again
	f.op(t, 1, zumaRoundEndless, 1000)
	if f.pt(t) != base+150 {
		t.Fatalf("a step paid twice: %d", f.pt(t)-base)
	}
	f.op(t, 1, zumaRoundEndless, 3600) // 1500 2000 3000 (the page: 150 each)
	if f.pt(t) != base+150+3*150 || f.info(t).GetData2() != 3600 {
		t.Fatalf("1500-3000: %d, data2 %d", f.pt(t)-base, f.info(t).GetData2())
	}
	f.op(t, 1, zumaRoundEndless, 99999) // 4000 5000 6000 7000 (200 each)
	if f.pt(t) != base+150+3*150+4*200 {
		t.Fatalf("4000-7000: %d, want %d", f.pt(t)-base, 150+3*150+4*200)
	}
	f.op(t, 1, zumaRoundEndless, 99999)
	if f.pt(t) != base+150+3*150+4*200 {
		t.Fatalf("the top steps paid twice")
	}
}

func TestZumaExtraStageNeedsItsTicketAndPaysOnce(t *testing.T) {
	f := newZumaFixture(t, 1)
	f.op(t, 1, zumaRoundExtra, 1) // no ticket
	if f.pt(t) != 0 || len(f.info(t).GetData1List()) != 0 {
		t.Fatal("an extra stage with no ticket paid")
	}
	f.give(t, dropTypeItem, 59489, 1) // the second character's ticket
	f.op(t, 1, zumaRoundExtra, 1)     // the first one's is not held
	f.op(t, 1, zumaRoundExtra, 0)
	f.op(t, 1, zumaRoundExtra, 4)
	if f.pt(t) != 0 {
		t.Fatal("an extra stage with another's ticket paid")
	}
	f.op(t, 1, zumaRoundExtra, 2)
	if f.pt(t) != 100 || f.item(t, zumaItemSkinBox) != 1 || !slices.Equal(f.info(t).GetData1List(), []uint32{2}) {
		t.Fatalf("extra stage 2: pt %d box %d data1_list %v", f.pt(t), f.item(t, zumaItemSkinBox), f.info(t).GetData1List())
	}
	if f.item(t, 59489) != 1 {
		t.Fatalf("the ticket was spent (the client only asks it is held): %d", f.item(t, 59489))
	}
	f.op(t, 1, zumaRoundExtra, 2) // once
	if f.pt(t) != 100 || f.item(t, zumaItemSkinBox) != 1 {
		t.Fatal("an extra stage paid twice")
	}
}

func TestZumaInvitationAfterTheSevenRoundsOnce(t *testing.T) {
	f := newZumaFixture(t, 1)
	f.op(t, 2, 0, 0)
	if f.item(t, zumaItemInvitation) != 0 || f.info(t).GetData3() != 0 {
		t.Fatal("the invitation was given before the rounds")
	}
	f.allRounds(t)
	f.op(t, 2, 0, 0)
	if f.item(t, zumaItemInvitation) != 1 || f.info(t).GetData3() != 1 {
		t.Fatalf("invitation %d data3 %d", f.item(t, zumaItemInvitation), f.info(t).GetData3())
	}
	f.op(t, 2, 0, 0)
	if f.item(t, zumaItemInvitation) != 1 {
		t.Fatal("the invitation was given twice")
	}
}

// a closed activity and unknown commands pay nothing
func TestZumaClosedAndUnknownRequestsAreRefused(t *testing.T) {
	f := newZumaFixture(t, 1)
	f.op(t, 1, 4, 1)
	f.op(t, 3, 1, 1)
	if f.pt(t) != 0 || f.info(t).GetData1() != 0 {
		t.Fatal("an unknown request paid")
	}
	original := activityConfigs[zumaActivity]
	closed := original
	closed.Time.Always = false
	closed.Time.Start, closed.Time.End = original.Time.Start.AddDate(-1, 0, 0), original.Time.Start.AddDate(-1, 0, 1)
	activityConfigs[zumaActivity] = closed
	f.op(t, 1, zumaRoundStory, 1)
	activityConfigs[zumaActivity] = original
	if f.pt(t) != 0 {
		t.Fatal("a closed activity paid")
	}
}
