package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 34 (2026-12-07): the hot spring activities, type 91 and 100
// (activityspring.go). All eight are closed in activity_template; each test
// opens the one it uses (openForTest).

// springPairs is a CS_11202 kvargs1 of position, ship pairs.
func springPairs(pairs ...uint32) []*protobuf.KVDATA {
	var out []*protobuf.KVDATA
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, &protobuf.KVDATA{Key: proto.Uint32(pairs[i]), Value: proto.Uint32(pairs[i+1])})
	}
	return out
}

func springSend(game *Game, client *connection.Client, id, cmd uint32, pairs ...uint32) {
	req := ops(id, cmd, 0, 0)
	req.Kvargs1 = springPairs(pairs...)
	_ = game.handleActivityOperation(client, req)
}

// the eight rows, as the activity table has them
func TestSpringRules(t *testing.T) {
	fullManualFixture(t)
	want := map[uint32]springRule{
		5974: {Slots: 10}, 50132: {Slots: 10},
		5561: {Slots: 10}, 5787: {Slots: 10}, 50421: {Slots: 10},
		4981: {Slots: 6, Extra: 4, Coin: 59486, Cost: 1},
		6030: {Slots: 6, Extra: 4, Coin: 65749, Cost: 1}, // config_data names 59486 (4981's coin), its own is 65749
		5409: {Slots: 6, Extra: 4, Coin: 59593, Cost: 1},
	}
	for id, rule := range want {
		got, ok := springRuleOf(activityConfigs[id])
		if !ok || got != rule {
			t.Fatalf("activity %d: %+v ok=%v, want %+v", id, got, ok, rule)
		}
	}
	if _, ok := springRuleOf(activityConfigs[1]); ok {
		t.Fatal("a non hot spring activity matched")
	}
}

// type 100's config_data starts with the mood bonus and the position count:
// they are not task ids (task 1 and task 10 are real tasks)
func TestSpring2HasNoStrayTasks(t *testing.T) {
	fullManualFixture(t)
	for _, id := range []uint32{5561, 5787, 50421} {
		if tasks := activitySnapshot().configs[id].tasks; len(tasks) != 0 {
			t.Fatalf("activity %d has tasks %v", id, tasks)
		}
	}
	rows := activityConfig{Type: activityTypeHotspring2, ConfigData: []byte(`[1,10,[[24001,24002],[24003]]]`)}
	if got := springTaskIDs(rows); !slices.Equal(got, []uint32{24001, 24002, 24003}) {
		t.Fatalf("the day lists of a row: %v", got)
	}
}

