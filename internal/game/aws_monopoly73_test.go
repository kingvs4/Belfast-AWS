package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 73 (2026-12-10): the racing boards (type 51 version 4): 5460, 51111.

const (
	monoActivity = uint32(5460)
	monoShip     = uint32(90402)
	monoShip2    = uint32(40809)
)

type monoFixture struct {
	g      *Game
	client *connection.Client
	player db.Commander
}

func newMonoFixture(t *testing.T) monoFixture {
	t.Helper()
	g, p, _ := fullManualFixture(t)
	msStart(t, monoActivity, 0) // its first day: 3 throws
	return monoFixture{g: g, client: &connection.Client{CommanderID: p.ID}, player: p}
}

func (f monoFixture) op(t *testing.T, cmd, arg1 uint32) {
	t.Helper()
	if err := f.g.handleActivityOperation(f.client, ops(monoActivity, cmd, arg1, 0)); err != nil {
		t.Fatal(err)
	}
}

func (f monoFixture) state(t *testing.T) db.CommanderActivity {
	t.Helper()
	return monopolyState(activityConfigs[monoActivity], state(t, f.g, f.player.ID, monoActivity), time.Now())
}

// set changes the stored row (a position, a pending event...)
func (f monoFixture) set(t *testing.T, change func(*db.CommanderActivity)) {
	t.Helper()
	st := f.state(t)
	st.CommanderID, st.ActivityID = f.player.ID, monoActivity
	change(&st)
	if _, _, err := f.g.commit(context.Background(), f.player.ID, func(tx *Tx) error {
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(st))
	}); err != nil {
		t.Fatal(err)
	}
}

