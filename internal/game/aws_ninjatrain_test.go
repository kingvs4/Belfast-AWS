package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 47 (2026-12-08): the ninja training (type 107, 5099), activityninjatrain.go.

const (
	ntAct = 5099
	ntPT  = 59507
)

func ntGive(t *testing.T, game *Game, client *connection.Client, amount uint32) {
	t.Helper()
	if err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, ntPT, amount)})
	}); err != nil {
		t.Fatal(err)
	}
}

func ntTrain(game *Game, client *connection.Client, attribute, phase uint32) ([]*protobuf.DROPINFO, error) {
	var awards []*protobuf.DROPINFO
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		var err error
		req := ops(ntAct, 2, attribute, 0)
		req.ArgList = []uint32{phase}
		awards, err = tx.ninjaTrain(activityConfigs[ntAct], req)
		return err
	})
	return awards, err
}

func TestNinjaTrainData(t *testing.T) {
	fullManualFixture(t)
	row, ok := ninjaRowOf(activityConfigs[ntAct])
	if !ok || row.Pt != ntPT || len(row.Target) != 5 || len(row.RewardDisplay) != 10 {
		t.Fatalf("row %+v ok=%v", row, ok)
	}
	if _, ok := ninjaRowOf(activityConfigs[1]); ok {
		t.Fatal("another activity has the training")
	}
}

func TestNinjaTrainFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[ntAct]
	project := func() (db.CommanderActivity, []uint32) {
		t.Helper()
		state, err := activityState(context.Background(), game.DB.Queries, player.ID, config)
		if err != nil {
			t.Fatal(err)
		}
		phases, ok, err := ninjaProject(context.Background(), game.DB.Queries, player.ID, config, &state)
		if err != nil || !ok {
			t.Fatalf("projection ok=%v err=%v", ok, err)
		}
		return state, phases
	}
	if state, phases := project(); state.Data1 != 0 || !slices.Equal(state.Data1List, []uint32{0, 0, 0, 0, 0}) || len(phases) != 0 {
		t.Fatalf("a new commander: %+v %v", state, phases)
	}
	if _, err := ntTrain(game, client, 1, 1); !refused(err) {
		t.Fatalf("with no PT: %v", err)
	}
	ntGive(t, game, client, 1500)
	gold := func() uint32 {
		rows, err := game.DB.ListResources(context.Background(), player.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ResourceID == ResourceGold {
				return row.Amount
			}
		}
		return 0
	}
	before := gold()
	if awards, err := ntTrain(game, client, 2, 1); err != nil || before+500 != gold() || len(awards) == 0 {
		t.Fatalf("the first level: %v gold %d -> %d err=%v", awards, before, gold(), err)
	}
	if state, phases := project(); state.Data1 != 1200 || !slices.Equal(state.Data1List, []uint32{0, 1, 0, 0, 0}) || !slices.Equal(phases, []uint32{1}) {
		t.Fatalf("after one level: pt %d levels %v phases %v", state.Data1, state.Data1List, phases)
	}
	if _, err := ntTrain(game, client, 2, 1); !refused(err) {
		t.Fatalf("a repeated phase: %v", err)
	}
	if _, err := ntTrain(game, client, 6, 2); !refused(err) {
		t.Fatalf("an attribute that does not exist: %v", err)
	}
	if _, err := ntTrain(game, client, 2, 2); err != nil { // the second level costs 500
		t.Fatal(err)
	}
	if state, phases := project(); state.Data1 != 700 || !slices.Equal(state.Data1List, []uint32{0, 2, 0, 0, 0}) || !slices.Equal(phases, []uint32{1, 2}) {
		t.Fatalf("after two: pt %d levels %v phases %v", state.Data1, state.Data1List, phases)
	}
	if _, err := ntTrain(game, client, 2, 3); !refused(err) {
		t.Fatalf("a third level: %v", err)
	}
	if state, _ := project(); state.Data1 != 700 {
		t.Fatalf("a refusal spent PT: %d", state.Data1)
	}
	if _, err := ntTrain(game, client, 1, 9); !refused(err) {
		t.Fatalf("a wrong phase: %v", err)
	}
	if err := game.ninjaTrainOperation(client, config, ops(ntAct, 1, 0, 0)); err != nil {
		t.Fatal(err) // cmd 1 is answered with a refusal, not an error
	}
}
