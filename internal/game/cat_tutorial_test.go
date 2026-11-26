package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func catTutorialFixture(t *testing.T) (*Game, db.Commander) {
	t.Helper()
	game, player, _ := newServerFixture(t)
	ctx := context.Background()
	if err := game.DB.CreateMeowfficerState(ctx, player.ID); err != nil {
		t.Fatal(err)
	}
	if err := game.DB.SetMeowfficerReserve(ctx, db.SetMeowfficerReserveParams{CommanderID: player.ID, ReserveCount: 1, ReserveTotal: 1, ReserveDay: 100}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint32{30002, 90006, 90007} {
		if err := game.DB.AddStory(ctx, db.AddStoryParams{CommanderID: player.ID, StoryID: id}); err != nil {
			t.Fatal(err)
		}
	}
	oldPools, oldCandidates, oldTimes, oldCount := meowfficerPools, meowfficerCandidates, meowfficerTimes, meowfficerBoxCount
	t.Cleanup(func() {
		meowfficerPools, meowfficerCandidates, meowfficerTimes, meowfficerBoxCount = oldPools, oldCandidates, oldTimes, oldCount
	})
	meowfficerPools = map[uint32]meowfficerBoxPool{2: {ID: 2, UseItem: 20012, Number: 1}}
	meowfficerCandidates = map[uint32][]uint32{2: {31011}}
	meowfficerTimes = map[uint32]uint32{31011: 3600}
	meowfficerBoxCount = 10
	return game, player
}

func TestCatTutorialFirstTrainingImmediatelyCompletes(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	if err := game.DB.AddItem(ctx, db.AddItemParams{CommanderID: player.ID, ItemID: 20012, Count: 1}); err != nil {
		t.Fatal(err)
	}
	if err := game.handleTrainMeowfficerBox(&connection.Client{CommanderID: player.ID}, &protobuf.CS_25002{Boxid: proto.Uint32(2)}); err != nil {
		t.Fatal(err)
	}
	boxes, err := game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if err != nil || len(boxes) != 1 || boxes[0].FinishTime != boxes[0].BeginTime {
		t.Fatalf("first tutorial box: %v %v", boxes, err)
	}
	done, err := game.DB.HasCatTutorial(ctx, player.ID)
	if err != nil || !done {
		t.Fatalf("one-time marker: %v %v", done, err)
	}
}

func TestCatTutorialSecondBoxKeepsNormalDuration(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	if err := game.DB.AddItem(ctx, db.AddItemParams{CommanderID: player.ID, ItemID: 20012, Count: 2}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := game.handleTrainMeowfficerBox(client, &protobuf.CS_25002{Boxid: proto.Uint32(2)}); err != nil {
			t.Fatal(err)
		}
	}
	boxes, err := game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if err != nil || len(boxes) != 2 || boxes[1].FinishTime-boxes[1].BeginTime != 3600 {
		t.Fatalf("ordinary second box accelerated: %v %v", boxes, err)
	}
}

func TestCatTutorialRecoveryOfExistingStuckBoxIsIdempotent(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	if err := game.DB.CreateMeowfficerBox(ctx, db.CreateMeowfficerBoxParams{CommanderID: player.ID, BoxID: 1, PoolID: 2, TemplateID: 31011, BeginTime: 100, FinishTime: 3700}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := game.DB.InTx(ctx, func(q *db.Queries) error { return recoverFirstCatTutorial(ctx, q, player.ID, 200) }); err != nil {
			t.Fatal(err)
		}
	}
	boxes, err := game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if err != nil || boxes[0].FinishTime != 100 {
		t.Fatalf("recovery: %v %v", boxes, err)
	}
	if err := game.DB.SetMeowfficerBoxTimes(ctx, db.SetMeowfficerBoxTimesParams{CommanderID: player.ID, BoxID: 1, BeginTime: 210, FinishTime: 3810}); err != nil {
		t.Fatal(err)
	}
	if err := game.DB.InTx(ctx, func(q *db.Queries) error { return recoverFirstCatTutorial(ctx, q, player.ID, 211) }); err != nil {
		t.Fatal(err)
	}
	boxes, _ = game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if boxes[0].FinishTime != 3810 {
		t.Fatal("marker allowed another acceleration")
	}
}

func TestCatTutorialLaterGuideAndOtherCommanderNotEligible(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	if err := game.DB.AddStory(ctx, db.AddStoryParams{CommanderID: player.ID, StoryID: 90008}); err != nil {
		t.Fatal(err)
	}
	ok, err := firstCatTutorialEligible(ctx, game.DB.Queries, player.ID, true)
	if err != nil || ok {
		t.Fatalf("later guide eligible: %v %v", ok, err)
	}
	ok, err = firstCatTutorialEligible(ctx, game.DB.Queries, 999, true)
	if err != nil || ok {
		t.Fatalf("other commander eligible: %v %v", ok, err)
	}
}

func TestCatTutorialOrdinaryFirstBoxWithoutGuideKeepsDuration(t *testing.T) {
	game, player, _ := newServerFixture(t)
	ctx := context.Background()
	oldPools, oldCandidates, oldTimes, oldCount := meowfficerPools, meowfficerCandidates, meowfficerTimes, meowfficerBoxCount
	t.Cleanup(func() {
		meowfficerPools, meowfficerCandidates, meowfficerTimes, meowfficerBoxCount = oldPools, oldCandidates, oldTimes, oldCount
	})
	meowfficerPools = map[uint32]meowfficerBoxPool{2: {ID: 2, UseItem: 20012, Number: 1}}
	meowfficerCandidates = map[uint32][]uint32{2: {31011}}
	meowfficerTimes = map[uint32]uint32{31011: 3600}
	meowfficerBoxCount = 10
	if err := game.DB.AddItem(ctx, db.AddItemParams{CommanderID: player.ID, ItemID: 20012, Count: 1}); err != nil {
		t.Fatal(err)
	}
	if err := game.handleTrainMeowfficerBox(&connection.Client{CommanderID: player.ID}, &protobuf.CS_25002{Boxid: proto.Uint32(2)}); err != nil {
		t.Fatal(err)
	}
	boxes, err := game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if err != nil || len(boxes) != 1 || boxes[0].FinishTime-boxes[0].BeginTime != 3600 {
		t.Fatalf("ordinary box accelerated: %v %v", boxes, err)
	}
	done, err := game.DB.HasCatTutorial(ctx, player.ID)
	if err != nil || done {
		t.Fatalf("ordinary box consumed tutorial marker: %v %v", done, err)
	}
}

func TestCatTutorialRefusedTrainingDoesNotConsumeMarker(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	if err := game.handleTrainMeowfficerBox(&connection.Client{CommanderID: player.ID}, &protobuf.CS_25002{Boxid: proto.Uint32(2)}); err != nil {
		t.Fatal(err)
	}
	boxes, err := game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if err != nil || len(boxes) != 0 {
		t.Fatalf("refused box created: %v %v", boxes, err)
	}
	done, err := game.DB.HasCatTutorial(ctx, player.ID)
	if err != nil || done {
		t.Fatalf("refusal consumed marker: %v %v", done, err)
	}
}

func TestCatTutorialAdditionalPurchaseNotEligible(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	if err := game.DB.SetMeowfficerReserve(ctx, db.SetMeowfficerReserveParams{CommanderID: player.ID, ReserveTotal: 2}); err != nil {
		t.Fatal(err)
	}
	ok, err := firstCatTutorialEligible(ctx, game.DB.Queries, player.ID, true)
	if err != nil || ok {
		t.Fatalf("additional purchases eligible: %v %v", ok, err)
	}
}

func TestCatTutorialRecoveryDoesNotShortenWrongPoolOrQueue(t *testing.T) {
	game, player := catTutorialFixture(t)
	ctx := context.Background()
	if err := game.DB.CreateMeowfficerBox(ctx, db.CreateMeowfficerBoxParams{CommanderID: player.ID, BoxID: 1, PoolID: 1, TemplateID: 31011, BeginTime: 100, FinishTime: 3700}); err != nil {
		t.Fatal(err)
	}
	if err := game.DB.InTx(ctx, func(q *db.Queries) error { return recoverFirstCatTutorial(ctx, q, player.ID, 200) }); err != nil {
		t.Fatal(err)
	}
	boxes, err := game.DB.ListMeowfficerBoxes(ctx, player.ID)
	if err != nil || boxes[0].FinishTime != 3700 {
		t.Fatalf("wrong pool shortened: %v %v", boxes, err)
	}
	done, err := game.DB.HasCatTutorial(ctx, player.ID)
	if err != nil || done {
		t.Fatalf("wrong pool consumed marker: %v %v", done, err)
	}
}