func (f monoFixture) item(t *testing.T, id uint32) uint32 {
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

func monoOffsetOf(setup monopolySetup, icon string, event uint32) bool {
	for _, choice := range monopolyIconEvents[icon] {
		if setup.base+choice[0] == event {
			return true
		}
	}
	return false
}

func TestMonopolyBoardsAreServed(t *testing.T) {
	fullManualFixture(t)
	for id, want := range map[uint32][2]uint32{5460: {32, 600}, 51111: {11, 700}} {
		setup, ok := monopolyOf(activityConfigs[id])
		if !ok || len(setup.cells) != int(want[0]) || setup.base != want[1] || setup.cells[0].Type != 1 {
			t.Fatalf("%d: served %v, %d cells, base %d", id, ok, len(setup.cells), setup.base)
		}
	}
	if _, ok := monopolyOf(activityConfigs[4933]); ok {
		t.Fatal("4933 (version 1, no event texts) is served")
	}
	if !slices.Equal(monopolyLapLaps, []uint32{3, 6, 9}) {
		t.Fatalf("lap thresholds %v", monopolyLapLaps)
	}
	// the drops: the story texts' amounts; the designs are drawn into real items
	setup, _ := monopolyOf(activityConfigs[monoActivity])
	for offset := uint32(1); offset <= 22; offset++ {
		drops := setup.drops(setup.base + offset)
		total := uint32(0)
		for _, drop := range drops {
			if !storableDrop(drop.GetType(), drop.GetId()) {
				t.Fatalf("event %d pays an unstorable %v", setup.base+offset, drop)
			}
			total += drop.GetNumber()
		}
		if total != monopolyEventDrops[offset].number {
			t.Fatalf("event %d pays %d in all, want %d", setup.base+offset, total, monopolyEventDrops[offset].number)
		}
	}
	if len(setup.drops(setup.base+23)) != 0 || monopolyEvents[setup.base+23].forward() != 1 || monopolyEvents[setup.base+25].forward() != 3 {
		t.Fatal("the go-forward events")
	}
}

func TestMonopolyInfoIsWhatThePageReads(t *testing.T) {
	f := newMonoFixture(t)
	info := activityPTInfo(t, f.g, f.player, monoActivity)
	if len(info.GetData1List()) != 6 || info.GetData1List()[2] != 1 || len(info.GetData2List()) != 3 || info.GetData1() == 0 || info.StrData1 != nil {
		t.Fatalf("info data1 %d data1_list %v data2_list %v", info.GetData1(), info.GetData1List(), info.GetData2List())
	}
}

func TestMonopolyPickThrowMoveTrigger(t *testing.T) {
	f := newMonoFixture(t)
	setup, _ := monopolyOf(activityConfigs[monoActivity])
	f.op(t, monopolyCmdPick, 12345) // not a ship of the board
	if f.state(t).Data1List[3] != 0 {
		t.Fatal("a foreign ship was picked")
	}
	f.op(t, monopolyCmdPick, monoShip)
	st := f.state(t)
	if st.Data1List[3] != monoShip || !slices.Equal(monopolyListsOf(st).Ships, []uint32{monoShip}) {
		t.Fatalf("after the pick: %v %+v", st.Data1List, monopolyListsOf(st))
	}
	f.op(t, monopolyCmdPick, monoShip2) // a ship is already picked
	if f.state(t).Data1List[3] != monoShip {
		t.Fatal("picked twice in a lap")
	}
	f.op(t, monopolyCmdMove, 0) // nothing thrown
	f.op(t, monopolyCmdTrigger, 0)
	if st := f.state(t); st.Data2 != 0 || st.Data3 != 0 {
		t.Fatalf("moved before a throw: %+v", st)
	}
	f.op(t, monopolyCmdThrow, 0)
	dice := f.state(t).Data3
	if dice < 1 || dice > 6 || f.state(t).Data1List[1] != 1 {
		t.Fatalf("dice %d, used %d", dice, f.state(t).Data1List[1])
	}
	f.op(t, monopolyCmdThrow, 0) // steps still to move
	if f.state(t).Data1List[1] != 1 {
		t.Fatal("threw again with steps to move")
	}
	f.op(t, monopolyCmdMove, 0)
	st = f.state(t)
	if st.Data2 != 1+dice || st.Data3 != 0 || st.Data4 == 0 || !monoOffsetOf(setup, setup.cells[st.Data2-1].Icon, st.Data4) {
		t.Fatalf("after moving %d: pos %d steps %d event %d", dice, st.Data2, st.Data3, st.Data4)
	}
	// trigger until nothing is pending (a go-forward event moves on)
	for i := 0; i < 10 && f.state(t).Data4 != 0; i++ {
		f.op(t, monopolyCmdTrigger, 0)
	}
	if st := f.state(t); st.Data4 != 0 || st.Data3 != 0 {
		t.Fatalf("still pending: %+v", st)
	}
	f.op(t, monopolyCmdTrigger, 0) // nothing to trigger: refused, nothing changes
	// the day's throws: 3
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[1] = 3 })
	f.op(t, monopolyCmdThrow, 0)
	if f.state(t).Data3 != 0 {
		t.Fatal("a fourth throw on the first day")
	}
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[0] = 1 }) // an extra throw
	f.op(t, monopolyCmdThrow, 0)
	if f.state(t).Data3 == 0 {
		t.Fatal("the extra throw was refused")
	}
}

func TestMonopolyEventRewardsAndGoForward(t *testing.T) {
	f := newMonoFixture(t)
	setup, _ := monopolyOf(activityConfigs[monoActivity])
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[3], st.Data2, st.Data4 = monoShip, 5, setup.base+22 })
	f.op(t, monopolyCmdTrigger, 0)
	if f.item(t, itemMeowBoxSSR) != 1 || f.state(t).Data4 != 0 || f.state(t).Data2 != 5 {
		t.Fatalf("SSR box %d, state %+v", f.item(t, itemMeowBoxSSR), f.state(t))
	}
	gold := resourceAmount(t, f.g, f.player.ID, ResourceGold)
	f.set(t, func(st *db.CommanderActivity) { st.Data4 = setup.base + 2 })
	f.op(t, monopolyCmdTrigger, 0)
	if got := resourceAmount(t, f.g, f.player.ID, ResourceGold); got != gold+1000 {
		t.Fatalf("物资 %d, want %d", got, gold+1000)
	}
	// go forward 2: from 5 to 7, and 7's event is drawn
	f.set(t, func(st *db.CommanderActivity) { st.Data4 = setup.base + 24 })
	f.op(t, monopolyCmdTrigger, 0)
	st := f.state(t)
	if st.Data2 != 7 || st.Data3 != 0 || !monoOffsetOf(setup, setup.cells[6].Icon, st.Data4) {
		t.Fatalf("after going forward 2: %+v", st)
	}
}

