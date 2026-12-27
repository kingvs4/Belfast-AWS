package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 81: the boss battle event's normal stages (type 52, SYSTEM_ACT_BOSS 8)
// were settled as an empty success: no contribution PT, so the server-wide
// boss HP (activitybosses.go) never fell. 5178 is the 2024 春节 one
// (activity_event_worldboss 12): stages 1789001/2/3, EX 1789004, PT 2020,
// ticket 2021; wiki: 简单 30、普通 70、困难 120 a win.

const actBoss81 = 5178

var actBoss81Stages = []uint32{1789001, 1789002, 1789003}

func actBoss81Finish(t *testing.T, g *Game, client *connection.Client, shipID, stage, score uint32) {
	t.Helper()
	req := &protobuf.CS_40003{System: proto.Uint32(systemActBoss), Data: proto.Uint32(stage), Score: proto.Uint32(score),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(shipID), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)}}}
	if err := g.handleFinishStage(client, req); err != nil { // through the dispatch (battle.go)
		t.Fatal(err)
	}
}

// actBoss81Bonus is SC_11200's data1KeyValueList[list][stage]
func actBoss81Bonus(info *protobuf.ACTIVITYINFO, list, stage uint32) (uint32, bool) {
	for _, kv := range info.GetDate1KeyValueList() {
		if kv.GetKey() != list {
			continue
		}
		for _, v := range kv.GetValueList() {
			if v.GetKey() == stage {
				return v.GetValue(), true
			}
		}
	}
	return 0, false
}

func TestActBossConfigs(t *testing.T) {
	fullManualFixture(t)
	for _, id := range []uint32{4915, 5178, 5772, 50408, 51123} {
		config := activityConfigs[id]
		if config.Type != activityTypeBossBattleMark2 {
			t.Fatalf("%d is type %d", id, config.Type)
		}
		boss := activityWorldBossConfigs[config.ConfigID]
		if len(boss.NormalExpedition) != 3 || boss.DamageResource == 0 || boss.Ticket == 0 || boss.ExExpedition == 0 {
			t.Fatalf("%d: %+v", id, boss)
		}
		for _, stage := range boss.NormalExpedition {
			pool, ok := actBossPoolOf(boss, stage)
			if !ok || pool.count != 15 || !slices.Contains(pool.stages, stage) {
				t.Fatalf("%d stage %d: pool %+v %v", id, stage, pool, ok)
			}
			if _, known := expeditionTemplates[stage]; !known {
				t.Fatalf("%d stage %d is not in expedition_data_template", id, stage)
			}
		}
	}
	if b := activityWorldBossConfigs[12]; b.DamageResource != 2020 || b.Ticket != 2021 || !slices.Equal(b.NormalExpedition, actBoss81Stages) {
		t.Fatalf("config 12: %+v", b)
	}
}

func TestActBossBeginNeedsAnOpenNormalStage(t *testing.T) {
	g, p, _, _, _ := shipBossFixture(t, 805031)
	ctx, now := context.Background(), serverNow()
	if err := g.checkActBossBegin(ctx, p.ID, actBoss81Stages[0], now); !refused(err) {
		t.Fatalf("closed activity: %v", err)
	}
	openForTest(t, actBoss81)
	for _, stage := range actBoss81Stages {
		if err := g.checkActBossBegin(ctx, p.ID, stage, now); err != nil {
			t.Fatalf("stage %d: %v", stage, err)
		}
	}
	for _, stage := range []uint32{1789004, 1789005, 1729001, 101} { // EX, SP, another event's, not a boss stage
		if err := g.checkActBossBegin(ctx, p.ID, stage, now); !refused(err) {
			t.Fatalf("stage %d went through: %v", stage, err)
		}
	}
}

