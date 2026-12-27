package game

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 128 (2026-12-12): the City Rebuild activity (cityrebuild.go). Before
// this no test called its entries: CS_26060 data, CS_26064 repair / start
// recruit, CS_26062 recruit done, CS_26066 buff, CS_26068 collect, CS_26070
// choose wave, CS_26072 start the fight. The data: 50116 is the only type 129
// activity (its time is "stop": the tests open it); 65103 忍者金币 is its koban
// (virtual_type 102), 65104 修理工具 / 65105 城主指令 its bag items
// (virtual_type 0). City level 1 has facilities 1-6 (65104 x1 + 200 koban)
// and troop 101 (65105 x1 + 200 koban, 60 s); level 2 facilities 7-11 (300
// koban) and troop 102. Wave 1 has 300 base HP, its first defeat gives
// [1 543 5] [8 65104 1] [8 65103 200]; waves 2 / 3 / 4 the same with 400 /
// 600 / 800 koban; wave 5 (a boss) [1 543 15] [8 65105 1] [8 65104 1]
// [8 65103 2000]. A new city does 43 DPS, waves 1-5 have 300 / 626 / 954 /
// 1284 / 3232 HP, a kill of waves 1-3 drops 2 koban (the code's formulas,
// computed by hand).

const (
	cr128Act   = 50116
	cr128Koban = 65103
	cr128Tool  = 65104
	cr128Order = 65105
	cr128Res   = 543
)

func cr128RowOf(t *testing.T, g *Game, commander, act uint32) (db.CommanderCityRebuild, bool) {
	t.Helper()
	row, err := g.DB.GetCityRebuild(context.Background(), db.GetCityRebuildParams{CommanderID: commander, ActivityID: act})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

func cr128Row(t *testing.T, g *Game, commander uint32) db.CommanderCityRebuild {
	t.Helper()
	row, ok := cr128RowOf(t, g, commander, cr128Act)
	if !ok {
		t.Fatal("no city row")
	}
	return row
}

func cr128Units(t *testing.T, g *Game, commander uint32) map[uint32]db.ListCityRebuildUnitsRow {
	t.Helper()
	rows, err := g.DB.ListCityRebuildUnits(context.Background(), db.ListCityRebuildUnitsParams{CommanderID: commander, ActivityID: cr128Act})
	must(t, err)
	out := map[uint32]db.ListCityRebuildUnitsRow{}
	for _, row := range rows {
		out[row.UnitID] = row
	}
	return out
}

func cr128Buffs(t *testing.T, g *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := g.DB.ListCityRebuildBuffs(context.Background(), db.ListCityRebuildBuffsParams{CommanderID: commander, ActivityID: cr128Act})
	must(t, err)
	out := map[uint32]uint32{}
	for _, row := range rows {
		out[row.BuffGroup] = row.Level
	}
	return out
}

func cr128VItem(t *testing.T, g *Game, commander, item uint32) uint32 {
	t.Helper()
	amount, err := g.DB.GetVirtualItem(context.Background(), db.GetVirtualItemParams{CommanderID: commander, ItemID: item})
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	must(t, err)
	return amount
}

// cr128Give sets a bag item's count.
func cr128Give(t *testing.T, g *Game, commander, item, amount uint32) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_virtual_items (commander_id, item_id, amount) VALUES (?, ?, ?) ON CONFLICT (commander_id, item_id) DO UPDATE SET amount = excluded.amount", commander, item, amount)
}

// cr128Set updates the city's state row (created when missing).
func cr128Set(t *testing.T, g *Game, commander uint32, set string, args ...any) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_city_rebuild (commander_id, activity_id) VALUES (?, ?) ON CONFLICT DO NOTHING", commander, cr128Act)
	manualSQL(t, g, "UPDATE commander_city_rebuild SET "+set+" WHERE commander_id = ? AND activity_id = ?", append(args, commander, cr128Act)...)
}

