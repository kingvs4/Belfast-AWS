package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 社区修复补丁 24 (2026-12-07): the type 74 PT pages counting sinkings (3), wins
// (4) and return skins bought (5), activityptcount.go.

const (
	ptcKills = 5053 // type 3, targets 100 250 ..
	ptcWins  = 5224 // type 4, targets 10 20 .., day unlock 1 2 ..
	ptcSkins = 5081 // type 5, targets 1..6
)

func ptcBattle(t *testing.T, game *Game, commander, kills uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.recordPTBattle(kills) }); err != nil {
		t.Fatal(err)
	}
}

func TestPTCountRowsAreHealthy(t *testing.T) {
	fullManualFixture(t)
	counts := map[uint32]int{}
	for id, config := range activityConfigs {
		pt, ok := ptBuffEligible(config)
		if !ok || pt.Type == ptKindResource {
			continue
		}
		counts[pt.Type]++
		if !slices.IsSorted(pt.Target) {
			t.Errorf("activity %d: targets not ascending", id)
		}
		for i, drop := range pt.DropClient {
			if len(drop) != 3 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0 {
				t.Errorf("activity %d: drop %d is %v", id, i, drop)
			}
		}
		if pt.Type == ptKindSkins {
			for _, shop := range ptSkinShops(config) {
				if _, ok := shopTemplate[shop]; !ok {
					t.Errorf("activity %d: skin goods %d is not in shop_template", id, shop)
				}
			}
		}
	}
	if counts[ptKindKills] != 9 || counts[ptKindWins] != 3 || counts[ptKindSkins] != 2 {
		t.Fatalf("implemented: %v, want 9 sinking, 3 win and 2 skin pages", counts)
	}
	for kind, id := range map[uint32]uint32{ptKindKills: ptcKills, ptKindWins: ptcWins, ptKindSkins: ptcSkins} {
		if pt, ok := ptBuffEligible(activityConfigs[id]); !ok || pt.Type != kind {
			t.Errorf("activity %d is not a type %d page: %+v", id, kind, pt)
		}
	}
	// 补丁 49: type 6 (the fireworks unlocked) is implemented, 5185 is the one page of it
	if pt, ok := ptBuffEligible(activityConfigs[5185]); !ok || pt.Type != ptKindFireworkCount {
		t.Errorf("activity 5185 is not a type 6 page: %+v", pt)
	}
	// 补丁 52: type 2 (the resource spent) is implemented, 51062 is its one page
	if pt, ok := ptBuffEligible(activityConfigs[51062]); !ok || pt.Type != ptKindSpend {
		t.Errorf("activity 51062 is not a type 2 page: %+v", pt)
	}
	// 补丁 102: type 7 (the votes cast) is implemented, 1110 is its one page
	// (aws_votept102_test.go); it was refused while the server took no vote
	if pt, ok := ptBuffEligible(activityConfigs[1110]); !ok || pt.Type != ptKindVotes {
		t.Errorf("activity 1110 is not a type 7 page: %+v", pt)
	}
	// 补丁 88: the buff pages train with cmd 3 now (aws_ptbufftrain_test.go)
	for _, id := range []uint32{5308, 50806} {
		if pt, ok := ptBuffEligible(activityConfigs[id]); !ok || pt.Type != 1 {
			t.Errorf("activity %d is not an implemented type 1 page: %+v ok=%v", id, pt, ok)
		}
	}
}

func TestPTBattleCountsEveryWonBattle(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, ptcKills)
	openForTest(t, ptcWins)
	// 5224 unlocks one stage a day from the event's start: here the first day
	wins := activityConfigs[ptcWins]
	// the start is today's midnight in the server's zone: an hour ago would be
	// yesterday between 00:00 and 01:00, and the second day would already be open
	today := time.Now().In(gamedata.Zone())
	wins.Time = gamedata.Window{Start: time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, gamedata.Zone()), End: time.Now().Add(7 * 24 * time.Hour)}
	activityConfigs[ptcWins] = wins

	ptcBattle(t, game, player.ID, 60)
	ptcBattle(t, game, player.ID, 0) // a win that sank nothing
	ptcBattle(t, game, player.ID, 45)
	if k, w := state(t, game, player.ID, ptcKills).Data1, state(t, game, player.ID, ptcWins).Data1; k != 105 || w != 3 {
		t.Fatalf("%d sunk, %d won; want 105 and 3", k, w)
	}
	// a page that is closed counts nothing, whatever the map
	if got := state(t, game, player.ID, 6006).Data1; got != 0 {
		t.Fatalf("closed page 6006 counted %d", got)
	}
	// the client's SC_11200 carries the count, and the event's start in data2
	if info := activityPTInfo(t, game, player, ptcKills); info.GetData1() != 105 {
		t.Fatalf("SC_11200 data1 %d", info.GetData1())
	}
	if info := activityPTInfo(t, game, player, ptcWins); info.GetData1() != 3 || info.GetData2() != uint32(wins.Time.Start.Unix()) {
		t.Fatalf("SC_11200 of the day-gated page: data1 %d data2 %d, want 3 and %d", info.GetData1(), info.GetData2(), wins.Time.Start.Unix())
	}

	// the claim is the type 74 one: short by 5 is refused, then in order
	claim := func(id, cmd, arg1 uint32) {
		t.Helper()
		_ = game.handleActivityOperation(client, ops(id, cmd, arg1, 0))
	}
	claim(ptcKills, 1, 250)
	if len(state(t, game, player.ID, ptcKills).Data1List) != 0 {
		t.Fatal("claimed 250 at 105")
	}
	claim(ptcKills, 1, 100)
	if got := state(t, game, player.ID, ptcKills).Data1List; !slices.Equal(got, []uint32{100}) {
		t.Fatalf("after the claim %v", got)
	}
	claim(ptcKills, 1, 100)
	if got := state(t, game, player.ID, ptcKills).Data1List; len(got) != 1 {
		t.Fatalf("claimed twice: %v", got)
	}
	// 10 wins pay the first stage at once, the second (20) waits for the next
	// day however many wins there are
	for range 40 {
		ptcBattle(t, game, player.ID, 0)
	}
	claim(ptcWins, 4, 20)
	claim(ptcWins, 1, 20)
	if len(state(t, game, player.ID, ptcWins).Data1List) != 0 {
		t.Fatalf("a locked day's stage was claimed: %v", state(t, game, player.ID, ptcWins).Data1List)
	}
	claim(ptcWins, 1, 10)
	if got := state(t, game, player.ID, ptcWins).Data1List; !slices.Equal(got, []uint32{10}) {
		t.Fatalf("first stage of the day-gated page: %v", got)
	}
}

