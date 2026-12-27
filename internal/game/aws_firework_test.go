package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 49 (2026-12-08): the 2024 fireworks (92, 5186) and their PT page (5185).

const (
	fwAct  = 5186
	fwPT   = 5185
	fwRes  = 391
	fwCost = 350
)

func fwResource(t *testing.T, game *Game, commander uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ResourceID == fwRes {
			return row.Amount
		}
	}
	return 0
}

func TestFireworkUnlockCostsAndCounts(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, fwAct)
	openForTest(t, fwPT)
	rule, ok := fireworkRuleOf(activityConfigs[fwAct])
	if !ok || rule.resource != fwRes || rule.cost != fwCost || len(rule.all) != 14 {
		t.Fatalf("rule %+v ok=%v", rule, ok)
	}
	fire := func(item uint32) {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(fwAct, 1, item, 0)); err != nil {
			t.Fatal(err)
		}
	}
	fire(rule.all[0]) // no resource: refused
	if st := state(t, game, player.ID, fwAct); len(st.Data1List) != 0 {
		t.Fatalf("unlocked without paying: %+v", st)
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error { return tx.AddResource(fwRes, 1000) }); err != nil {
		t.Fatal(err)
	}
	fire(99999) // not one of them
	fire(rule.all[0])
	fire(rule.all[0]) // once
	fire(rule.all[1])
	if got := fwResource(t, game, player.ID); got != 1000-2*fwCost {
		t.Fatalf("resource %d, want %d", got, 1000-2*fwCost)
	}
	if st := state(t, game, player.ID, fwAct); !slices.Equal(st.Data1List, rule.all[:2]) {
		t.Fatalf("unlocked %v", st.Data1List)
	}
	if st := state(t, game, player.ID, fwPT); st.Data1 != 2 {
		t.Fatalf("the PT page counts %d, want 2", st.Data1)
	}
	info := activityPTInfo(t, game, player, fwAct)
	// 补丁 78: data1 is the makes left, day 1 gives 2 and both are used
	if info.GetData1() != 0 || len(info.GetData1List()) != 2 {
		t.Fatalf("page: data1 %d list %v, want 0 makes left", info.GetData1(), info.GetData1List())
	}
	// the PT page's first threshold (2 fireworks) is claimable, the next is not
	if err := game.handleActivityOperation(client, ops(fwPT, 1, 2, 0)); err != nil {
		t.Fatal(err)
	}
	if st := state(t, game, player.ID, fwPT); !slices.Equal(st.Data1List, []uint32{2}) {
		t.Fatalf("threshold 2 not claimed: %+v", st)
	}
	if err := game.handleActivityOperation(client, ops(fwPT, 1, 4, 0)); err != nil {
		t.Fatal(err)
	}
	if st := state(t, game, player.ID, fwPT); slices.Contains(st.Data1List, 4) {
		t.Fatalf("threshold 4 claimed with 2 fireworks: %+v", st)
	}
}

// a firework a reward gives unlocks itself, free, and twice is harmless
func TestFireworkFromAReward(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, fwAct)
	openForTest(t, fwPT)
	rule, _ := fireworkRuleOf(activityConfigs[fwAct])
	for range 2 {
		if err := game.tx(context.Background(), client, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, rule.all[3], 1)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	if st := state(t, game, player.ID, fwAct); !slices.Equal(st.Data1List, []uint32{rule.all[3]}) {
		t.Fatalf("unlocked %v", st.Data1List)
	}
	if st := state(t, game, player.ID, fwPT); st.Data1 != 1 {
		t.Fatalf("the PT page counts %d, want 1", st.Data1)
	}
}