func cr128Unit(t *testing.T, g *Game, commander, unit uint32, done bool, start int64) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_city_rebuild_units (commander_id, activity_id, unit_id, done, start_time) VALUES (?, ?, ?, ?, ?) ON CONFLICT (commander_id, activity_id, unit_id) DO UPDATE SET done = excluded.done, start_time = excluded.start_time", commander, cr128Act, unit, done, start)
}

func cr128SetBuff(t *testing.T, g *Game, commander, group, level uint32) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_city_rebuild_buffs (commander_id, activity_id, buff_group, level) VALUES (?, ?, ?, ?) ON CONFLICT (commander_id, activity_id, buff_group) DO UPDATE SET level = excluded.level", commander, cr128Act, group, level)
}

func cr128Data(t *testing.T, g *Game, c *connection.Client, act uint32) {
	t.Helper()
	must(t, g.handleCityRebuildData(c, &protobuf.CS_26060{ActId: proto.Uint32(act)}))
}

func cr128Build(t *testing.T, g *Game, c *connection.Client, unit uint32) {
	t.Helper()
	must(t, g.handleCityRebuildBuild(c, &protobuf.CS_26064{ActId: proto.Uint32(cr128Act), BuildingId: proto.Uint32(unit)}))
}

func cr128Recruited(t *testing.T, g *Game, c *connection.Client, roles ...uint32) {
	t.Helper()
	must(t, g.handleCityRebuildRecruited(c, &protobuf.CS_26062{ActId: proto.Uint32(cr128Act), Roles: roles}))
}

func cr128Buff(t *testing.T, g *Game, c *connection.Client, group, count uint32) {
	t.Helper()
	must(t, g.handleCityRebuildBuff(c, &protobuf.CS_26066{ActId: proto.Uint32(cr128Act), Group: proto.Uint32(group), Count: proto.Uint32(count)}))
}

func cr128Collect(t *testing.T, g *Game, c *connection.Client) {
	t.Helper()
	must(t, g.handleCityRebuildResult(c, &protobuf.CS_26068{ActId: proto.Uint32(cr128Act)}))
}

func cr128Level(t *testing.T, g *Game, c *connection.Client, level uint32) {
	t.Helper()
	must(t, g.handleCityRebuildLevel(c, &protobuf.CS_26070{ActId: proto.Uint32(cr128Act), Level: proto.Uint32(level)}))
}

func cr128Start(t *testing.T, g *Game, c *connection.Client) {
	t.Helper()
	must(t, g.handleCityRebuildStart(c, &protobuf.CS_26072{ActId: proto.Uint32(cr128Act)}))
}

// cr128Open opens 50116 and creates the city with CS_26060.
func cr128Open(t *testing.T) (*Game, *connection.Client, uint32) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	openForTest(t, cr128Act)
	cr128Data(t, g, c, cr128Act)
	return g, c, player.ID
}