// a fixed 10 position hot spring (5974): put, move, take off, and what is turned down
func TestSpringSetShips(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const id = 5974
	openForTest(t, id)
	a := addManualFixtureShip(t, game, player.ID, 10).ID
	b := addManualFixtureShip(t, game, player.ID, 20).ID
	c := addManualFixtureShip(t, game, player.ID, 30).ID
	list := func() []uint32 { return state(t, game, player.ID, id).Data1List }

	springSend(game, client, id, 2, 3, a, 1, b)
	if !slices.Equal(list(), []uint32{b, 0, a}) {
		t.Fatalf("after put: %v", list())
	}
	// SC_11200 carries it, so the client sees the ships at login
	if info := activityPTInfo(t, game, player, id); !slices.Equal(info.GetData1List(), []uint32{b, 0, a}) {
		t.Fatalf("SC_11200 data1_list %v", info.GetData1List())
	}
	// a ship that moves comes as one 0 and one id, in one request
	springSend(game, client, id, 2, 3, 0, 5, a)
	if !slices.Equal(list(), []uint32{b, 0, 0, 0, a}) {
		t.Fatalf("after move: %v", list())
	}
	// the same ship in two positions: refused, nothing changes
	springSend(game, client, id, 2, 2, a)
	if !slices.Equal(list(), []uint32{b, 0, 0, 0, a}) {
		t.Fatalf("a ship in two positions: %v", list())
	}
	// out of range, position 0, a position twice, an empty request, a ship that is not the commander's:
	// all refused; one bad pair in a request spoils all of it
	springSend(game, client, id, 2, 11, c)
	springSend(game, client, id, 2, 0, c)
	springSend(game, client, id, 2, 4, c, 4, c)
	springSend(game, client, id, 2)
	springSend(game, client, id, 2, 4, 987654)
	springSend(game, client, id, 2, 6, c, 12, b)
	springSend(game, client, id, 2, 6, c, 7, 987654)
	if !slices.Equal(list(), []uint32{b, 0, 0, 0, a}) {
		t.Fatalf("refused requests changed the list: %v", list())
	}
	// not a command of a fixed hot spring: buying a position (cmd 1) and others
	springSend(game, client, id, 1, 7, c)
	springSend(game, client, id, 3, 7, c)
	if !slices.Equal(list(), []uint32{b, 0, 0, 0, a}) || state(t, game, player.ID, id).Data1 != 0 {
		t.Fatalf("an unknown command changed the state: %+v", state(t, game, player.ID, id))
	}
	// take them all off: the list is empty
	springSend(game, client, id, 2, 1, 0, 5, 0)
	if len(list()) != 0 {
		t.Fatalf("after taking all off: %v", list())
	}
	// the last position of the table is usable
	springSend(game, client, id, 2, 10, c)
	if got := list(); len(got) != 10 || got[9] != c {
		t.Fatalf("position 10: %v", got)
	}
}

// the activity has to be running, and the ship the commander's own
func TestSpringClosedActivityRefuses(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	a := addManualFixtureShip(t, game, player.ID, 10).ID
	springSend(game, client, 5974, 2, 1, a) // not opened: stop
	if got := state(t, game, player.ID, 5974).Data1List; len(got) != 0 {
		t.Fatalf("a closed hot spring took a ship: %v", got)
	}
}

// type 100 (5561 / 5787 / 50421): cmd 1 sets ships, nothing else is a command
func TestSpring2SetShips(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	a := addManualFixtureShip(t, game, player.ID, 10).ID
	b := addManualFixtureShip(t, game, player.ID, 20).ID
	for _, id := range []uint32{5561, 5787, 50421} {
		openForTest(t, id)
		springSend(game, client, id, 2, 1, a) // cmd 2 is not a command of type 100
		springSend(game, client, id, 3, 1, a)
		if got := state(t, game, player.ID, id).Data1List; len(got) != 0 {
			t.Fatalf("%d: a wrong command put a ship: %v", id, got)
		}
		springSend(game, client, id, 1, 2, a, 10, b)
		want := []uint32{0, a, 0, 0, 0, 0, 0, 0, 0, b}
		if got := state(t, game, player.ID, id).Data1List; !slices.Equal(got, want) {
			t.Fatalf("%d: %v", id, got)
		}
		springSend(game, client, id, 1, 11, a)
		if got := state(t, game, player.ID, id).Data1List; !slices.Equal(got, want) {
			t.Fatalf("%d: position 11 was taken: %v", id, got)
		}
		if info := activityPTInfo(t, game, player, id); !slices.Equal(info.GetData1List(), want) || info.GetData1() != 0 {
			t.Fatalf("%d SC_11200: %v", id, info)
		}
		// the same ship is in one place only
		springSend(game, client, id, 1, 3, b)
		if got := state(t, game, player.ID, id).Data1List; !slices.Equal(got, want) {
			t.Fatalf("%d: a ship in two positions: %v", id, got)
		}
	}
}

