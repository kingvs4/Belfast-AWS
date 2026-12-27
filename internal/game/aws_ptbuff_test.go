package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 14 (夜班修复窗口 2026-12-07): type 74 PT pages. Activity 802 earns resource
// 3001 (synchronize_ark); targets 100, 300, ...

const ptbActivity = 802

func ptbGain(t *testing.T, game *Game, commander, resource, amount uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.AddResource(resource, amount) }); err != nil {
		t.Fatal(err)
	}
}

func ptbSpend(t *testing.T, game *Game, commander, resource, amount uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.SpendResource(resource, amount) }); err != nil {
		t.Fatal(err)
	}
}

func TestPTBuffRowsAreHealthy(t *testing.T) {
	fullManualFixture(t)
	resources, err := gamedata.Table[struct{ Name string `json:"name"` }]("player_resource")
	if err != nil {
		t.Fatal(err)
	}
	eligible, total := 0, 0
	for id, config := range activityConfigs {
		if config.Type != activityTypePTBuff {
			continue
		}
		total++
		pt, ok := ptBuffEligible(config)
		if !ok {
			continue
		}
		eligible++
		if _, isRes := resources[pt.PT]; pt.Type == ptKindResource && !isRes {
			t.Errorf("activity %d: pt %d is not a player_resource", id, pt.PT)
		}
		if !slices.IsSorted(pt.Target) {
			t.Errorf("activity %d: targets not ascending", id)
		}
		for i, drop := range pt.DropClient {
			// 4964's first drop is [24, 142, 0]: a type the server doesn't store,
			// with no count; its claim is refused (known, see 未验证项)
			if (len(drop) != 3 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0) && !(id == 4964 && i == 0) {
				t.Errorf("activity %d: drop %d is %v", id, i, drop)
			}
		}
	}
	if total < 124 || eligible < 90 {
		t.Fatalf("%d type 74 activities, %d implemented", total, eligible)
	}
	t.Logf("type 74: %d activities, %d implemented", total, eligible)
}

func TestPTBuffCountsGainsWhileRunningAndClaimsInOrder(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[ptbActivity]
	pt, ok := ptBuffEligible(config)
	if !ok || pt.PT != 3001 || pt.Target[0] != 100 || pt.Target[1] != 300 {
		t.Fatalf("activity %d: %+v ok=%v", ptbActivity, pt, ok)
	}
	claim := func(cmd, arg1 uint32) { t.Helper(); _ = game.handleActivityOperation(client, ops(ptbActivity, cmd, arg1, 0)) }

	ptbGain(t, game, player.ID, 3001, 500) // closed: nothing counts
	if got := state(t, game, player.ID, ptbActivity).Data1; got != 0 {
		t.Fatalf("a closed activity counted %d", got)
	}
	openForTest(t, ptbActivity)
	ptbGain(t, game, player.ID, 3001, 99)
	ptbGain(t, game, player.ID, 3003, 1000) // another resource
	ptbSpend(t, game, player.ID, 3001, 50)  // spending doesn't lower it
	if info := activityPTInfo(t, game, player, ptbActivity); info.GetData1() != 99 {
		t.Fatalf("SC_11200 data1 %d, want 99", info.GetData1())
	}
	claim(1, 100) // short by one
	if len(state(t, game, player.ID, ptbActivity).Data1List) != 0 {
		t.Fatal("claimed at 99 of 100")
	}
	ptbGain(t, game, player.ID, 3001, 1)
	claim(1, 100)
	st := state(t, game, player.ID, ptbActivity)
	if !slices.Equal(st.Data1List, []uint32{100}) || st.Data1 != 100 {
		t.Fatalf("after the first claim %+v", st)
	}
	claim(1, 100) // twice
	if len(state(t, game, player.ID, ptbActivity).Data1List) != 1 {
		t.Fatal("claimed the same threshold twice")
	}
	claim(1, 300) // not enough yet
	ptbGain(t, game, player.ID, 3001, 600)
	claim(4, 500) // all of 300 and 500 not taken yet
	if got := state(t, game, player.ID, ptbActivity).Data1List; !slices.Equal(got, []uint32{100, 300, 500}) {
		t.Fatalf("after the batch claim %v", got)
	}
	claim(1, 7) // not a threshold
	claim(2, 100)
	claim(3, 100)
	claim(5, 100)
	if got := state(t, game, player.ID, ptbActivity).Data1List; len(got) != 3 {
		t.Fatalf("cmd 2/3/5 or a bad threshold changed the claims: %v", got)
	}
}

// 补丁 88: the buff pages (5308, 50806) count and claim like the others now;
// their training is aws_ptbufftrain_test.go.
func TestPTBuffBossLinkedAndBuffPagesCount(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	if _, ok := ptBuffEligible(activityConfigs[4916]); !ok { // boss link: counted like the others
		t.Fatal("the boss-linked PT page 4916 must be implemented")
	}
	for _, id := range []uint32{5308, 50806} { // buff groups
		config, ok := activityConfigs[id]
		if !ok || config.Type != activityTypePTBuff {
			t.Fatalf("activity %d is not type 74", id)
		}
		if _, ok := ptBuffEligible(config); !ok {
			t.Fatalf("activity %d must be implemented", id)
		}
		openForTest(t, id)
		pt := eventPtConfigs[config.ConfigID]
		ptbGain(t, game, player.ID, pt.PT, pt.Target[0])
		_ = game.handleActivityOperation(client, ops(id, 1, pt.Target[0], 0))
		if got := state(t, game, player.ID, id).Data1List; !slices.Equal(got, []uint32{pt.Target[0]}) {
			t.Fatalf("activity %d: claims %v", id, got)
		}
	}
}