func TestCR128DataAndClosed(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}

	if activityConfigs[cr128Act].Type != activityTypeCityRebuild {
		t.Fatalf("50116 is type %d", activityConfigs[cr128Act].Type)
	}
	if cityRebuild.ptItems[cr128Koban] != cr128Act || cityRebuild.ptItems[cr128Tool] != 0 {
		t.Fatalf("koban items %v", cityRebuild.ptItems)
	}
	if bag := cityRebuild.bagItems[cr128Act]; !slices.Contains(bag, cr128Tool) || !slices.Contains(bag, cr128Order) || slices.Contains(bag, cr128Koban) {
		t.Fatalf("50116's bag %v", bag)
	}
	u1, u7, u101 := cityRebuild.units[1], cityRebuild.units[7], cityRebuild.units[101]
	if u1.Type != cityUnitFacility || !slices.Equal(u1.Cost, []uint32{8, cr128Tool, 1}) || !slices.Equal(u1.PtCost, []uint32{8, cr128Koban, 200}) || u1.Time != 0 {
		t.Fatalf("unit 1 %+v", u1)
	}
	if !slices.Equal(u7.PtCost, []uint32{8, cr128Koban, 300}) {
		t.Fatalf("unit 7 %+v", u7)
	}
	if u101.Type != cityUnitTroop || !slices.Equal(u101.Cost, []uint32{8, cr128Order, 1}) || !slices.Equal(u101.PtCost, []uint32{8, cr128Koban, 200}) || u101.Time != 60 {
		t.Fatalf("unit 101 %+v", u101)
	}
	l1, l2 := cityRebuild.levels[0], cityRebuild.levels[1]
	if l1.Level != 1 || !slices.Equal(l1.Include, []uint32{1, 2, 3, 4, 5, 6, 101}) || l1.Buff[0] != 60 || l1.Buff[1] != 75 || l1.Buff[2] != 1 || l1.Buff[5] != 1 {
		t.Fatalf("city level 1 %+v", l1)
	}
	if l2.Level != 2 || !slices.Equal(l2.Include, []uint32{7, 8, 9, 10, 11, 102}) {
		t.Fatalf("city level 2 %+v", l2)
	}
	if e := cityRebuild.enemies[1]; e.Basic != 300 || !reflect.DeepEqual(e.FirstDropShow, [][]uint32{{1, cr128Res, 5}, {8, cr128Tool, 1}, {8, cr128Koban, 200}}) {
		t.Fatalf("wave 1 %+v", e)
	}
	if e := cityRebuild.enemies[5]; !reflect.DeepEqual(e.FirstDropShow, [][]uint32{{1, cr128Res, 15}, {8, cr128Order, 1}, {8, cr128Tool, 1}, {8, cr128Koban, 2000}}) {
		t.Fatalf("wave 5 %+v", e)
	}
	if cityRebuild.lastEnemy != 120 || len(cityRebuild.groups) != 10 {
		t.Fatalf("last wave %d, buff groups %v", cityRebuild.lastEnemy, cityRebuild.groups)
	}
	if b := cityRebuild.buffs[1][2]; b.BasicCost != 90 || b.cost != 1.12 {
		t.Fatalf("buff 1 level 2 %+v", b)
	}
	if b10, b11, b31 := cityRebuild.buffs[1][10], cityRebuild.buffs[1][11], cityRebuild.buffs[1][31]; b10.cost != 1.12 || b11.cost != 1.14 || b31.cost != 1.16 || b31.BasicCost != 90 {
		t.Fatalf("buff 1 levels 10 / 11 / 31 %+v %+v %+v", b10, b11, b31)
	}
	if b := cityRebuild.buffs[2][6]; b.BasicCost != 60 || b.cost != 1.09 {
		t.Fatalf("buff 2 level 6 %+v", b)
	}
	if cityParam(1) != 1.15 || cityParam(7) != 0.008 || cityParam(10) != 2 || cityParam(16) != 60 {
		t.Fatalf("params %v", cityRebuild.param)
	}
	empty := &cityState{units: map[uint32]db.ListCityRebuildUnitsRow{}, levels: map[uint32]uint32{}}
	if empty.dps() != 43 || empty.ptPerKill(1) != 2 {
		t.Fatalf("new city dps %d, koban per kill %d", empty.dps(), empty.ptPerKill(1))
	}
	for level, want := range map[uint32]int64{1: 300, 2: 626, 3: 954, 4: 1284, 5: 3232} {
		if got := empty.hp(level); got != want {
			t.Fatalf("wave %d HP %d, want %d", level, got, want)
		}
	}
	// facilities and troops count apart: 6 facilities 50 DPS, a troop more 51
	// (a recruiting troop doesn't count)
	built := &cityState{units: map[uint32]db.ListCityRebuildUnitsRow{}, levels: map[uint32]uint32{}}
	for unit := uint32(1); unit <= 6; unit++ {
		built.units[unit] = db.ListCityRebuildUnitsRow{UnitID: unit, Done: true}
	}
	built.units[102] = db.ListCityRebuildUnitsRow{UnitID: 102, StartTime: 1}
	if built.dps() != 50 {
		t.Fatalf("6 facilities: dps %d", built.dps())
	}
	built.units[101] = db.ListCityRebuildUnitsRow{UnitID: 101, Done: true}
	if built.dps() != 51 {
		t.Fatalf("6 facilities and a troop: dps %d", built.dps())
	}

	// 50116 not running: refused before the city is read
	cr128Data(t, g, c, cr128Act)
	cr128Start(t, g, c)
	if _, ok := cr128RowOf(t, g, id, cr128Act); ok {
		t.Fatal("a city row for a closed activity")
	}
	// a running activity of another type, an unknown one
	other := uint32(0)
	for _, act := range slices.Sorted(maps.Keys(activityConfigs)) {
		if activityConfigs[act].Type != activityTypeCityRebuild {
			other = act
			break
		}
	}
	openForTest(t, other)
	cr128Data(t, g, c, other)
	if _, ok := cr128RowOf(t, g, id, other); ok {
		t.Fatalf("a city row for %d (type %d)", other, activityConfigs[other].Type)
	}
	cr128Data(t, g, c, 999999)
	if _, ok := cr128RowOf(t, g, id, 999999); ok {
		t.Fatal("a city row for an unknown activity")
	}

	openForTest(t, cr128Act)
	cr128Data(t, g, c, cr128Act)
	row := cr128Row(t, g, id)
	if row.Pt != 0 || row.SummaryPt != 0 || row.MaxLevel != 0 || row.CurLevel != 1 || row.MaxDisplay != 1 || row.FightTime != 0 || row.LeftHp != 0 || row.AwardedLevel != 0 {
		t.Fatalf("new city %+v", row)
	}
}

