package game

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 123 (2026-12-12): the commissions through their handlers
// (commissions_run.go; before this no test called CS_13003 / 13005 / 13009,
// and CS_13007 only for an activity commission): start, finish, give up and
// flush. The replies stay in the client's unexported buffers; what is checked
// is what is stored, a refusal rolling everything back. Commission 10101
// (type 2, urgent: 3 ships, one at level 5, ship types 1 2 5 8 20 21, 5 oil,
// 1800 seconds, 90 exp, offered 7200 seconds; drop_display 59000 x 90, the
// ship exp shown, 59001 gold 50~80, 59006 dorm money 1~2), 10102 / 10103 / 10104 (type 2), the daily-slot
// 201 (type 1, from level 15) and the activity 50001 (type 0) are the data's; a level 1
// commander has 2 teams (user_level max_collection).

const (
	cmMain     = 10101
	cmOther    = 10102
	cmThird    = 10103
	cmFourth   = 10104
	cmDaily    = 201 // type 1 (a daily-slot one) from level 15: never drawn for the level 1 commander
	cmActivity = 50001
)

func cmStart(t *testing.T, g *Game, client *connection.Client, id uint32, ships ...uint32) {
	t.Helper()
	must(t, g.handleStartCommission(client, &protobuf.CS_13003{Id: proto.Uint32(id), ShipIdList: ships}))
}

func cmFinish(t *testing.T, g *Game, client *connection.Client, id uint32) {
	t.Helper()
	must(t, g.handleFinishCommission(client, &protobuf.CS_13005{Id: proto.Uint32(id)}))
}

func cmGiveUp(t *testing.T, g *Game, client *connection.Client, id uint32) {
	t.Helper()
	must(t, g.handleGiveUpCommission(client, &protobuf.CS_13007{Id: proto.Uint32(id)}))
}

func cmFlush(t *testing.T, g *Game, client *connection.Client) {
	t.Helper()
	must(t, g.handleFlushCommissions(client, &protobuf.CS_13009{}))
}

