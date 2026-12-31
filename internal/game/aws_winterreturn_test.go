package game

import (
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestWinterReturnStopped(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	when := time.Date(2026, 12, 12, 12, 0, 0, 0, gamedata.Zone())
	for _, id := range []uint32{50680, 50681, 50682, 50683, 51692, 51693, 51694, 51702} {
		page, open, err := g.commanderActivity(ctx, p.ID, id, when)
		must(t, err)
		if open || page.ID != id || page.Time.Raw != `"stop"` {
			t.Fatalf("expected stopped page %d", id)
		}
		must(t, g.handleActivityOperation(client, ops(id, 1, 0, 0)))
	}
	for _, id := range []uint32{29080, 25697} {
		if _, err := g.DB.GetTask(ctx, db.GetTaskParams{CommanderID: p.ID, TaskID: id}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("closed page issued %d: %v", id, err)
		}
	}
	seedTaskListTasks(t, g, p.ID, []uint32{29080, 29081, 29087, 25697}, []uint32{29082})
	must(t, g.DB.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: p.ID, TaskID: 29080, Progress: 1}))
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: TaskSubDefeatBoss, Count: 5})
		return nil
	}))
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{29080, 29081, 29087}}))
	list, err := taskList(ctx, g.DB.Queries, p.ID)
	must(t, err)
	for _, task := range list.GetInfo() {
		if winterTaskPage(task.GetId()) != 0 {
			t.Fatalf("closed task on login: %d", task.GetId())
		}
	}
	if fixtureTask(t, g, p.ID, 29080).SubmitTime != 0 || fixtureTask(t, g, p.ID, 29081).Progress != 0 ||
		walletPT(t, g, p.ID, 69986) != 0 || mgItem(t, g, p.ID, 80403) != 0 {
		t.Fatal("closed page changed stored progress or rewards")
	}
}

func TestWinterReturnClaims(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	today := startOfDay(time.Now())
	page := openForTest(t, 50680)
	if len(winterTaskSchedule(page)) != 7 {
		t.Fatal("invalid return page")
	}
	start := func(day time.Time) {
		t.Helper()
		must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams{CommanderID: p.ID, ActivityID: 50680, Data1: uint32(day.Unix())}))
	}
	claim := func(id uint32) {
		t.Helper()
		must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}))
	}
	start(today)
	must(t, g.handleActivityOperation(client, ops(50680, 1, 0, 0)))
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		for _, sub := range []uint32{21, 182, 61, 30, 40, 71} {
			tx.event(TaskEvent{SubType: sub, Target: 10101, Count: 10})
		}
		return nil
	}))
	claim(29080)
	if fixtureTask(t, g, p.ID, 29080).SubmitTime != 0 || walletPT(t, g, p.ID, 69986) != 0 {
		t.Fatal("inactive coupon consumed a claim")
	}
	openForTest(t, 50681)
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{29081, 29080, 29080, 29087}}))
	claim(29080)
	if walletPT(t, g, p.ID, 69986) != 1 || fixtureTask(t, g, p.ID, 29087).Progress != 1 ||
		fixtureTask(t, g, p.ID, 29081).SubmitTime != 0 {
		t.Fatal("locked, duplicate or partial return claim")
	}
	for _, tc := range []struct {
		now  time.Time
		want bool
	}{{today.AddDate(0, 0, 1).Add(-time.Second), false}, {today.AddDate(0, 0, 1), true}} {
		ok, err := scheduledClaimAllowed(ctx, g.DB.Queries, p.ID, 29081, tc.now)
		must(t, err)
		if ok != tc.want {
			t.Fatalf("day boundary at %v: %t", tc.now, ok)
		}
	}
	start(today.AddDate(0, 0, -6))
	claim(29082)
	if fixtureTask(t, g, p.ID, 29082).SubmitTime != 0 {
		t.Fatal("prior day bypassed")
	}
	for id := uint32(29081); id <= 29086; id++ {
		claim(id)
		if row := fixtureTask(t, g, p.ID, id); row.SubmitTime == 0 || fixtureTask(t, g, p.ID, 29087).Progress != id-29079 {
			t.Fatalf("claim %d: %+v", id, row)
		}
	}
	claim(29087)
	if fixtureTask(t, g, p.ID, 29087).SubmitTime != 0 {
		t.Fatal("expired ticket consumed the extra reward")
	}
	openForTest(t, 50682)
	claim(29087)
	claim(29087)
	must(t, g.handleActivityOperation(client, ops(50680, 1, 0, 0)))
	list, err := taskList(ctx, g.DB.Queries, p.ID)
	must(t, err)
	var claimed []uint32
	for _, row := range list.GetInfo() {
		if winterTaskPage(row.GetId()) == 50680 && row.GetSubmitTime() != 0 {
			claimed = append(claimed, row.GetId())
		}
	}
	slices.Sort(claimed)
	if !slices.Equal(claimed, taskListDays(page)[0]) || mgItem(t, g, p.ID, 80403) != 1 ||
		mgItem(t, g, p.ID, 50005) != 2 || mgItem(t, g, p.ID, 16003) != 2 {
		t.Fatalf("relogin claims or rewards: %v", claimed)
	}
	parts := func(first uint32) uint32 {
		var total uint32
		for i := range uint32(5) {
			total += mgItem(t, g, p.ID, first+i*10)
		}
		return total
	}
	if parts(17002) != 30 || parts(17003) != 20 {
		t.Fatal("part rewards did not resolve into the bag")
	}
}