func TestCR128Build(t *testing.T) {
	g, c, id := cr128Open(t)
	pt := func() int64 { t.Helper(); return cr128Row(t, g, id).Pt }

	cr128Give(t, g, id, cr128Tool, 1)
	cr128Set(t, g, id, "pt = ?", 200)
	cr128Build(t, g, c, 1)
	if u, ok := cr128Units(t, g, id)[1]; !ok || !u.Done {
		t.Fatalf("facility 1 %+v (%v)", u, ok)
	}
	if cr128VItem(t, g, id, cr128Tool) != 0 || pt() != 0 {
		t.Fatalf("after repairing 1: tools %d, koban %d", cr128VItem(t, g, id, cr128Tool), pt())
	}

	refused := func(unit uint32, tools uint32, koban int64, what string) {
		t.Helper()
		cr128Give(t, g, id, cr128Tool, tools)
		cr128Set(t, g, id, "pt = ?", koban)
		before := cr128Units(t, g, id)
		cr128Build(t, g, c, unit)
		if got := cr128Units(t, g, id); !reflect.DeepEqual(got, before) {
			t.Fatalf("%s: units %v, were %v", what, got, before)
		}
		if cr128VItem(t, g, id, cr128Tool) != tools || pt() != koban {
			t.Fatalf("%s: tools %d (had %d), koban %d (had %d)", what, cr128VItem(t, g, id, cr128Tool), tools, pt(), koban)
		}
	}
	refused(1, 1, 200, "facility 1 again")
	refused(2, 1, 199, "one koban short") // the tool is taken first, then given back
	refused(2, 0, 200, "no tool")
	refused(7, 1, 300, "facility 7 of city level 2")
	refused(9999, 1, 300, "an unknown unit")

	// a troop starts recruiting
	cr128Give(t, g, id, cr128Order, 1)
	cr128Set(t, g, id, "pt = ?", 200)
	before := time.Now().Unix()
	cr128Build(t, g, c, 101)
	after := time.Now().Unix()
	if u, ok := cr128Units(t, g, id)[101]; !ok || u.Done || u.StartTime < before || u.StartTime > after {
		t.Fatalf("troop 101 %+v (%v), started in [%d, %d]", u, ok, before, after)
	}
	if cr128VItem(t, g, id, cr128Order) != 0 || pt() != 0 {
		t.Fatalf("after recruiting 101: orders %d, koban %d", cr128VItem(t, g, id, cr128Order), pt())
	}
	refused(101, 1, 300, "troop 101 recruiting")

	// city level 2 once every unit of level 1 is done: 101 still recruits
	for unit := uint32(2); unit <= 6; unit++ {
		cr128Unit(t, g, id, unit, true, 1)
	}
	refused(7, 1, 300, "facility 7 while 101 recruits")
	cr128Unit(t, g, id, 101, true, 1)
	cr128Give(t, g, id, cr128Tool, 1)
	cr128Set(t, g, id, "pt = ?", 300)
	cr128Build(t, g, c, 7)
	if u, ok := cr128Units(t, g, id)[7]; !ok || !u.Done || cr128VItem(t, g, id, cr128Tool) != 0 || pt() != 0 {
		t.Fatalf("facility 7 %+v (%v): tools %d, koban %d", u, ok, cr128VItem(t, g, id, cr128Tool), pt())
	}
}

