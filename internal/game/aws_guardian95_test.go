package game

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 95: the guardians of the Otherworld lottery (50374, cmd 3): at most 4,
// none twice, each got by the draws of its pool; kept and sent as data2_list.

const guardianLottery = uint32(50374)

func guardianOp(t *testing.T, game *Game, client *connection.Client, cmd, arg1, arg2 uint32, list ...uint32) {
	t.Helper()
	req := &protobuf.CS_11202{
		ActivityId: proto.Uint32(guardianLottery), Cmd: proto.Uint32(cmd),
		Arg1: proto.Uint32(arg1), Arg2: proto.Uint32(arg2), ArgList: list,
	}
	if err := game.handleActivityOperation(client, req); err != nil {
		t.Fatal(err)
	}
}

func TestLotteryGuardianTable(t *testing.T) {
	fullManualFixture(t)
	if !guardianOn || len(guardians) != 15 {
		t.Fatalf("guardians on %v, %d rows", guardianOn, len(guardians))
	}
	for id := uint32(1); id <= 12; id++ {
		row := guardians[id]
		pool := 17 + (id-1)/4
		need := []uint32{10, 30, 70, 120}[(id-1)%4]
		if row.Type != guardianTypeLottery || row.Pool != pool || !slices.Equal(row.Gain, []uint32{pool, need}) || row.Buff == 0 {
			t.Errorf("guardian %d: %+v", id, row)
		}
	}
	for i, id := range []uint32{13, 14, 15} {
		row := guardians[id]
		base := uint32(i*4 + 1)
		if row.Type != guardianTypeLock || row.Pool != 17+uint32(i) || !slices.Equal(row.Gain, []uint32{base, base + 1, base + 2, base + 3}) {
			t.Errorf("guardian %d: %+v", id, row)
		}
	}
}

func TestLotteryGuardiansPicked(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	openForTest(t, guardianLottery)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.DB.AddResource(ctx, db.AddResourceParams{CommanderID: player.ID, ResourceID: lotCoin, Amount: 12000}); err != nil {
		t.Fatal(err)
	}
	picked := func(want ...uint32) {
		t.Helper()
		info := activityPTInfo(t, game, player, guardianLottery)
		if !slices.Equal(info.GetData2List(), want) || len(info.GetData1List()) != 0 {
			t.Fatalf("data2_list %v data1_list %v, want %v", info.GetData2List(), info.GetData1List(), want)
		}
		if info.GetData1() != 17 {
			t.Fatalf("the pool shown moved to %d", info.GetData1())
		}
	}
	// nothing drawn: nothing got
	guardianOp(t, game, client, 3, 0, 0, 1)
	picked()
	// 10 draws of pool 17 get guardian 1 only
	guardianOp(t, game, client, 1, 10, 17)
	guardianOp(t, game, client, 3, 0, 0, 1)
	picked(1)
	guardianOp(t, game, client, 3, 0, 0, 1, 2) // 2 needs 30
	guardianOp(t, game, client, 3, 0, 0, 5)    // pool 18 not drawn
	guardianOp(t, game, client, 3, 0, 0, 1, 1) // twice
	guardianOp(t, game, client, 3, 0, 0, 13)   // 2 3 4 not got
	guardianOp(t, game, client, 3, 0, 0, 99)   // no such guardian
	picked(1)
	// the whole pool: 1-4 and 13, at most 4 of them
	for range 11 {
		guardianOp(t, game, client, 1, 10, 17)
	}
	if got := resourceAmount(t, game, player.ID, lotCoin); got != 0 {
		t.Fatalf("coins after 120 draws: %d", got)
	}
	guardianOp(t, game, client, 3, 0, 0, 1, 2, 3, 4, 13)
	picked(1)
	guardianOp(t, game, client, 3, 0, 0, 13, 4, 3)
	picked(13, 4, 3)
	guardianOp(t, game, client, 3, 0, 0, 13, 4, 3, 9) // pool 19 not drawn
	picked(13, 4, 3)
	// an empty list takes them off
	guardianOp(t, game, client, 3, 0, 0)
	picked()
}
