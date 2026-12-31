package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 121 (2026-12-12): the event mini-games through their handlers
// (minigamehubs.go; 补丁 90 only reached miniGameSpecialOp directly):
// CS_26101 the hubs, CS_26103 the operations, CS_26111 the friends' ranking.
// The replies stay in the client's unexported buffers; what is checked is
// what is stored, a refusal rolling everything back. Hub 55 (activity 5355,
// one ticket a day, reward_need 7, game 65 of type 2 with seven days'
// drops) and hub 51 (activity 5141, game 62: a commander's shrine, 5 gold a
// wish, 2 wishes a day) are the data's.

const (
	mgHubStages   = 55
	mgActStages   = 5355
	mgGameStages  = 65
	mgHubShrine   = 51
	mgActShrine   = 5141
	mgGameShrine  = 62
	mgStage1Item  = 54050
	mgStage2Gold  = 300
	mgShrineCost  = 5
	mgShrineDaily = 2
)

func mgOp(t *testing.T, g *Game, client *connection.Client, hub, cmd uint32, args ...uint32) {
	t.Helper()
	must(t, g.handleMiniGameOperation(client, &protobuf.CS_26103{Hubid: proto.Uint32(hub), Cmd: proto.Uint32(cmd), Args1: args}))
}

// mgHubRow is the commander's stored hub, false without one.
func mgHubRow(t *testing.T, g *Game, commander, hub uint32) (db.CommanderMinigameHub, bool) {
	t.Helper()
	row, err := g.DB.GetMiniGameHub(context.Background(), db.GetMiniGameHubParams{CommanderID: commander, HubID: hub})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

func mgDataRow(t *testing.T, g *Game, commander, game uint32) (db.CommanderMinigameDatum, bool) {
	t.Helper()
	row, err := g.DB.GetMiniGameData(context.Background(), db.GetMiniGameDataParams{CommanderID: commander, GameID: game})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

func mgScores(t *testing.T, g *Game, commander uint32) map[uint32][2]uint32 {
	t.Helper()
	rows, err := g.DB.ListMiniGameScores(context.Background(), commander)
	must(t, err)
	out := map[uint32][2]uint32{}
	for _, row := range rows {
		out[row.GameID] = [2]uint32{row.Score, row.Extra}
	}
	return out
}

func mgItem(t *testing.T, g *Game, commander, item uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListItems(context.Background(), commander)
	must(t, err)
	for _, row := range rows {
		if row.ItemID == item {
			return row.Count
		}
	}
	return 0
}

func mgEquips(t *testing.T, g *Game, commander uint32) int64 {
	t.Helper()
	n, err := g.DB.CountEquipments(context.Background(), commander)
	must(t, err)
	return n
}

func mgSetGold(t *testing.T, g *Game, commander, amount uint32) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_resources (commander_id, resource_id, amount) VALUES (?, ?, ?) ON CONFLICT (commander_id, resource_id) DO UPDATE SET amount = excluded.amount", commander, ResourceGold, amount)
}

func mgFixture(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	hub := miniGameHub[mgHubStages]
	if hub.ActID != mgActStages || hub.RebornTimes != 1 || hub.RewardNeed != 7 || hub.Reward == 0 || !slices.Equal(hub.games, []uint32{mgGameStages}) {
		t.Fatalf("hub %d: %+v", mgHubStages, hub)
	}
	if stages := miniGames[mgGameStages].stages; len(stages) != 7 || !slices.Equal(stages[0], []uint32{dropTypeItem, mgStage1Item, 2}) || !slices.Equal(stages[1], []uint32{dropTypeResource, ResourceGold, mgStage2Gold}) {
		t.Fatalf("game %d stages %v", mgGameStages, miniGames[mgGameStages].stages)
	}
	shrine := miniGames[mgGameShrine]
	if shrine.HubID != mgHubShrine || shrine.Type != miniGameTypeShrine || shrine.shrineCost != mgShrineCost || shrine.shrineWishes != mgShrineDaily || miniGameHub[mgHubShrine].ActID != mgActShrine {
		t.Fatalf("game %d: %+v", mgGameShrine, shrine)
	}
	for _, act := range []uint32{mgActStages, mgActShrine} {
		if _, open := openActivity(act, time.Now()); open {
			t.Fatalf("activity %d is open, the premise of the closed checks", act)
		}
	}
	return g, &connection.Client{CommanderID: player.ID}
}

func TestMiniGameHubTicketsAndStages(t *testing.T) {
	g, client := mgFixture(t)
	id := client.CommanderID
	hubs := func() {
		t.Helper()
		must(t, g.handleMiniGameHubs(client, &protobuf.CS_26101{Type: proto.Uint32(0)}))
	}
	complete := func() { t.Helper(); mgOp(t, g, client, mgHubStages, miniGameComplete, 100, 0, mgGameStages) }
	used := func(step string, want uint32) {
		t.Helper()
		if row, ok := mgHubRow(t, g, id, mgHubStages); !ok || row.UsedCnt != want {
			t.Fatalf("%s: hub row %v %+v, want used %d", step, ok, row, want)
		}
	}

	// closed: no hub stored, a stage refused
	hubs()
	complete()
	if row, ok := mgHubRow(t, g, id, mgHubStages); ok {
		t.Fatalf("a closed hub was stored: %+v", row)
	}

	// open (no start: the tickets count from when the commander first saw it)
	openForTest(t, mgActStages)
	hubs()
	row, ok := mgHubRow(t, g, id, mgHubStages)
	if !ok || row.UsedCnt != 0 || row.Ultimate != 0 || time.Now().Unix()-row.OpenedAt > 60 {
		t.Fatalf("opened: %v %+v", ok, row)
	}
	// day 1, one ticket: the first day's drop
	complete()
	used("day 1", 1)
	if mgItem(t, g, id, mgStage1Item) != 0 || mysteryInventory(t, g, id, mgStage1Item) != 2 {
		t.Fatal("day 1 must give two T2 blueprints")
	}
	// no ticket left today
	gold := voteResource(t, g, id, ResourceGold)
	complete()
	used("no ticket", 1)

	// opened 3 days ago: 4 tickets given, 3 left; the second day's drop
	manualSQL(t, g, "UPDATE commander_minigame_hubs SET opened_at = opened_at - 3*86400 WHERE commander_id = ? AND hub_id = ?", id, mgHubStages)
	complete()
	used("day 4", 2)
	if got := voteResource(t, g, id, ResourceGold); got != gold+mgStage2Gold {
		t.Fatalf("the second stage: gold %d, want %d", got, gold+mgStage2Gold)
	}

	// the final reward: refused below reward_need, once at it
	equips := mgEquips(t, g, id)
	mgOp(t, g, client, mgHubStages, miniGameUltimate)
	if row, _ := mgHubRow(t, g, id, mgHubStages); row.Ultimate != 0 || mgEquips(t, g, id) != equips {
		t.Fatalf("the final reward at 2 stages: %+v", row)
	}
	manualSQL(t, g, "UPDATE commander_minigame_hubs SET used_cnt = 7 WHERE commander_id = ? AND hub_id = ?", id, mgHubStages)
	mgOp(t, g, client, mgHubStages, miniGameUltimate)
	if row, _ := mgHubRow(t, g, id, mgHubStages); row.Ultimate != 1 || mgEquips(t, g, id) != equips+1 {
		t.Fatalf("the final reward at 7 stages: %+v, equipment %d, want %d", row, mgEquips(t, g, id), equips+1)
	}
	mgOp(t, g, client, mgHubStages, miniGameUltimate)
	if got := mgEquips(t, g, id); got != equips+1 {
		t.Fatalf("the final reward twice: equipment %d", got)
	}

	// reward_need caps the tickets: 30 days on, none past the 7 stages
	manualSQL(t, g, "UPDATE commander_minigame_hubs SET opened_at = opened_at - 30*86400 WHERE commander_id = ? AND hub_id = ?", id, mgHubStages)
	complete()
	used("past reward_need", 7)

	// an unknown command, an unknown hub: refused, nothing stored
	mgOp(t, g, client, mgHubStages, 99)
	mgOp(t, g, client, 999999, miniGameComplete, 100, 0, mgGameStages)
	used("refusals", 7)
	if _, ok := mgHubRow(t, g, id, 999999); ok {
		t.Fatal("an unknown hub was stored")
	}
}

func TestMiniGameScoreAndStoredData(t *testing.T) {
	g, client := mgFixture(t)
	id := client.CommanderID
	openForTest(t, mgActStages)
	score := func(game, value, extra uint32) {
		t.Helper()
		mgOp(t, g, client, mgHubStages, miniGameHighScore, game, value, extra)
	}
	best := func(step string, want [2]uint32) {
		t.Helper()
		if got := mgScores(t, g, id)[mgGameStages]; got != want {
			t.Fatalf("%s: best %v, want %v", step, got, want)
		}
	}
	score(mgGameStages, 500, 3)
	best("first", [2]uint32{500, 3})
	score(mgGameStages, 400, 9)
	best("lower", [2]uint32{500, 3})
	score(mgGameStages, 500, 5)
	best("a tie, higher second value", [2]uint32{500, 5})
	score(mgGameStages, 500, 4)
	best("a tie, lower second value", [2]uint32{500, 5})
	score(mgGameStages, 600, 0)
	best("higher", [2]uint32{600, 0})
	// another hub's game, too few arguments: refused
	score(mgGameShrine, 900, 0)
	mgOp(t, g, client, mgHubStages, miniGameHighScore, mgGameStages)
	if got := mgScores(t, g, id); len(got) != 1 {
		t.Fatalf("refused scores stored: %v", got)
	}

	// a stored game (type 2): saved, given back as it is
	if miniGames[mgGameStages].Type != miniGameTypeStored {
		t.Fatalf("game %d type %d", mgGameStages, miniGames[mgGameStages].Type)
	}
	mgOp(t, g, client, mgHubStages, miniGameSpecial, mgGameStages, miniGameRequestSave, 7, 8, 9)
	mgOp(t, g, client, mgHubStages, miniGameSpecial, mgGameStages, miniGameRequestFetch)
	if row, ok := mgDataRow(t, g, id, mgGameStages); !ok || !slices.Equal([]uint32(row.Datas), []uint32{7, 8, 9}) {
		t.Fatalf("stored data %v %+v, want [7 8 9]", ok, row)
	}
	mgOp(t, g, client, mgHubStages, miniGameSpecial, mgGameStages, miniGameRequestSave, 1)
	if row, _ := mgDataRow(t, g, id, mgGameStages); !slices.Equal([]uint32(row.Datas), []uint32{1}) {
		t.Fatalf("overwritten data %+v, want [1]", row)
	}
	// too few arguments, another hub's game: refused
	mgOp(t, g, client, mgHubStages, miniGameSpecial, mgGameStages)
	mgOp(t, g, client, mgHubStages, miniGameSpecial, mgGameShrine, miniGameRequestFetch)
	if _, ok := mgDataRow(t, g, id, mgGameShrine); ok {
		t.Fatal("another hub's game got data")
	}

	// the friends' ranking fails nothing
	must(t, g.handleMiniGameFriendRank(client, &protobuf.CS_26111{Gameid: proto.Uint32(mgGameStages)}))
}

func TestMiniGameShrineHandler(t *testing.T) {
	g, client := mgFixture(t)
	id := client.CommanderID
	shrine := func(op uint32) { t.Helper(); mgOp(t, g, client, mgHubShrine, miniGameSpecial, mgGameShrine, op) }
	check := func(step string, gold, count, offered uint32) {
		t.Helper()
		row, ok := mgDataRow(t, g, id, mgGameShrine)
		if got := voteResource(t, g, id, ResourceGold); got != gold || !ok || row.Count != count || row.Gold != offered {
			t.Fatalf("%s: gold %d, data %v %+v, want gold %d count %d offered %d", step, got, ok, row, gold, count, offered)
		}
	}
	mgSetGold(t, g, id, 12)

	// closed: a wish refused, no gold spent, nothing stored
	shrine(miniGameRequestSave)
	if _, ok := mgDataRow(t, g, id, mgGameShrine); ok || voteResource(t, g, id, ResourceGold) != 12 {
		t.Fatal("a closed shrine took a wish")
	}

	openForTest(t, mgActShrine)
	// the day's wishes on the first fetch
	shrine(miniGameRequestFetch)
	check("fetched", 12, mgShrineDaily, 0)
	shrine(miniGameRequestSave)
	check("a wish", 7, 1, mgShrineCost)
	shrine(miniGameRequestSave)
	check("the second wish", 2, 0, 2*mgShrineCost)
	// no wish left: refused
	mgSetGold(t, g, id, 20)
	shrine(miniGameRequestSave)
	check("no wish left", 20, 0, 2*mgShrineCost)
	// an offering: no wish needed, its gold
	shrine(miniGameRequestPray)
	check("an offering", 15, 0, 3*mgShrineCost)
	// not enough gold: refused, rolled back
	mgSetGold(t, g, id, 4)
	shrine(miniGameRequestPray)
	check("not enough gold", 4, 0, 3*mgShrineCost)
	// an unknown op: refused
	mgSetGold(t, g, id, 50)
	shrine(9)
	check("an unknown op", 50, 0, 3*mgShrineCost)

	// the next day: the wishes back
	manualSQL(t, g, "UPDATE commander_minigame_data SET count_day = count_day - 86400 WHERE commander_id = ? AND game_id = ?", id, mgGameShrine)
	shrine(miniGameRequestFetch)
	if row, _ := mgDataRow(t, g, id, mgGameShrine); row.CountDay != startOfDay(time.Now()).Unix() {
		t.Skipf("the day changed during the test")
	}
	check("the next day", 50, mgShrineDaily, 3*mgShrineCost)
}