func TestCR128Recruited(t *testing.T) {
	g, c, id := cr128Open(t)
	done := func(unit uint32) bool { t.Helper(); return cr128Units(t, g, id)[unit].Done }
	now := time.Now().Unix()

	cr128Unit(t, g, id, 101, false, now)
	cr128Recruited(t, g, c, 101)
	if done(101) {
		t.Fatal("101 done at once")
	}
	cr128Unit(t, g, id, 101, false, now-50)
	cr128Recruited(t, g, c, 101)
	if done(101) {
		t.Fatal("101 done after 50 of its 60 seconds")
	}
	cr128Unit(t, g, id, 101, false, now-61)
	cr128Recruited(t, g, c, 101)
	if u := cr128Units(t, g, id)[101]; !u.Done || u.StartTime != now-61 {
		t.Fatalf("101 after 61 seconds %+v", u)
	}

	cr128Unit(t, g, id, 1, true, now)
	cr128Unit(t, g, id, 102, false, now-61)
	before := cr128Units(t, g, id)
	cr128Recruited(t, g, c)          // nothing
	cr128Recruited(t, g, c, 101)     // done already
	cr128Recruited(t, g, c, 1)       // a facility
	cr128Recruited(t, g, c, 103)     // not recruiting
	cr128Unit(t, g, id, 104, false, now)
	before[104] = db.ListCityRebuildUnitsRow{UnitID: 104, StartTime: now}
	cr128Recruited(t, g, c, 102, 104) // 104 not ready: 102 neither
	if got := cr128Units(t, g, id); !reflect.DeepEqual(got, before) {
		t.Fatalf("refused recruits changed the units: %v, were %v", got, before)
	}
	cr128Recruited(t, g, c, 102)
	if !done(102) || done(104) {
		t.Fatalf("102 done %v, 104 done %v", done(102), done(104))
	}
}

func TestCR128Buff(t *testing.T) {
	g, c, id := cr128Open(t)
	pt := func() int64 { t.Helper(); return cr128Row(t, g, id).Pt }
	level := func(group uint32) uint32 { t.Helper(); return cr128Buffs(t, g, id)[group] }

	cr128Set(t, g, id, "pt = ?", 100)
	cr128Buff(t, g, c, 1, 1)
	if level(1) != 2 || pt() != 0 {
		t.Fatalf("group 1 +1: level %d, koban %d", level(1), pt())
	}
	// level 3 costs ceil(90 * 1.12^2 * 0.992) = 112
	cr128Set(t, g, id, "pt = ?", 111)
	cr128Buff(t, g, c, 1, 1)
	if level(1) != 2 || pt() != 111 {
		t.Fatalf("one koban short: level %d, koban %d", level(1), pt())
	}

	cr128Set(t, g, id, "pt = ?", 100000000)
	for _, req := range [][2]uint32{{1, 0}, {3, 1}, {6, 1}, {0, 1}, {11, 1}, {1, 59}} {
		cr128Buff(t, g, c, req[0], req[1])
	}
	if got := cr128Buffs(t, g, id); !reflect.DeepEqual(got, map[uint32]uint32{1: 2}) || pt() != 100000000 {
		t.Fatalf("refused buffs: levels %v, koban %d", got, pt())
	}

	// up to city level 1's cap of group 1 (60): levels 3-60 cost 4096204
	// (each level at its own multiplier: 1.12 to level 10, 1.14 from 11,
	// 1.16 from 31)
	cr128Set(t, g, id, "pt = ?", 4096203)
	cr128Buff(t, g, c, 1, 58)
	if level(1) != 2 || pt() != 4096203 {
		t.Fatalf("+58 one koban short: level %d, koban %d", level(1), pt())
	}
	cr128Set(t, g, id, "pt = ?", 4096204)
	cr128Buff(t, g, c, 1, 58)
	if level(1) != 60 || pt() != 0 {
		t.Fatalf("+58: level %d, koban %d", level(1), pt())
	}
	cr128Set(t, g, id, "pt = ?", 100000000)
	cr128Buff(t, g, c, 1, 1)
	if level(1) != 60 {
		t.Fatalf("past the cap: level %d", level(1))
	}

	// the discount group (6) at level 2: group 2 levels 2-6 cost 388
	// (391 at level 1, 394 without the discount)
	cr128SetBuff(t, g, id, cityBuffDiscountGroup, 2)
	cr128Set(t, g, id, "pt = ?", 387)
	cr128Buff(t, g, c, 2, 5)
	if level(2) != 0 || pt() != 387 {
		t.Fatalf("discounted +5 one koban short: level %d, koban %d", level(2), pt())
	}
	cr128Set(t, g, id, "pt = ?", 388)
	cr128Buff(t, g, c, 2, 5)
	if level(2) != 6 || pt() != 0 {
		t.Fatalf("discounted +5: level %d, koban %d", level(2), pt())
	}
}