// cmRow is the commander's stored commission, false without one.
func cmRow(t *testing.T, g *Game, commander, id uint32) (db.CommanderCommission, bool) {
	t.Helper()
	row, err := g.DB.GetCommission(context.Background(), db.GetCommissionParams{CommanderID: commander, CollectionID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

// cmShips are the ships stored on commission id, in order.
func cmShips(t *testing.T, g *Game, commander, id uint32) []uint32 {
	t.Helper()
	rows, err := g.DB.ListCommissionShips(context.Background(), commander)
	must(t, err)
	var ships []uint32
	for _, row := range rows {
		if row.CollectionID == id {
			ships = append(ships, row.ShipID)
		}
	}
	return ships
}

// cmOffer stores commission id offered (finish time 0) until over (0 no limit).
func cmOffer(t *testing.T, g *Game, commander, id, over uint32) {
	t.Helper()
	must(t, g.DB.OfferCommission(context.Background(), db.OfferCommissionParams{CommanderID: commander, CollectionID: id, OverTime: over}))
}

func cmSetFinish(t *testing.T, g *Game, commander, id, finish uint32) {
	t.Helper()
	manualSQL(t, g, "UPDATE commander_commissions SET finish_time = ? WHERE commander_id = ? AND collection_id = ?", finish, commander, id)
}

// cmTemplate is the first ownable ship (by id) whose type commission id
// takes, or doesn't take.
func cmTemplate(t *testing.T, id uint32, takes bool) uint32 {
	t.Helper()
	config := commissionConfigs[id]
	for _, template := range slices.Sorted(maps.Keys(ownableShips)) {
		if ship, ok := ownableShip(template); ok && slices.Contains(config.ShipType, ship.Type) == takes {
			return template
		}
	}
	t.Fatalf("no ship for commission %d (takes %v)", id, takes)
	return 0
}

func cmShip(t *testing.T, g *Game, commander, id uint32) db.Ship {
	t.Helper()
	ship, err := g.DB.GetShip(context.Background(), db.GetShipParams{ID: id, CommanderID: commander})
	must(t, err)
	return ship
}

func cmFixture(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	for id, want := range map[uint32]uint32{cmMain: 2, cmOther: 2, cmThird: 2, cmFourth: 2, cmDaily: commissionTypeExtra, cmActivity: commissionTypeActivity} {
		if config, ok := commissionConfigs[id]; !ok || config.Type != want {
			t.Fatalf("commission %d: %v type %d, want %d", id, ok, config.Type, want)
		}
	}
	if c := commissionConfigs[cmMain]; c.ShipNum != 3 || c.ShipLv != 5 || c.Oil != 5 || c.CollectTime != 1800 || c.Exp != 90 || c.Time != 7200 ||
		!slices.Equal(c.ShipType, []uint32{1, 2, 5, 8, 20, 21}) {
		t.Fatalf("commission %d: %+v", cmMain, c)
	}
	if lv := commissionConfigs[cmDaily].Lv; lv <= 1 {
		t.Fatalf("commission %d offered from level %d: the new day could draw it again", cmDaily, lv)
	}
	if teams := commanderLevels[player.Level].MaxCollection; player.Level != 1 || teams != 2 {
		t.Fatalf("commander level %d, %d teams", player.Level, teams)
	}
	return g, &connection.Client{CommanderID: player.ID}
}

func TestCommissionStartHandler(t *testing.T) {
	g, client := cmFixture(t)
	id := client.CommanderID
	now := uint32(time.Now().Unix())
	template := cmTemplate(t, cmMain, true)
	a, b, c, d, e := ll79Ship(t, g, id, template), ll79Ship(t, g, id, template), ll79Ship(t, g, id, template), ll79Ship(t, g, id, template), ll79Ship(t, g, id, template)
	wrongType := ll79Ship(t, g, id, cmTemplate(t, cmMain, false))
	manualSQL(t, g, "UPDATE ships SET level = 5 WHERE id = ?", a)
	setOil(t, g, id, 100)
	notStarted := func(step string) {
		t.Helper()
		if row, ok := cmRow(t, g, id, cmMain); !ok || row.FinishTime != 0 || len(cmShips(t, g, id, cmMain)) != 0 || voteResource(t, g, id, ResourceOil) != 100 {
			t.Fatalf("%s: row %v %+v, ships %v, oil %d", step, ok, row, cmShips(t, g, id, cmMain), voteResource(t, g, id, ResourceOil))
		}
	}

	// not offered, unknown: refused, nothing stored
	cmStart(t, g, client, cmMain, a, b, c)
	cmStart(t, g, client, 999999, a, b, c)
	if row, ok := cmRow(t, g, id, cmMain); ok {
		t.Fatalf("started a commission never offered: %+v", row)
	}

	// offered but expired: refused
	cmOffer(t, g, id, cmMain, now-10)
	cmStart(t, g, client, cmMain, a, b, c)
	if row, _ := cmRow(t, g, id, cmMain); row.FinishTime != 0 {
		t.Fatalf("started an expired commission: %+v", row)
	}
	manualSQL(t, g, "UPDATE commander_commissions SET over_time = ? WHERE commander_id = ? AND collection_id = ?", now+7200, id, cmMain)

	// another one running with ship e (one team of 2 busy)
	cmOffer(t, g, id, cmOther, 0)
	cmSetFinish(t, g, id, cmOther, now+600)
	must(t, g.DB.AddCommissionShip(context.Background(), db.AddCommissionShipParams{CommanderID: id, CollectionID: cmOther, Pos: 0, ShipID: e}))

	for _, refused := range []struct {
		step  string
		ships []uint32
	}{
		{"too few ships", []uint32{a, b}},
		{"too many ships", []uint32{a, b, c, d, e, wrongType, 999}},
		{"a ship twice", []uint32{a, b, b}},
		{"a ship on another commission", []uint32{a, b, e}},
		{"a ship not the commander's", []uint32{a, b, 999999}},
		{"a ship of another type", []uint32{a, b, wrongType}},
		{"none at ship_lv", []uint32{b, c, d}},
	} {
		cmStart(t, g, client, cmMain, refused.ships...)
		notStarted(refused.step)
	}

	// both teams busy: refused
	cmOffer(t, g, id, cmThird, 0)
	cmSetFinish(t, g, id, cmThird, now+600)
	cmStart(t, g, client, cmMain, a, b, c)
	notStarted("no team free")
	must(t, g.DB.DeleteCommission(context.Background(), db.DeleteCommissionParams{CommanderID: id, CollectionID: cmThird}))
	// an activity commission running takes no team
	cmOffer(t, g, id, cmActivity, 0)
	cmSetFinish(t, g, id, cmActivity, now+600)

	// not enough oil: refused, rolled back
	setOil(t, g, id, 4)
	cmStart(t, g, client, cmMain, a, b, c)
	if row, _ := cmRow(t, g, id, cmMain); row.FinishTime != 0 || len(cmShips(t, g, id, cmMain)) != 0 || voteResource(t, g, id, ResourceOil) != 4 {
		t.Fatalf("not enough oil: %+v, ships %v, oil %d", row, cmShips(t, g, id, cmMain), voteResource(t, g, id, ResourceOil))
	}
	setOil(t, g, id, 100)

	// started: finish time now + collect_time, the ships stored in order,
	// the oil spent
	before := uint32(time.Now().Unix())
	cmStart(t, g, client, cmMain, b, a, c)
	after := uint32(time.Now().Unix())
	row, _ := cmRow(t, g, id, cmMain)
	if row.FinishTime < before+1800 || row.FinishTime > after+1800 {
		t.Fatalf("started: finish time %d, want %d..%d", row.FinishTime, before+1800, after+1800)
	}
	if ships := cmShips(t, g, id, cmMain); !slices.Equal(ships, []uint32{b, a, c}) {
		t.Fatalf("started: ships %v", ships)
	}
	if oil := voteResource(t, g, id, ResourceOil); oil != 95 {
		t.Fatalf("started: oil %d, want 95", oil)
	}
	// running: not again, even with other ships at level and a team free
	must(t, g.DB.DeleteCommission(context.Background(), db.DeleteCommissionParams{CommanderID: id, CollectionID: cmOther}))
	must(t, g.DB.DeleteCommissionShips(context.Background(), db.DeleteCommissionShipsParams{CommanderID: id, CollectionID: cmOther}))
	f := ll79Ship(t, g, id, template)
	manualSQL(t, g, "UPDATE ships SET level = 5 WHERE id = ?", f)
	cmStart(t, g, client, cmMain, d, e, f)
	if again, _ := cmRow(t, g, id, cmMain); again != row || !slices.Equal(cmShips(t, g, id, cmMain), []uint32{b, a, c}) || voteResource(t, g, id, ResourceOil) != 95 {
		t.Fatalf("started twice: %+v, ships %v, oil %d", again, cmShips(t, g, id, cmMain), voteResource(t, g, id, ResourceOil))
	}
}

func TestCommissionFinishAndGiveUpHandlers(t *testing.T) {
	g, client := cmFixture(t)
	id := client.CommanderID
	now := uint32(time.Now().Unix())
	template := cmTemplate(t, cmMain, true)
	a, b, c, e := ll79Ship(t, g, id, template), ll79Ship(t, g, id, template), ll79Ship(t, g, id, template), ll79Ship(t, g, id, template)
	manualSQL(t, g, "UPDATE ships SET level = 5 WHERE id = ?", a)
	setOil(t, g, id, 100)
	cmOffer(t, g, id, cmMain, now+7200)
	cmStart(t, g, client, cmMain, a, b, c)
	cmOffer(t, g, id, cmOther, 0)
	cmSetFinish(t, g, id, cmOther, now+600)
	must(t, g.DB.AddCommissionShip(context.Background(), db.AddCommissionShipParams{CommanderID: id, CollectionID: cmOther, Pos: 0, ShipID: e}))
	grown := func(ship db.Ship) uint64 { return uint64(ship.Level)<<32 | uint64(ship.Exp) }
	before := map[uint32]uint64{}
	for _, ship := range []uint32{a, b, c, e} {
		before[ship] = grown(cmShip(t, g, id, ship))
	}

	// drop_display: 59000 (ship exp) is the reply's exp, not a drop; 59001
	// and 59006 are the gold and dorm money resources (player_resource itemid)
	gold := func() uint32 { return voteResource(t, g, id, ResourceGold) }
	dorm := func() uint32 { return voteResource(t, g, id, ResourceDormMoney) }
	gold0, dorm0 := gold(), dorm()

	// not finished yet, unknown, an activity one, never offered: refused
	cmFinish(t, g, client, cmMain)
	cmFinish(t, g, client, 999999)
	cmFinish(t, g, client, cmActivity)
	cmFinish(t, g, client, cmFourth)
	if row, ok := cmRow(t, g, id, cmMain); !ok || row.FinishTime == 0 || len(cmShips(t, g, id, cmMain)) != 3 || gold() != gold0 || dorm() != dorm0 {
		t.Fatalf("refused finishes: %v %+v, ships %v, gold %d dorm %d, before %d %d", ok, row, cmShips(t, g, id, cmMain), gold(), dorm(), gold0, dorm0)
	}

	// finish time passed: finished, the commission and its ships dropped,
	// its fixed drop given, its ships trained; the other one untouched
	cmSetFinish(t, g, id, cmMain, now-1)
	cmFinish(t, g, client, cmMain)
	if row, ok := cmRow(t, g, id, cmMain); ok || len(cmShips(t, g, id, cmMain)) != 0 {
		t.Fatalf("finished: row %v %+v, ships %v", ok, row, cmShips(t, g, id, cmMain))
	}
	gold1, dorm1 := gold(), dorm()
	if gold1 < gold0+50 || gold1 > gold0+80 || dorm1 < dorm0+1 || dorm1 > dorm0+2 {
		t.Fatalf("finished: gold %d dorm %d, before %d %d, want +50~80 and +1~2", gold1, dorm1, gold0, dorm0)
	}
	for _, ship := range []uint32{a, b, c} {
		if got := grown(cmShip(t, g, id, ship)); got <= before[ship] {
			t.Fatalf("finished: ship %d level/exp %x, before %x", ship, got, before[ship])
		}
	}
	if got := grown(cmShip(t, g, id, e)); got != before[e] {
		t.Fatalf("finished: ship %d of the other commission trained", e)
	}
	if row, ok := cmRow(t, g, id, cmOther); !ok || row.FinishTime != now+600 || !slices.Equal(cmShips(t, g, id, cmOther), []uint32{e}) {
		t.Fatalf("finished: the other commission %v %+v, ships %v", ok, row, cmShips(t, g, id, cmOther))
	}
	// gone: not again
	cmFinish(t, g, client, cmMain)
	if gold() != gold1 || dorm() != dorm1 {
		t.Fatalf("finished twice: gold %d dorm %d, want %d %d", gold(), dorm(), gold1, dorm1)
	}

	// give up a running one: offered again, its ships freed
	cmGiveUp(t, g, client, cmOther)
	if row, ok := cmRow(t, g, id, cmOther); !ok || row.FinishTime != 0 || len(cmShips(t, g, id, cmOther)) != 0 {
		t.Fatalf("given up: %v %+v, ships %v", ok, row, cmShips(t, g, id, cmOther))
	}
	// not running, never offered: refused
	cmGiveUp(t, g, client, cmOther)
	cmGiveUp(t, g, client, cmFourth)
	if row, ok := cmRow(t, g, id, cmOther); !ok || row.FinishTime != 0 {
		t.Fatalf("given up twice: %v %+v", ok, row)
	}
	if _, ok := cmRow(t, g, id, cmFourth); ok {
		t.Fatal("giving up a commission never offered stored it")
	}
	// finish time passed: refused (finish it instead)
	cmOffer(t, g, id, cmThird, 0)
	cmSetFinish(t, g, id, cmThird, now-1)
	cmGiveUp(t, g, client, cmThird)
	if row, _ := cmRow(t, g, id, cmThird); row.FinishTime != now-1 {
		t.Fatalf("gave up a finished commission: %+v", row)
	}
	// running but its offer expired meanwhile: dropped
	cmOffer(t, g, id, cmFourth, now-10)
	cmSetFinish(t, g, id, cmFourth, now+600)
	must(t, g.DB.AddCommissionShip(context.Background(), db.AddCommissionShipParams{CommanderID: id, CollectionID: cmFourth, Pos: 0, ShipID: a}))
	cmGiveUp(t, g, client, cmFourth)
	if row, ok := cmRow(t, g, id, cmFourth); ok || len(cmShips(t, g, id, cmFourth)) != 0 {
		t.Fatalf("gave up an expired one: %v %+v, ships %v", ok, row, cmShips(t, g, id, cmFourth))
	}
}

func TestCommissionFlushHandler(t *testing.T) {
	g, client := cmFixture(t)
	id := client.CommanderID
	start := time.Now()
	now := uint32(start.Unix())

	// an expired offer dropped, a running one and a live offer kept, the
	// refresh time stored (the first flush draws no daily ones)
	cmOffer(t, g, id, cmMain, now-10)
	cmOffer(t, g, id, cmOther, now+600)
	cmOffer(t, g, id, cmThird, now-10)
	cmSetFinish(t, g, id, cmThird, now+600)
	cmOffer(t, g, id, cmDaily, 0)
	cmFlush(t, g, client)
	if row, ok := cmRow(t, g, id, cmMain); ok {
		t.Fatalf("an expired offer kept: %+v", row)
	}
	if row, ok := cmRow(t, g, id, cmOther); !ok || row.FinishTime != 0 || row.OverTime != now+600 {
		t.Fatalf("a live offer: %v %+v", ok, row)
	}
	if row, ok := cmRow(t, g, id, cmThird); !ok || row.FinishTime != now+600 {
		t.Fatalf("a running one past its offer: %v %+v", ok, row)
	}
	if row, ok := cmRow(t, g, id, cmDaily); !ok || row.OverTime != 0 {
		t.Fatalf("the first flush touched the daily one: %v %+v", ok, row)
	}
	refreshed, err := g.DB.GetCommissionRefresh(context.Background(), id)
	must(t, err)
	if refreshed < start.Unix() || refreshed > time.Now().Unix() {
		t.Fatalf("refreshed at %d, want about %d", refreshed, start.Unix())
	}

	// refreshed yesterday: the day's daily ones offered, yesterday's
	// unstarted daily one kept until noon (dropped after it)
	day := startOfDay(start)
	manualSQL(t, g, "UPDATE commander_commission_refresh SET refreshed_at = ? WHERE commander_id = ?", day.Add(-time.Hour).Unix(), id)
	cmFlush(t, g, client)
	if !startOfDay(time.Now()).Equal(day) {
		t.Skip("the day changed during the test")
	}
	row, ok := cmRow(t, g, id, cmDaily)
	switch grace := uint32(day.Add(commissionDailyGrace).Unix()); {
	case time.Now().Before(day.Add(commissionDailyGrace)) && (!ok || row.OverTime != grace):
		t.Fatalf("before noon: yesterday's daily one %v %+v, want over_time %d", ok, row, grace)
	case !time.Now().Before(day.Add(commissionDailyGrace)) && ok:
		t.Fatalf("after noon: yesterday's daily one kept %+v", row)
	}
	rows, err := g.DB.ListCommissions(context.Background(), id)
	must(t, err)
	daily := 0
	for _, r := range rows {
		if r.CollectionID != cmDaily && slices.Contains(commissionDailyTypes, commissionConfigs[r.CollectionID].Type) {
			daily++
		}
	}
	if daily == 0 {
		t.Fatalf("no daily commission offered on the new day: %+v", rows)
	}
	if refreshed, _ := g.DB.GetCommissionRefresh(context.Background(), id); refreshed < day.Unix() {
		t.Fatalf("refresh time not moved: %d", refreshed)
	}
}