func TestWinterReturnLegacyAndRollback(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	seedTaskListTasks(t, g, p.ID, []uint32{29080, 29087}, []uint32{29081})
	must(t, g.DB.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: p.ID, TaskID: 29087, Progress: 7}))
	page := openForTest(t, 50680)
	openForTest(t, 50681)
	if _, ok, err := g.taskClaim(ctx, p.ID, 29087); err != nil || ok {
		t.Fatalf("stale final counter: %v %v", ok, err)
	}
	for range 2 {
		_, err := syncWinterReturn(ctx, g.DB.Queries, p.ID, time.Now())
		must(t, err)
	}
	if fixtureTask(t, g, p.ID, 29087).Progress != 1 || fixtureTask(t, g, p.ID, 29081).SubmitTime != 2 {
		t.Fatal("login did not reconcile legacy progress")
	}
	claim, ok, err := g.taskClaim(ctx, p.ID, 29080)
	must(t, err)
	if !ok || claim.task.Progress != 1 || claim.task.AcceptTime != 1 {
		t.Fatal("legacy login task missing")
	}
	bad := page
	bad.ConfigClient = []byte(`{"unlock_task":[[29080]],"extra_task":29087}`)
	activityConfigs[50680] = bad
	_, err = g.claimTasks(ctx, client, []taskClaimed{claim}, nil)
	activityConfigs[50680] = page
	if !refused(err) {
		t.Fatalf("changed schedule: %v", err)
	}
	must(t, g.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: p.ID, ItemID: 69986, Amount: ^uint32(0)}))
	awards, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil)
	if !refused(err) || len(awards) != 0 || fixtureTask(t, g, p.ID, 29080).SubmitTime != 0 ||
		walletPT(t, g, p.ID, 69986) != ^uint32(0) || fixtureTask(t, g, p.ID, 29087).Progress != 1 {
		t.Fatalf("coupon overflow left a partial claim: %v", err)
	}
}

func TestWinterReturnExchange(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	use := itemUses[80403].skin
	if len(use.skins) != 641 || use.item != 80402 || limitedItems[80403].Activity != 50682 || limitedItems[80402].Activity != 50683 {
		t.Fatal("wrong ticket links")
	}
	for _, id := range use.skins {
		if !storableDrop(dropTypeSkin, id) {
			t.Fatalf("unavailable skin %d", id)
		}
	}
	must(t, g.tx(ctx, client, func(tx *Tx) error { return tx.AddItem(80403, 2) }))
	redeem := func(id, skin uint32) {
		t.Helper()
		must(t, g.handleUseItem(client, &protobuf.CS_15002{Id: proto.Uint32(id), Count: proto.Uint32(1), Arg: []uint32{skin}}))
	}
	pick := use.skins[0]
	redeem(80403, pick)
	if mgItem(t, g, p.ID, 80403) != 2 || len(spOwned(t, g, p.ID)) != 0 {
		t.Fatal("stopped exchange spent a ticket")
	}
	openForTest(t, 50682)
	redeem(80403, 0)
	redeem(80403, 1)
	redeem(80403, pick)
	redeem(80403, pick)
	if expiry, ok := spOwned(t, g, p.ID)[pick]; !ok || expiry != 0 || mgItem(t, g, p.ID, 80403) != 1 {
		t.Fatal("selection or duplicate redemption")
	}
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		for _, id := range use.skins[1:] {
			if err := tx.SetSkin(ctx, db.SetSkinParams{CommanderID: p.ID, SkinID: id}); err != nil {
				return err
			}
		}
		return nil
	}))
	redeem(80403, 0)
	if mgItem(t, g, p.ID, 80403) != 1 || mgItem(t, g, p.ID, 80402) != 0 {
		t.Fatal("conversion issued a closed ticket")
	}
	openForTest(t, 50683)
	redeem(80403, 0)
	redeem(80403, 0)
	if mgItem(t, g, p.ID, 80403) != 0 || mgItem(t, g, p.ID, 80402) != 1 {
		t.Fatal("all-owned conversion must be exactly once")
	}
}