func TestCR128Fight(t *testing.T) {
	g, c, id := cr128Open(t)

	// nothing runs before the fight starts
	cr128Data(t, g, c, cr128Act)
	if row := cr128Row(t, g, id); row.SummaryPt != 0 || row.FightTime != 0 || row.MaxLevel != 0 {
		t.Fatalf("before the start %+v", row)
	}
	before := time.Now().Unix()
	cr128Start(t, g, c)
	after := time.Now().Unix()
	if row := cr128Row(t, g, id); row.FightTime < before || row.FightTime > after || row.LeftHp != 0 {
		t.Fatalf("started %+v in [%d, %d]", row, before, after)
	}

	// 100 s of wave 1 at 43 DPS: a kill every 7 s, 14 kills of 2 koban
	start := time.Now().Unix() - 100
	cr128Set(t, g, id, "fight_time = ?, left_hp = 0, summary_pt = 0, max_level = 0, cur_level = 1", start)
	cr128Data(t, g, c, cr128Act)
	row := cr128Row(t, g, id)
	elapsed := row.FightTime - start
	if elapsed < 100 || elapsed > 104 {
		t.Fatalf("settled after %d s", elapsed)
	}
	if row.SummaryPt != 28 || row.MaxLevel != 1 || row.LeftHp != 300-(elapsed-7)%7*43 || row.Pt != 0 {
		t.Fatalf("after %d s %+v", elapsed, row)
	}

	// the first enemy has left_hp: 50 HP dies in 2 s
	start = time.Now().Unix() - 2
	cr128Set(t, g, id, "fight_time = ?, left_hp = 50, summary_pt = 0, max_level = 0", start)
	cr128Data(t, g, c, cr128Act)
	row = cr128Row(t, g, id)
	if elapsed = row.FightTime - start; elapsed > 6 || row.SummaryPt != 2 || row.MaxLevel != 1 || row.LeftHp != 300-(elapsed-2)*43 {
		t.Fatalf("50 HP left, after %d s %+v", elapsed, row)
	}

	// CS_26072 on a fight started: settled, not restarted at full HP
	start = time.Now().Unix() - 3
	cr128Set(t, g, id, "fight_time = ?, left_hp = 0, summary_pt = 0, max_level = 0", start)
	cr128Start(t, g, c)
	row = cr128Row(t, g, id)
	if elapsed = row.FightTime - start; elapsed < 3 || elapsed > 6 || row.LeftHp != 300-elapsed*43 || row.SummaryPt != 0 {
		t.Fatalf("started again after %d s %+v", elapsed, row)
	}
}

