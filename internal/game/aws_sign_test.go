package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 社区修复补丁 17 (2026-12-07): the manual sign-in (type 109), 5082:
// drops [2,54016,5] [2,54051,1] [2,54006,3].

const msActivity = 5082

func msItem(t *testing.T, game *Game, commander, item uint32) uint32 {
	t.Helper()
	list, err := bag(context.Background(), game.DB.Queries, commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range list.GetItemList() {
		if entry.GetId() == item {
			return entry.GetCount()
		}
	}
	return 0
}

// msStart opens activity id with a window that began daysAgo days ago.
func msStart(t *testing.T, id uint32, daysAgo int) {
	t.Helper()
	config := openForTest(t, id)
	now := time.Now()
	config.Time = gamedata.Window{Start: startOfDay(now).AddDate(0, 0, -daysAgo), End: now.AddDate(0, 0, 10)}
	activityConfigs[id] = config
}

func msOp(game *Game, client *connection.Client, id, cmd uint32, args ...uint32) {
	req := ops(id, cmd, 0, 0)
	req.ArgList = args
	_ = game.handleActivityOperation(client, req)
}

func TestManualSignRows(t *testing.T) {
	fullManualFixture(t)
	for _, id := range []uint32{5082, 5705} {
		row, ok := manualSignOf(activityConfigs[id])
		if !ok || len(row.DropDisplay) != 3 {
			t.Fatalf("activity %d: %+v ok=%v", id, row, ok)
		}
	}
	if _, ok := manualSignOf(activityConfigs[1]); ok {
		t.Fatal("a non manual sign activity matched")
	}
}

func TestManualSignThreeDays(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(msActivity)

	msStart(t, id, 0)            // day 1
	msOp(game, client, id, 2, 1) // nothing signed yet
	msOp(game, client, id, 1)
	msOp(game, client, id, 1) // once
	if st := state(t, game, player.ID, id); !slices.Equal(st.Data1List, []uint32{1}) || st.Data1 != 1 {
		t.Fatalf("day 1: %+v", st)
	}
	before := msItem(t, game, player.ID, 54016)
	msOp(game, client, id, 2, 2) // not the next drop
	msOp(game, client, id, 2, 1, 2)
	if msItem(t, game, player.ID, 54016) != before {
		t.Fatal("a wrong arg_list gave a drop")
	}
	msOp(game, client, id, 2, 1)
	if got := msItem(t, game, player.ID, 54016); got != before+5 {
		t.Fatalf("drop 1: 54016 %d -> %d", before, got)
	}
	msOp(game, client, id, 2, 1) // twice

	msStart(t, id, 1) // day 2
	msOp(game, client, id, 1)
	msOp(game, client, id, 2, 2)
	if msItem(t, game, player.ID, 54051) != 0 || mysteryInventory(t, game, player.ID, 54051) != 1 {
		t.Fatal("day 2 must give one T3 blueprint")
	}

	msStart(t, id, 2) // day 3
	msOp(game, client, id, 1)
	msOp(game, client, id, 2, 3)
	if got := msItem(t, game, player.ID, 54006); got != 3 {
		t.Fatalf("drop 3: 54006 %d", got)
	}
	msStart(t, id, 3) // day 4: past the table
	msOp(game, client, id, 1)
	if st := state(t, game, player.ID, id); !slices.Equal(st.Data1List, []uint32{1, 2, 3}) {
		t.Fatalf("signed past the last day: %v", st.Data1List)
	}
	msOp(game, client, id, 3) // not a command of it
	info := activityPTInfo(t, game, player, id)
	if !slices.Equal(info.GetData1List(), []uint32{1, 2, 3}) || !slices.Equal(info.GetData2List(), []uint32{1, 2, 3}) ||
		info.GetData1() != 3 || info.GetData2() != 3 || info.StrData1 != nil {
		t.Fatalf("SC_11200: %v", info)
	}
}

func TestManualSignCatchUpTakesSeveralAtOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(msActivity)
	msStart(t, id, 0)
	msOp(game, client, id, 1)
	msStart(t, id, 1)
	msOp(game, client, id, 1)
	msStart(t, id, 2)
	msOp(game, client, id, 1)
	msOp(game, client, id, 2, 1, 2, 3) // three signed days, three drops at once
	if msItem(t, game, player.ID, 54016) != 5 || msItem(t, game, player.ID, 54051) != 0 || mysteryInventory(t, game, player.ID, 54051) != 1 || msItem(t, game, player.ID, 54006) != 3 {
		t.Fatal("the three drops were not all given")
	}
}

// an activity with no start is read from today by the client: day 1
func TestManualSignWithoutStartIsDayOne(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, msActivity)
	msOp(game, client, msActivity, 1)
	if got := state(t, game, player.ID, msActivity).Data1List; !slices.Equal(got, []uint32{1}) {
		t.Fatalf("data1_list %v", got)
	}
}