func TestPTBattleCountsInARealBattle(t *testing.T) {
	g, p, surface, boss, fleet := shipBossFixture(t, 805031)
	openForTest(t, ptcWins)
	openForTest(t, ptcKills)

	finishBossBattle(t, g, p, surface, boss, fleet, 9000)
	if got := state(t, g, p.ID, ptcWins).Data1; got != 1 {
		t.Fatalf("a won campaign battle: %d wins", got)
	}
	finishBossBattle(t, g, p, surface, boss, fleet, 0) // the only ship is dead: lost
	if got := state(t, g, p.ID, ptcWins).Data1; got > 2 {
		t.Fatalf("%d wins after two battles", got)
	}
}

// a won daily stage counts too: its kill list and its win
func TestPTBattleCountsAWonDailyStage(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 805031)
	openForTest(t, ptcWins)
	openForTest(t, ptcKills)
	var stage uint32
	for id := range dailyStages {
		if _, ok := expeditionTemplates[id]; ok && (stage == 0 || id < stage) {
			stage = id
		}
	}
	if stage == 0 {
		t.Fatal("no daily stage")
	}
	client := &connection.Client{CommanderID: p.ID}
	finish := func(score uint32) {
		t.Helper()
		req := &protobuf.CS_40003{System: proto.Uint32(systemRoutine), Data: proto.Uint32(stage), Score: proto.Uint32(score),
			KillIdList: []uint32{1, 2, 3},
			Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(surface.ID), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)}}}
		if err := g.finishDaily(client, req); err != nil {
			t.Fatal(err)
		}
	}
	finish(scoreC) // a lost one: nothing
	if k, w := state(t, g, p.ID, ptcKills).Data1, state(t, g, p.ID, ptcWins).Data1; k != 0 || w != 0 {
		t.Fatalf("a lost daily stage counted: %d sunk, %d won", k, w)
	}
	finish(scoreS)
	if k, w := state(t, g, p.ID, ptcKills).Data1, state(t, g, p.ID, ptcWins).Data1; k != 3 || w != 1 {
		t.Fatalf("a won daily stage: %d sunk, %d won; want 3 and 1", k, w)
	}
}

func TestPTSkinPurchasesCountOnTheReturnSkinPages(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	config := openForTest(t, ptcSkins)
	openForTest(t, 5704)
	listed := ptSkinShops(config)
	if len(listed) < 100 || slices.Contains(ptSkinShops(activityConfigs[5704]), 0) {
		t.Fatalf("5081 lists %d goods", len(listed))
	}
	// a purchase through the shop: the first skin goods of the page the shop sells
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.AddResource(ResourceGem, 1000000) }); err != nil {
		t.Fatal(err)
	}
	bought := uint32(0)
	for _, id := range listed {
		if goods := shopTemplate[id]; goods.Genre != genreSkinShop {
			continue
		}
		_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			_, err := tx.buyGoods(id, 1, time.Now())
			return err
		})
		if err == nil {
			bought = id
			break
		}
	}
	if bought == 0 {
		t.Fatal("no return skin of 5081 could be bought in the fixture")
	}
	if got := state(t, game, player.ID, ptcSkins).Data1; got != 1 {
		t.Fatalf("one skin bought, 5081 counts %d", got)
	}
	wantOther := uint32(0)
	if slices.Contains(ptSkinShops(activityConfigs[5704]), bought) {
		wantOther = 1
	}
	if got := state(t, game, player.ID, 5704).Data1; got != wantOther {
		t.Fatalf("5704 counts %d, want %d (goods %d)", got, wantOther, bought)
	}
	// a skin that is not on the page counts for none
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.recordPTSkin(1) }); err != nil {
		t.Fatal(err)
	}
	if got := state(t, game, player.ID, ptcSkins).Data1; got != 1 {
		t.Fatalf("a goods not on the page counted: %d", got)
	}
	client := &connection.Client{CommanderID: player.ID}
	_ = game.handleActivityOperation(client, ops(ptcSkins, 1, 1, 0))
	if got := state(t, game, player.ID, ptcSkins).Data1List; !slices.Equal(got, []uint32{1}) {
		t.Fatalf("the first stage after one skin: %v", got)
	}
	_ = game.handleActivityOperation(client, ops(ptcSkins, 1, 2, 0))
	if got := state(t, game, player.ID, ptcSkins).Data1List; len(got) != 1 {
		t.Fatalf("the second stage with one skin: %v", got)
	}
}