func TestCR128Collect(t *testing.T) {
	g, c, id := cr128Open(t)
	res0 := voteResource(t, g, id, cr128Res)
	check := func(what string, pt int64, tools, orders, res uint32, awarded uint32) {
		t.Helper()
		row := cr128Row(t, g, id)
		if row.Pt != pt || row.SummaryPt != 0 || row.AwardedLevel != awarded {
			t.Fatalf("%s: %+v, want koban %d, awarded %d", what, row, pt, awarded)
		}
		if got := [3]uint32{cr128VItem(t, g, id, cr128Tool), cr128VItem(t, g, id, cr128Order), voteResource(t, g, id, cr128Res) - res0}; got != [3]uint32{tools, orders, res} {
			t.Fatalf("%s: tools, orders, 543 %v, want %v", what, got, [3]uint32{tools, orders, res})
		}
		if cr128VItem(t, g, id, cr128Koban) != 0 {
			t.Fatalf("%s: koban went to the virtual items", what)
		}
	}

	// fight_time 0: nothing more is earned while the test runs
	cr128Set(t, g, id, "fight_time = 0, pt = 5, summary_pt = 28, max_level = 3, awarded_level = 1")
	cr128Collect(t, g, c)
	// 28 + waves 2 and 3: 400 + 600 koban, 2 tools, 10 of 543
	check("waves 2-3", 5+28+400+600, 2, 0, 10, 3)
	cr128Collect(t, g, c)
	check("again", 1033, 2, 0, 10, 3)

	cr128Set(t, g, id, "summary_pt = 7")
	cr128Collect(t, g, c)
	check("koban only", 1040, 2, 0, 10, 3)

	// waves 4 and 5 (a boss): 800 + 2000 koban, 2 tools, an order, 20 of 543
	cr128Set(t, g, id, "max_level = 5")
	cr128Collect(t, g, c)
	check("waves 4-5", 1040+2800, 4, 1, 30, 5)

	// a lower max_level doesn't take awarded_level back
	cr128Set(t, g, id, "max_level = 2")
	cr128Collect(t, g, c)
	check("max below awarded", 3840, 4, 1, 30, 5)
}

func TestCR128ChooseLevel(t *testing.T) {
	g, c, id := cr128Open(t)
	cur := func() db.CommanderCityRebuild { t.Helper(); return cr128Row(t, g, id) }

	cr128Level(t, g, c, 1)
	if row := cur(); row.CurLevel != 1 || row.MaxDisplay != 1 || row.FightTime != 0 {
		t.Fatalf("wave 1 %+v", row)
	}
	cr128Level(t, g, c, 2) // nothing defeated yet
	cr128Level(t, g, c, 0)
	if row := cur(); row.CurLevel != 1 || row.MaxDisplay != 1 {
		t.Fatalf("refused waves %+v", row)
	}

	cr128Set(t, g, id, "max_level = 3, left_hp = 77")
	cr128Level(t, g, c, 5)
	if row := cur(); row.CurLevel != 1 || row.LeftHp != 77 {
		t.Fatalf("wave 5 past the next %+v", row)
	}
	cr128Level(t, g, c, 4)
	if row := cur(); row.CurLevel != 4 || row.MaxDisplay != 4 || row.LeftHp != 0 || row.FightTime != 0 {
		t.Fatalf("wave 4 %+v", row)
	}

	// back to wave 2 during a fight: full HP from now, max_display kept
	cr128Set(t, g, id, "left_hp = 77, fight_time = ?", time.Now().Unix()-1)
	before := time.Now().Unix()
	cr128Level(t, g, c, 2)
	if row := cur(); row.CurLevel != 2 || row.MaxDisplay != 4 || row.LeftHp != 0 || row.FightTime < before {
		t.Fatalf("wave 2 %+v (from %d)", row, before)
	}

	cr128Set(t, g, id, "max_level = 120, fight_time = 0")
	cr128Level(t, g, c, 121)
	if row := cur(); row.CurLevel != 2 {
		t.Fatalf("wave 121 %+v", row)
	}
	cr128Set(t, g, id, "max_level = 119")
	cr128Level(t, g, c, 120)
	if row := cur(); row.CurLevel != 120 || row.MaxDisplay != 120 {
		t.Fatalf("wave 120 %+v", row)
	}
}
