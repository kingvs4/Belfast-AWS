package game

import (
	"math"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 134: the Dossier auto-deploy (worldbossbattle.go) from its requests,
// CS_34523 starting it and CS_34525 ending it, which no test sent before, and
// autoBattles, whose ceiling hp+highest-1 wrapped in uint32: the highest
// damage is the client's (any enemy's damage_taken), so near 2^32 it gave 0
// battles for no oil where the client (math.ceil) counts 1. The data:
// joint_boss_oil_consume 0, 40, 20 x2, 10 x4, 5 x8, 1 x40, 0 (57 values,
// 200 in all), past_joint_boss_autofight_time 900s, the stop's clock slack
// 5s. The tests put the boss up in world_bosses directly (wb133Edit) and look
// at it and the oil; replies can't be read.

// wb134Up puts a Dossier boss up for the commander: hp left, battles fought,
// the highest damage of one battle.
func wb134Up(t *testing.T, g *Game, id, template, hp, fought, highest uint32) {
	t.Helper()
	wb133Edit(t, g, id, func(b *worldBoss) {
		b.clearSelfBoss()
		b.BossTemplateID, b.BossLv, b.BossHp = template, 15, hp
		b.BossLastTime = serverNow().Unix() + 3600
		b.BossFightCount, b.AutoFightMaxDamage = fought, highest
	})
}

func wb134Start(t *testing.T, g *Game, c *connection.Client, boss uint32) {
	t.Helper()
	must(t, g.handleWorldBossAutoBattle(c, &protobuf.CS_34523{BossId: proto.Uint32(boss)}))
}

func wb134Stop(t *testing.T, g *Game, c *connection.Client, boss uint32) {
	t.Helper()
	must(t, g.handleWorldBossStopAutoBattle(c, &protobuf.CS_34525{BossId: proto.Uint32(boss)}))
}

func wb134Oil(t *testing.T, g *Game, id uint32) uint32 {
	t.Helper()
	return resourceAmount(t, g, id, ResourceOil)
}

func TestWB134Data(t *testing.T) {
	fullManualFixture(t)
	var sum uint32
	for _, oil := range worldBossOil {
		sum += oil
	}
	if len(worldBossOil) != 57 || sum != 200 || worldBossOil[0] != 0 || worldBossOil[1] != 40 || worldBossOil[56] != 0 || worldBossAutoTime != 900 {
		t.Fatalf("gameset: oil %v (sum %d), auto %d", worldBossOil, sum, worldBossAutoTime)
	}
}

func TestWB134AutoBattles(t *testing.T) {
	fullManualFixture(t)
	check := func(name string, hp, fought, highest, count, oil uint32) {
		t.Helper()
		b := &worldBoss{}
		b.BossHp, b.BossFightCount, b.AutoFightMaxDamage = hp, fought, highest
		if gotCount, gotOil := b.autoBattles(); gotCount != count || gotOil != oil {
			t.Fatalf("%s: %d battles, %d oil (want %d, %d)", name, gotCount, gotOil, count, oil)
		}
	}
	check("ceiling", 1000, 1, 300, 4, 40+20+20+10)
	check("exact", 900, 1, 300, 3, 40+20+20)
	check("one", 1000, 1, 5000, 1, 40)
	check("first free", 3, 0, 1, 3, 0+40+20)
	check("no damage counts as 1", 2, 0, 0, 2, 40)
	check("dead", 0, 3, 300, 0, 0)
	check("last value", 10, 60, 1, 10, 0)
	// the highest damage near 2^32: still one battle, as the client counts
	check("max damage", 1000, 1, math.MaxUint32, 1, 40)
	check("max damage, max hp", math.MaxUint32, 1, math.MaxUint32, 1, 40)
	check("near max", 1000, 2, math.MaxUint32-500, 1, 20)
}

func TestWB134Start(t *testing.T) {
	g, c, id := wb133Client(t)
	refused := func(name string, oil uint32) {
		t.Helper()
		if b := wb133Boss(t, g, id); b.AutoFightFinishTime != 0 || wb134Oil(t, g, id) != oil {
			t.Fatalf("%s: finish %d, oil %d (want 0, %d)", name, b.AutoFightFinishTime, wb134Oil(t, g, id), oil)
		}
	}
	setOil(t, g, id, 1000)
	wb134Start(t, g, c, id) // nothing summoned
	refused("nothing", 1000)
	// not a Dossier boss
	wb134Up(t, g, id, wb133Stopped, 1000, 1, 300)
	wb134Start(t, g, c, id)
	refused("not dossier", 1000)
	// no battle fought, no damage dealt
	wb134Up(t, g, id, wb133Archive, 1000, 0, 300)
	wb134Start(t, g, c, id)
	refused("no battle", 1000)
	wb134Up(t, g, id, wb133Archive, 1000, 1, 0)
	wb134Start(t, g, c, id)
	refused("no damage", 1000)
	// killed, expired
	wb134Up(t, g, id, wb133Archive, 0, 1, 300)
	wb134Start(t, g, c, id)
	refused("killed", 1000)
	wb134Up(t, g, id, wb133Archive, 1000, 1, 300)
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossLastTime = serverNow().Unix() - 1 })
	wb134Start(t, g, c, id)
	refused("expired", 1000)
	// someone else's boss
	wb134Up(t, g, id, wb133Archive, 1000, 1, 300)
	wb134Start(t, g, c, id+1)
	refused("other boss", 1000)
	// too little oil: 4 battles from the 2nd, 90
	setOil(t, g, id, 89)
	wb134Start(t, g, c, id)
	refused("no oil", 89)
	setOil(t, g, id, 1000)
	before := serverNow().Unix()
	wb134Start(t, g, c, id)
	b := wb133Boss(t, g, id)
	if oil := wb134Oil(t, g, id); oil != 910 || b.AutoFightFinishTime < before+900 || b.AutoFightFinishTime > serverNow().Unix()+900 ||
		b.BossHp != 1000 || b.BossFightCount != 1 {
		t.Fatalf("started: oil %d, %+v", oil, b.WorldBoss)
	}
	// already running
	wb134Start(t, g, c, id)
	if b2 := wb133Boss(t, g, id); wb134Oil(t, g, id) != 910 || b2.AutoFightFinishTime != b.AutoFightFinishTime {
		t.Fatalf("again: oil %d, finish %d", wb134Oil(t, g, id), b2.AutoFightFinishTime)
	}
	// a manual battle is refused while it runs (with a ship of the
	// commander's, so only the auto-deploy check refuses it)
	ship := addManualFixtureShip(t, g, id, 20)
	must(t, g.beginWorldBoss(c, &protobuf.CS_40001{Data: proto.Uint32(id), ShipIdList: []uint32{ship.ID}}))
	if b2 := wb133Boss(t, g, id); b2.BossFightCount != 1 || wb134Oil(t, g, id) != 910 {
		t.Fatalf("manual while auto: %+v, oil %d", b2.WorldBoss, wb134Oil(t, g, id))
	}
	// the highest damage near 2^32: one battle, the 2nd's 40 oil
	wb134Up(t, g, id, wb133Archive, 1000, 1, math.MaxUint32)
	wb134Start(t, g, c, id)
	if b := wb133Boss(t, g, id); wb134Oil(t, g, id) != 870 || b.AutoFightFinishTime == 0 {
		t.Fatalf("max damage: oil %d, finish %d", wb134Oil(t, g, id), b.AutoFightFinishTime)
	}
	// the same manual battle with no auto-deploy running: the 2nd battle, 40 oil
	wb134Up(t, g, id, wb133Archive, 1000, 1, 300)
	must(t, g.beginWorldBoss(c, &protobuf.CS_40001{Data: proto.Uint32(id), ShipIdList: []uint32{ship.ID}}))
	if b := wb133Boss(t, g, id); b.BossFightCount != 2 || wb134Oil(t, g, id) != 830 {
		t.Fatalf("manual: %+v, oil %d", b.WorldBoss, wb134Oil(t, g, id))
	}
}