func TestMonopolyLapStopsAtStartAndAsksForAShip(t *testing.T) {
	f := newMonoFixture(t)
	setup, _ := monopolyOf(activityConfigs[monoActivity])
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[3], st.Data2, st.Data3 = monoShip, 31, 3 })
	f.op(t, monopolyCmdMove, 0)
	st := f.state(t)
	if st.Data2 != 1 || st.Data3 != 1 || st.Data4 != 0 || st.Data1List[2] != 2 || st.Data1List[3] != 0 {
		t.Fatalf("after lapping: %+v", st)
	}
	f.op(t, monopolyCmdMove, 0) // no ship: refused
	if f.state(t).Data2 != 1 {
		t.Fatal("moved on with no ship")
	}
	f.op(t, monopolyCmdPick, monoShip2)
	f.op(t, monopolyCmdMove, 0)
	st = f.state(t)
	if st.Data2 != 2 || st.Data3 != 0 || !monoOffsetOf(setup, setup.cells[1].Icon, st.Data4) {
		t.Fatalf("after the last step: %+v", st)
	}
	if !slices.Equal(monopolyListsOf(st).Ships, []uint32{monoShip2}) {
		t.Fatalf("ships picked %v", monopolyListsOf(st).Ships)
	}
}

func TestMonopolyLapRewards(t *testing.T) {
	f := newMonoFixture(t)
	gold := resourceAmount(t, f.g, f.player.ID, ResourceGold)
	f.op(t, monopolyCmdLapAward, 1)                                  // no lap done
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[2] = 3 }) // 2 laps
	f.op(t, monopolyCmdLapAward, 1)
	if resourceAmount(t, f.g, f.player.ID, ResourceGold) != gold || f.state(t).Data1List[5] != 0 {
		t.Fatal("a lap reward before 3 laps")
	}
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[2] = 4 }) // 3 laps
	f.op(t, monopolyCmdLapAward, 2)                                  // not the next one
	f.op(t, monopolyCmdLapAward, 1)
	if resourceAmount(t, f.g, f.player.ID, ResourceGold) != gold+2000 || f.state(t).Data1List[5] != 1 {
		t.Fatalf("lap reward 1: gold %d", resourceAmount(t, f.g, f.player.ID, ResourceGold)-gold)
	}
	f.op(t, monopolyCmdLapAward, 1) // twice
	f.op(t, monopolyCmdLapAward, 2) // 6 laps needed
	if resourceAmount(t, f.g, f.player.ID, ResourceGold) != gold+2000 || f.state(t).Data1List[5] != 1 {
		t.Fatal("a lap reward twice or too early")
	}
	oil := resourceAmount(t, f.g, f.player.ID, ResourceOil)
	f.set(t, func(st *db.CommanderActivity) { st.Data1List[2] = 7 })
	f.op(t, monopolyCmdLapAward, 2)
	if resourceAmount(t, f.g, f.player.ID, ResourceOil) != oil+200 || f.state(t).Data1List[5] != 2 {
		t.Fatal("lap reward 2")
	}
}

func TestMonopolyAutoAndDialogue(t *testing.T) {
	f := newMonoFixture(t)
	f.op(t, monopolyCmdAuto, 1)
	f.op(t, monopolyCmdDialogue, 104)
	f.op(t, monopolyCmdDialogue, 104)
	st := f.state(t)
	if st.Data1List[4] != 1 || !slices.Equal(monopolyListsOf(st).Read, []uint32{104}) {
		t.Fatalf("auto %d read %v", st.Data1List[4], monopolyListsOf(st).Read)
	}
	if info := activityPTInfo(t, f.g, f.player, monoActivity); !slices.Equal(info.GetData4List(), []uint32{104}) {
		t.Fatalf("data4_list %v", info.GetData4List())
	}
	f.op(t, 5, 0) // the old boards' last step: not this board's
	f.op(t, 4, 0)
}
