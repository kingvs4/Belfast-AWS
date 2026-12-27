package game

import (
	"maps"
	"math"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 175 uses the dock fixture and the loaded CN research tables.
func pick175(t *testing.T, match func(blueprintConfig) bool) blueprintConfig {
	t.Helper()
	for _, id := range slices.Sorted(maps.Keys(blueprintConfigs)) {
		c := blueprintConfigs[id]
		if _, ok := ownableShip(c.shipTemplate()); ok && c.itemExp() > 0 && match(c) {
			return c
		}
	}
	t.Fatal("no matching research ship")
	return blueprintConfig{}
}

func row175(t *testing.T, f *chatdock168, id uint32) db.CommanderBlueprint {
	t.Helper()
	r, err := blueprintRow(t.Context(), f.g.DB.Queries, f.c.CommanderID, id)
	must(t, err)
	return r
}

func built175(t *testing.T, f *chatdock168, c blueprintConfig, level uint32) uint32 {
	t.Helper()
	ship := f.mkShip(t, c.shipTemplate(), level, shipConfigMaxLevel)
	must(t, f.g.DB.SaveBlueprint(t.Context(), db.SaveBlueprintParams{CommanderID: f.c.CommanderID, BlueprintID: c.ID, ShipID: ship.ID}))
	return ship.ID
}

func checkDev175(t *testing.T, f *chatdock168, ship, level, exp uint32) {
	t.Helper()
	rows, err := f.g.DB.ListShipStrengths(t.Context(), ship)
	must(t, err)
	if level == 0 && exp == 0 && len(rows) == 0 {
		return
	}
	if len(rows) != 1 || rows[0].AttrID != level || rows[0].Exp != exp {
		t.Fatalf("ship %d strengths %+v, want level %d exp %d", ship, rows, level, exp)
	}
}

func TestBlueprint175Research(t *testing.T) {
	f := chatdock168Fixture(t)
	ctx, id := t.Context(), f.c.CommanderID
	c := pick175(t, func(c blueprintConfig) bool { return len(c.OpenCondition) > 0 && len(c.UnlockTask) > 1 })
	other := pick175(t, func(b blueprintConfig) bool {
		return b.ID != c.ID && !slices.Contains(b.OpenCondition, c.OpenCondition[0])
	})
	start := func(k uint32) {
		t.Helper()
		must(t, f.g.handleStartBlueprint(f.c, &protobuf.CS_63200{BlueprintId: proto.Uint32(k)}))
	}
	stop := func() {
		t.Helper()
		must(t, f.g.handleStopBlueprint(f.c, &protobuf.CS_63206{BlueprintId: proto.Uint32(c.ID)}))
	}
	finish := func() {
		t.Helper()
		must(t, f.g.handleFinishBlueprint(f.c, &protobuf.CS_63202{BlueprintId: proto.Uint32(c.ID)}))
	}
	row := func() db.CommanderBlueprint { return row175(t, f, c.ID) }
	claim := func(tasks []uint32) {
		t.Helper()
		for _, k := range tasks {
			_, err := f.g.DB.CreateTask(ctx, db.CreateTaskParams{CommanderID: id, TaskID: k, AcceptTime: 1, Progress: taskConfigs[k].TargetNum})
			must(t, err)
			_, err = f.g.DB.SubmitTask(ctx, db.SubmitTaskParams{CommanderID: id, TaskID: k, SubmitTime: 2})
			must(t, err)
		}
	}
	const elapsed = 3600
	must(t, f.g.DB.SaveBlueprint(ctx, db.SaveBlueprintParams{CommanderID: id, BlueprintID: c.ID, Duration: elapsed}))
	paused := row()
	start(c.ID)
	stop()
	finish()
	if row() != paused {
		t.Fatal("unopened or paused research changed")
	}
	claim(c.OpenCondition)
	claim(other.OpenCondition)
	lo := time.Now().Unix()
	start(c.ID)
	r := row()
	state, err := f.g.DB.GetBlueprintState(ctx, id)
	must(t, err)
	if r.StartTime < lo-elapsed || r.StartTime > time.Now().Unix()-elapsed || r.Duration != 0 || state.ColdTime != r.StartTime+elapsed+86400 {
		t.Fatalf("resume %+v, cooldown %+v", r, state)
	}
	stop()
	paused = row()
	if paused.StartTime != 0 || paused.Duration < elapsed || paused.Duration > time.Now().Unix()-r.StartTime {
		t.Fatalf("stop %+v", paused)
	}
	stop()
	start(c.ID)
	if row() != paused {
		t.Fatal("cooldown or repeated stop lost paused time")
	}
	reset := func() { must(t, f.g.DB.SaveBlueprintState(ctx, db.SaveBlueprintStateParams{CommanderID: id})) }
	reset()
	start(c.ID)
	reset()
	start(other.ID)
	if row().StartTime == 0 || row175(t, f, other.ID).StartTime != 0 {
		t.Fatal("two simultaneous research projects")
	}
	tasks := c.taskIDs()
	claim(tasks[:len(tasks)-1])
	finish()
	if row().ShipID != 0 {
		t.Fatal("built with missing final task")
	}
	claim(tasks[len(tasks)-1:])
	finish()
	built := row()
	ship, ok := f.ship(t, built.ShipID)
	if !ok || ship.TemplateID != c.shipTemplate() || built.Duration != 0 {
		t.Fatalf("built %+v ship %+v", built, ship)
	}
	finish()
	stop()
	start(c.ID)
	ships, err := f.g.DB.ListShipsByCommander(ctx, id)
	must(t, err)
	if row() != built || len(ships) != 1 {
		t.Fatal("completed research changed or granted twice")
	}
}

func TestBlueprint175Voucher(t *testing.T) {
	f := chatdock168Fixture(t)
	c := pick175(t, func(c blueprintConfig) bool {
		return len(c.GainItemID) > 0 && !slices.Contains(c.GainItemID, c.StrengthenItem)
	})
	voucher := c.GainItemID[0]
	use := func(k uint32) {
		t.Helper()
		must(t, f.g.handleItemUnlockBlueprint(f.c, &protobuf.CS_63214{Group: proto.Uint32(c.ID), Itemid: proto.Uint32(k)}))
	}
	must(t, f.g.DB.SaveBlueprint(t.Context(), db.SaveBlueprintParams{CommanderID: f.c.CommanderID, BlueprintID: c.ID, StartTime: time.Now().Unix()}))
	r := row175(t, f, c.ID)
	f.grant(t, func(tx *Tx) error { return tx.AddItem(c.StrengthenItem, 1) })
	use(c.StrengthenItem)
	use(voucher)
	if row175(t, f, c.ID) != r || f.items(t, c.StrengthenItem) != 1 {
		t.Fatal("wrong or missing voucher changed state")
	}
	f.grant(t, func(tx *Tx) error { return tx.AddItem(voucher, 2) })
	use(voucher)
	got := row175(t, f, c.ID)
	ship, ok := f.ship(t, got.ShipID)
	if !ok || ship.TemplateID != c.shipTemplate() || got.StartTime != 0 || got.Duration != 0 || f.items(t, voucher) != 1 {
		t.Fatalf("voucher build %+v", got)
	}
	use(voucher)
	if row175(t, f, c.ID) != got || f.items(t, voucher) != 1 {
		t.Fatal("second voucher spent")
	}
}

func TestBlueprint175Speedup(t *testing.T) {
	f := chatdock168Fixture(t)
	c := pick175(t, func(c blueprintConfig) bool {
		if len(c.UnlockTask) < 4 || c.Version == 0 || int(c.Version) > len(blueprintSpeedups) {
			return false
		}
		v := blueprintSpeedups[c.Version-1]
		return len(v) >= 2 && v[1] > 1 && taskConfigs[c.taskIDs()[0]].TargetNum > 3*v[1] && taskConfigs[c.taskIDs()[3]].TargetNum > v[1]
	})
	ctx, id := t.Context(), f.c.CommanderID
	v, ks := blueprintSpeedups[c.Version-1], c.taskIDs()
	item, per := v[0], v[1]
	n := uint32(math.MaxUint32)/per + 1
	f.grant(t, func(tx *Tx) error { return tx.AddItem(item, n+3) })
	f.grant(t, func(tx *Tx) error { return tx.AddItem(c.StrengthenItem, 1) })
	for _, k := range []uint32{ks[0], ks[1], ks[3]} {
		_, err := f.g.DB.CreateTask(ctx, db.CreateTaskParams{CommanderID: id, TaskID: k, AcceptTime: 1})
		must(t, err)
	}
	use := func(k, it, num uint32) {
		t.Helper()
		must(t, f.g.handleBlueprintSpeedup(f.c, &protobuf.CS_63210{Blueprintid: proto.Uint32(c.ID), Itemid: proto.Uint32(it), Number: proto.Uint32(num), TaskId: proto.Uint32(k)}))
	}
	check := func(k, progress, left uint32) {
		t.Helper()
		r, err := f.g.DB.GetTask(ctx, db.GetTaskParams{CommanderID: id, TaskID: k})
		must(t, err)
		if r.Progress != progress || f.items(t, item) != left {
			t.Fatalf("task %d progress %d/%d, packs %d/%d", k, r.Progress, progress, f.items(t, item), left)
		}
	}
	use(ks[0], item, 1)
	check(ks[0], 0, n+3)
	must(t, f.g.DB.SaveBlueprint(ctx, db.SaveBlueprintParams{CommanderID: id, BlueprintID: c.ID, StartTime: 1}))
	use(ks[0], c.StrengthenItem, 1)
	use(ks[1], item, 1)
	use(ks[0], item, n+4)
	check(ks[0], 0, n+3)
	check(ks[1], 0, n+3)
	if f.items(t, c.StrengthenItem) != 1 {
		t.Fatal("wrong pack spent")
	}
	use(ks[0], item, 2)
	check(ks[0], 2*per, n+1)
	use(ks[3], item, n)
	check(ks[3], taskConfigs[ks[3]].TargetNum, 1)
	use(ks[3], item, 1)
	check(ks[3], taskConfigs[ks[3]].TargetNum, 1)
}

func TestBlueprint175Mod(t *testing.T) {
	f := chatdock168Fixture(t)
	c := pick175(t, func(c blueprintConfig) bool {
		return c.itemExp() > 1 && c.levels[0].NeedExp == 2*c.itemExp() && c.levels[0].NeedLv <= 1 && c.levels[len(c.levels)-1].NeedLv > 1
	})
	ship := built175(t, f, c, 1)
	extra := f.mkShip(t, c.shipTemplate(), 1, shipConfigMaxLevel)
	mod := func(id, n uint32) {
		t.Helper()
		must(t, f.g.handleModBlueprint(f.c, &protobuf.CS_63204{ShipId: proto.Uint32(id), Count: proto.Uint32(n)}))
	}
	f.grant(t, func(tx *Tx) error { return tx.AddItem(c.StrengthenItem, 2) })
	mod(extra.ID, 1)
	mod(ship, 3)
	mod(ship, 0)
	checkDev175(t, f, ship, 0, 0)
	if f.items(t, c.StrengthenItem) != 2 {
		t.Fatal("invalid development charged")
	}
	mod(ship, 1)
	checkDev175(t, f, ship, 0, c.itemExp())
	mod(ship, 1)
	checkDev175(t, f, ship, 1, 0)
	if f.items(t, c.StrengthenItem) != 0 {
		t.Fatal("wrong blueprint cost")
	}
	var total uint32
	for _, l := range c.levels {
		total += l.NeedExp
	}
	n := uint32(math.MaxUint32)/c.itemExp() + 1
	f.grant(t, func(tx *Tx) error { return tx.AddItem(c.StrengthenItem, n) })
	mod(ship, total/c.itemExp()+1)
	checkDev175(t, f, ship, 1, 0)
	// The product alone fits, but adding the stored remainder would wrap.
	must(t, f.g.DB.SetShipStrength(t.Context(), db.SetShipStrengthParams{ShipID: ship, AttrID: 1, Exp: c.itemExp()}))
	mod(ship, n-1)
	checkDev175(t, f, ship, 1, c.itemExp())
	must(t, f.g.DB.SetShipStrength(t.Context(), db.SetShipStrengthParams{ShipID: ship, AttrID: 1}))
	mod(ship, n)
	checkDev175(t, f, ship, 1, 0)
	if f.items(t, c.StrengthenItem) != n {
		t.Fatal("low-level or overflowing development spent blueprints")
	}
}

func TestBlueprint175Pursue(t *testing.T) {
	f := chatdock168Fixture(t)
	ssr := pick175(t, func(c blueprintConfig) bool {
		return c.IsPursuing == 1 && !c.ur() && c.Price > 0 && c.levels[0].NeedExp == 2*c.itemExp()
	})
	ur := pick175(t, func(c blueprintConfig) bool {
		return c.IsPursuing == 1 && c.ur() && c.Price > 0 && c.levels[0].NeedExp == 3*c.itemExp()
	})
	locked := pick175(t, func(c blueprintConfig) bool { return c.IsPursuing == 0 })
	a, b, d := built175(t, f, ssr, shipConfigMaxLevel), built175(t, f, ur, shipConfigMaxLevel), built175(t, f, locked, shipConfigMaxLevel)
	buy := func(id, n uint32) {
		t.Helper()
		must(t, f.g.handlePursueBlueprint(f.c, &protobuf.CS_63212{ShipId: proto.Uint32(id), Count: proto.Uint32(n)}))
	}
	ctx, id := t.Context(), f.c.CommanderID
	check := func(gold, x, y uint32) {
		t.Helper()
		s, err := f.g.DB.GetBlueprintState(ctx, id)
		must(t, err)
		if s.Pursued != x || s.PursuedUr != y || f.gold(t) != gold {
			t.Fatalf("gold %d, daily %d/%d, want %d %d/%d", f.gold(t), s.Pursued, s.PursuedUr, gold, x, y)
		}
	}
	must(t, f.g.DB.SaveBlueprintState(ctx, db.SaveBlueprintStateParams{CommanderID: id, PursueDay: blueprintPursueDay(time.Now().AddDate(0, 0, -2)), Pursued: 9, PursuedUr: 9}))
	// Both tables have two free entries, then 10% for the third.
	price := ssr.Price / 10
	f.setGold(t, price-1)
	buy(d, 1)
	buy(a, 3)
	check(price-1, 9, 9)
	checkDev175(t, f, d, 0, 0)
	checkDev175(t, f, a, 0, 0)
	f.setGold(t, price)
	buy(a, 3)
	check(0, 3, 0)
	checkDev175(t, f, a, 1, ssr.itemExp())
	f.setGold(t, ur.Price/10)
	buy(b, 3)
	check(0, 3, 3)
	checkDev175(t, f, b, 1, 0)
	list, err := blueprintList(ctx, f.g.DB.Queries, id, time.Now())
	must(t, err)
	if list.GetDailyCatchupStrengthen() != 3 || list.GetDailyCatchupStrengthenUr() != 3 || len(list.GetBlueprintList()) != 3 {
		t.Fatal("login catch-up counts or ships")
	}
	// Beyond the discounts the exact cost exceeds any uint32 balance.
	full := blueprintDiscountSSR[len(blueprintDiscountSSR)-1][0]
	must(t, f.g.DB.SaveBlueprintState(ctx, db.SaveBlueprintStateParams{CommanderID: id, PursueDay: blueprintPursueDay(time.Now()), Pursued: full, PursuedUr: 3}))
	f.setGold(t, ssr.Price)
	buy(a, uint32(math.MaxUint32)/ssr.Price+1)
	check(ssr.Price, full, 3)
	checkDev175(t, f, a, 1, ssr.itemExp())
	must(t, f.g.DB.SaveBlueprintState(ctx, db.SaveBlueprintStateParams{CommanderID: id, PursueDay: blueprintPursueDay(time.Now()), Pursued: math.MaxUint32, PursuedUr: 3}))
	buy(a, 1)
	check(ssr.Price, math.MaxUint32, 3)
	checkDev175(t, f, a, 1, ssr.itemExp())
}