func TestWinterReturnLoginAndCoupon(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	openForTest(t, 51692)
	start := startOfDay(time.Now())
	for day := 0; day < 3; day++ {
		must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams{CommanderID: p.ID, ActivityID: 51692, Data1: uint32(start.AddDate(0, 0, -day).Unix())}))
		must(t, g.handleActivityOperation(client, ops(51692, 1, 0, 0)))
		id := uint32(25697 + day)
		if day < 2 {
			if _, err := g.DB.GetTask(ctx, db.GetTaskParams{CommanderID: p.ID, TaskID: id + 1}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("early login task after %d: %v", id, err)
			}
		}
		if id == 25698 {
			restore := hideMysteryPacks(t, 54051)
			must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}))
			if fixtureTask(t, g, p.ID, id).SubmitTime != 0 || mysteryInventory(t, g, p.ID, 54051) != 0 {
				t.Fatal("missing blueprint pool consumed the login reward")
			}
			restore()
		}
		for range 2 {
			must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}))
		}
		if row := fixtureTask(t, g, p.ID, id); row.Progress != 1 || row.SubmitTime == 0 {
			t.Fatalf("login reward %d: %+v", id, row)
		}
	}
	if mgItem(t, g, p.ID, 54051) != 0 || mysteryInventory(t, g, p.ID, 54051) != 1 {
		t.Fatal("winter login must pay one T3 blueprint once")
	}
	row := skinCouponOf2(t, 51693)
	if row.ItemID != 65563 || row.DiscountPrice != 300 || len(row.ShopList) != 300 ||
		!slices.Equal(row.ShopList, couponShops(t, 51694)) {
		t.Fatal("winter discount references")
	}
	openForTest(t, 51694)
	// No current sale is needed to check a previously counted purchase.
	must(t, g.tx(ctx, client, func(tx *Tx) error { return tx.recordCouponPurchase(row.ShopList[0], time.Now()) }))
	spBuy(g, client, 51694, 1)
	if state(t, g, p.ID, 51694).Data1 != 1 || walletPT(t, g, p.ID, 65563) != 0 {
		t.Fatal("inactive winter coupon consumed a purchase")
	}
	openForTest(t, 51693)
	for range 2 {
		spBuy(g, client, 51694, 1)
	}
	if s := state(t, g, p.ID, 51694); s.Data1 != 0 || s.Data2 != 1 || walletPT(t, g, p.ID, 65563) != 1 {
		t.Fatal("winter coupon balance")
	}
}

func TestWinterReturnCatchup(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	if drops := catchupClaim(t, g, p.ID, 43200); len(drops) != 0 {
		t.Fatalf("closed 51702: %v", drops)
	}
	page := openForTest(t, 51702)
	if item, limit, ok := blueprintCatchupOf(page); !ok || item != 42064 || limit != 30 || page.ConfigID != 39 {
		t.Fatal("wrong research target")
	}
	must(t, g.DB.SaveActivity(t.Context(), db.SaveActivityParams{CommanderID: p.ID, ActivityID: 51702, Data1: 29}))
	if drops := catchupClaim(t, g, p.ID, 43200); len(drops) != 1 || drops[0].GetId() != 42064 || drops[0].GetNumber() != 1 {
		t.Fatalf("remaining blueprint: %v", drops)
	}
	if drops := catchupClaim(t, g, p.ID, 43200); len(drops) != 0 || mgItem(t, g, p.ID, 42064) != 1 ||
		activityPTInfo(t, g, p, 51702).GetData1() != 30 {
		t.Fatal("catch-up cap or relogin balance")
	}
}