func TestWB134Stop(t *testing.T) {
	g, c, id := wb133Client(t)
	setOil(t, g, id, 1000)
	unchanged := func(name string, want *worldBoss) {
		t.Helper()
		if b := wb133Boss(t, g, id); b.WorldBoss != want.WorldBoss || wb134Oil(t, g, id) != 1000 {
			t.Fatalf("%s: %+v, oil %d (want %+v)", name, b.WorldBoss, wb134Oil(t, g, id), want.WorldBoss)
		}
	}
	wb134Stop(t, g, c, id) // nothing summoned
	unchanged("nothing", wb133Boss(t, g, id))
	// not running
	wb134Up(t, g, id, wb133Archive, 1000, 1, 300)
	wb134Stop(t, g, c, id)
	unchanged("not running", wb133Boss(t, g, id))
	// someone else's boss
	wb133Edit(t, g, id, func(b *worldBoss) { b.AutoFightFinishTime = serverNow().Unix() + 600 })
	snapshot := wb133Boss(t, g, id)
	wb134Stop(t, g, c, id+1)
	unchanged("other boss", snapshot)
	// stopped early: nothing dealt, the oil lost (no refund)
	wb134Stop(t, g, c, id)
	if b := wb133Boss(t, g, id); b.AutoFightFinishTime != 0 || b.BossHp != 1000 || b.BossFightCount != 1 || b.BossDamage != 0 || wb134Oil(t, g, id) != 1000 {
		t.Fatalf("early: %+v, oil %d", b.WorldBoss, wb134Oil(t, g, id))
	}
	// time up (within the clock slack): killed in 4 battles
	wb133Edit(t, g, id, func(b *worldBoss) { b.AutoFightFinishTime = serverNow().Unix() + 3 })
	wb134Stop(t, g, c, id)
	if b := wb133Boss(t, g, id); b.AutoFightFinishTime != 0 || b.BossHp != 0 || b.BossFightCount != 5 || b.BossDamage != 1000 || b.SelfBossLv != 1 || wb134Oil(t, g, id) != 1000 {
		t.Fatalf("time up: %+v, oil %d", b.WorldBoss, wb134Oil(t, g, id))
	}
	// just past the slack: still early
	wb134Up(t, g, id, wb133Archive, 1000, 1, 300)
	wb133Edit(t, g, id, func(b *worldBoss) { b.AutoFightFinishTime = serverNow().Unix() + 60 })
	wb134Stop(t, g, c, id)
	if b := wb133Boss(t, g, id); b.AutoFightFinishTime != 0 || b.BossHp != 1000 || b.BossFightCount != 1 {
		t.Fatalf("past slack: %+v", b.WorldBoss)
	}
	// time long up, boss already dead: only cleared
	wb134Up(t, g, id, wb133Archive, 0, 2, 300)
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossDamage, b.AutoFightFinishTime = 1000, serverNow().Unix()-100 })
	wb134Stop(t, g, c, id)
	if b := wb133Boss(t, g, id); b.AutoFightFinishTime != 0 || b.BossFightCount != 2 || b.BossDamage != 1000 {
		t.Fatalf("dead: %+v", b.WorldBoss)
	}
	// the highest damage near 2^32: killed in one battle
	wb134Up(t, g, id, wb133Archive, 1000, 1, math.MaxUint32)
	wb133Edit(t, g, id, func(b *worldBoss) { b.AutoFightFinishTime = serverNow().Unix() - 1 })
	wb134Stop(t, g, c, id)
	if b := wb133Boss(t, g, id); b.AutoFightFinishTime != 0 || b.BossHp != 0 || b.BossFightCount != 2 || b.BossDamage != 1000 {
		t.Fatalf("max damage: %+v", b.WorldBoss)
	}
}