// type 91 with coins (4981 / 5409 / 6030): six positions to start with, four to buy
// with the coin the commander holds; the server never makes a coin
func TestSpringBuyPositions(t *testing.T) {
	for _, tc := range []struct{ id, coin uint32 }{{4981, 59486}, {5409, 59593}, {6030, 65749}} {
		game, player, _ := fullManualFixture(t)
		ctx := context.Background()
		client := &connection.Client{CommanderID: player.ID}
		id := tc.id
		openForTest(t, id)
		ship := addManualFixtureShip(t, game, player.ID, 10).ID
		other := addManualFixtureShip(t, game, player.ID, 11).ID
		st := func() (uint32, []uint32) {
			s := state(t, game, player.ID, id)
			return s.Data1, s.Data1List
		}

		// no coin: nothing is bought, the 7th position is not there
		springSend(game, client, id, 1)
		springSend(game, client, id, 2, 7, ship)
		if n, list := st(); n != 0 || len(list) != 0 {
			t.Fatalf("%d: bought with no coin: %d %v", id, n, list)
		}
		springSend(game, client, id, 2, 6, ship)
		if _, list := st(); !slices.Equal(list, []uint32{0, 0, 0, 0, 0, ship}) {
			t.Fatalf("%d: position 6: %v", id, list)
		}

		if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: tc.coin, Amount: 5}); err != nil {
			t.Fatal(err)
		}
		// the coin held is what the page's data2 is
		if info := activityPTInfo(t, game, player, id); info.GetData2() != 5 || info.GetData1() != 0 {
			t.Fatalf("%d: SC_11200 before: data1 %d data2 %d", id, info.GetData1(), info.GetData2())
		}
		springSend(game, client, id, 1)
		if n, _ := st(); n != 1 || walletPT(t, game, player.ID, tc.coin) != 4 {
			t.Fatalf("%d: after one purchase: positions %d coin %d", id, n, walletPT(t, game, player.ID, tc.coin))
		}
		springSend(game, client, id, 2, 7, other)
		if _, list := st(); len(list) != 7 || list[6] != other {
			t.Fatalf("%d: position 7: %v", id, list)
		}
		springSend(game, client, id, 2, 8, other) // the 8th is not bought yet (and the ship is placed already)
		springSend(game, client, id, 1)
		springSend(game, client, id, 1)
		springSend(game, client, id, 1) // the fifth: all four are bought, refused
		n, list := st()
		if n != 4 || walletPT(t, game, player.ID, tc.coin) != 1 {
			t.Fatalf("%d: after four purchases: positions %d coin %d", id, n, walletPT(t, game, player.ID, tc.coin))
		}
		springSend(game, client, id, 2, 10, ship) // 6 + 4 = 10 positions, and the ship moves from 6
		springSend(game, client, id, 2, 6, 0, 10, ship)
		springSend(game, client, id, 2, 11, other)
		if _, list = st(); len(list) != 10 || list[9] != ship || list[5] != 0 || list[6] != other {
			t.Fatalf("%d: after the last positions: %v", id, list)
		}
		info := activityPTInfo(t, game, player, id)
		if info.GetData1() != 4 || info.GetData2() != 1 || !slices.Equal(info.GetData1List(), list) {
			t.Fatalf("%d: SC_11200 after: data1 %d data2 %d list %v", id, info.GetData1(), info.GetData2(), info.GetData1List())
		}
	}
}

// a hot spring with no positions to buy (5974) never takes a coin, and a type
// 91 page where the coin is too few leaves the wallet as it was
func TestSpringNoCoinNoPurchase(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, 5974)
	if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: 59486, Amount: 3}); err != nil {
		t.Fatal(err)
	}
	springSend(game, client, 5974, 1)
	if walletPT(t, game, player.ID, 59486) != 3 || state(t, game, player.ID, 5974).Data1 != 0 {
		t.Fatal("a fixed hot spring took a coin")
	}
	if info := activityPTInfo(t, game, player, 5974); info.GetData2() != 0 {
		t.Fatalf("a fixed hot spring shows data2 %d", info.GetData2())
	}
}