func TestActBossWinGivesContributionPT(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 805031)
	client := &connection.Client{CommanderID: p.ID}
	pt := func() uint32 { return resourceAmount(t, g, p.ID, 2020) }
	actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[2], scoreS) // closed: nothing
	if pt() != 0 {
		t.Fatalf("closed activity gave %d PT", pt())
	}
	openForTest(t, actBoss81)
	actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[1], scoreC) // a loss: nothing
	if pt() != 0 {
		t.Fatalf("a loss gave %d PT", pt())
	}
	for i, want := range []uint32{30, 70, 120} {
		before := pt()
		actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[i], scoreS)
		if got := pt() - before; got != want {
			t.Fatalf("stage %d gave %d PT, want %d", actBoss81Stages[i], got, want)
		}
	}
	state, err := activityState(context.Background(), g.DB.Queries, p.ID, activityConfigs[actBoss81])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(state.Data1List, actBoss81Stages) {
		t.Fatalf("data1_list %v, want the won stages %v", state.Data1List, actBoss81Stages)
	}
	actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[0], scoreS)
	state, _ = activityState(context.Background(), g.DB.Queries, p.ID, activityConfigs[actBoss81])
	if len(state.Data1List) != 3 {
		t.Fatalf("a stage won twice is listed twice: %v", state.Data1List)
	}
	counters, err := listTaskCounters(context.Background(), g.DB.Queries, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := counters[taskCounterKey{TaskSubWin, actBoss81Stages[0]}]; got != 2 {
		t.Fatalf("sub 20 counter of %d: %d, want 2 (tasks 19689/19690 list the stages)", actBoss81Stages[0], got)
	}
}

func TestActBossBonusAndTickets(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 805031)
	client := &connection.Client{CommanderID: p.ID}
	openForTest(t, actBoss81)
	stage := actBoss81Stages[1]
	bonus := func(list uint32) uint32 {
		t.Helper()
		info := activityPTInfo(t, g, p, actBoss81)
		if info.GetStrData1() != "" {
			t.Fatalf("raw state on the wire: %q", info.GetStrData1())
		}
		v, ok := actBoss81Bonus(info, list, stage)
		if !ok {
			t.Fatalf("list %d has no stage %d: %v", list, stage, info.GetDate1KeyValueList())
		}
		return v
	}
	if bonus(1) != 15 || bonus(2) != 0 {
		t.Fatalf("fresh: daily %d bought %d, want 15 / 0", bonus(1), bonus(2))
	}
	tickets := func() uint32 { return resourceAmount(t, g, p.ID, 2021) }
	trade := func(cmd uint32) {
		t.Helper()
		if err := g.handleActivityOperation(client, ops(actBoss81, cmd, stage, 0)); err != nil { // through the dispatch (activities.go)
			t.Fatal(err)
		}
	}
	trade(1) // no ticket: refused
	if bonus(2) != 0 {
		t.Fatal("a bonus bought without a ticket")
	}
	if _, _, err := g.commit(context.Background(), p.ID, func(tx *Tx) error { return tx.AddResource(2021, 2) }); err != nil {
		t.Fatal(err)
	}
	trade(2) // not an operation of the page
	if tickets() != 2 || bonus(2) != 0 {
		t.Fatalf("cmd 2: tickets %d bought %d", tickets(), bonus(2))
	}
	trade(1)
	if tickets() != 1 || bonus(2) != 1 {
		t.Fatalf("cmd 1: tickets %d bought %d, want 1 / 1", tickets(), bonus(2))
	}
	actBoss81Finish(t, g, client, surface.ID, stage, scoreS) // the bought one goes first
	if bonus(1) != 15 || bonus(2) != 0 {
		t.Fatalf("after a win: daily %d bought %d, want 15 / 0", bonus(1), bonus(2))
	}
	actBoss81Finish(t, g, client, surface.ID, stage, scoreS)
	if bonus(1) != 14 {
		t.Fatalf("after a second win: daily %d, want 14", bonus(1))
	}
	actBoss81Finish(t, g, client, surface.ID, stage, scoreC) // a loss takes none
	if bonus(1) != 14 {
		t.Fatalf("a loss took a bonus: %d", bonus(1))
	}
	if other, _ := actBoss81Bonus(activityPTInfo(t, g, p, actBoss81), 1, actBoss81Stages[0]); other != 15 {
		t.Fatalf("another stage's bonus %d, want 15 (each stage its own pool)", other)
	}
}
