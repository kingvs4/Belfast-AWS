package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 116 (2026-12-12): the lobby's last requests through their handlers:
// CS_23029 the island character a commander sits as (stored, and shown to
// its room while the room is in the lobby or queued), CS_23025 the season
// ranking (its query: the reply stays in the client's unexported buffers),
// CS_23003 room info and CS_23023 room chat (replies and pushes only: what
// is checked is that they fail nothing and leave the lobby as it was).

func setView(t *testing.T, game *Game, client *connection.Client, gameType, ship uint32) {
	t.Helper()
	must(t, game.handlePlayRoomView(client, &protobuf.CS_23029{Type: proto.Uint32(1), GameType: proto.Uint32(gameType), ShipId: proto.Uint32(ship)}))
}

// storedViews is the commander's CS_23029 rows, ship by game type.
func storedViews(t *testing.T, game *Game, id uint32) map[uint32]uint32 {
	t.Helper()
	views, err := game.DB.ListPlayRoomViews(context.Background(), id)
	must(t, err)
	out := map[uint32]uint32{}
	for _, view := range views {
		out[view.GameType] = view.ShipID
	}
	return out
}

// viewShip is the ship a room member shows for a game type, 0 without one.
func viewShip(player *protobuf.PTGC_PLAYER, gameType uint32) uint32 {
	for _, view := range player.GetUserView() {
		if view.GetGameType() == gameType {
			return view.GetShipId()
		}
	}
	return 0
}

func TestPlayRoomHandlerView(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b, d := c[0], c[1], c[3]
	const shipA, shipB, auction = 10110, 10117, 105
	def := playRoomRules.defaultShip
	if def != 10703 {
		t.Fatalf("bar_default_character %d, want 10703", def)
	}
	for _, ship := range []uint32{shipA, shipB} {
		if _, ok := islandCharas[ship]; !ok {
			t.Fatalf("island character %d missing", ship)
		}
	}
	if _, ok := islandCharas[99999]; ok {
		t.Fatal("island character 99999 exists")
	}

	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	joinRoom(t, game, b, host.CommanderID)
	room := pr.of[host.CommanderID]
	if room == nil || pr.of[b.CommanderID] != room {
		t.Fatal("no room of host and b")
	}

	// refused: game type 0, a game type not in mode_room, a ship that is no
	// island character (0, 99999)
	setView(t, game, host, 0, shipA)
	setView(t, game, host, 9999, shipA)
	setView(t, game, host, gameTypeCheatBar, 0)
	setView(t, game, host, gameTypeCheatBar, 99999)
	if got := storedViews(t, game, host.CommanderID); len(got) != 0 {
		t.Fatalf("refused views stored: %v", got)
	}
	if got := viewShip(room.members[host.CommanderID], gameTypeCheatBar); got != def {
		t.Fatalf("refused views shown: %d", got)
	}

	// a lobby room: stored and shown; the other game types and b keep the
	// default
	setView(t, game, host, gameTypeCheatBar, shipA)
	if got := storedViews(t, game, host.CommanderID); len(got) != 1 || got[gameTypeCheatBar] != shipA {
		t.Fatalf("stored %v, want %d: %d", got, gameTypeCheatBar, shipA)
	}
	if got, other := viewShip(room.members[host.CommanderID], gameTypeCheatBar), viewShip(room.members[host.CommanderID], auction); got != shipA || other != def {
		t.Fatalf("shown %d (auction %d), want %d (%d)", got, other, shipA, def)
	}
	if got := viewShip(room.members[b.CommanderID], gameTypeCheatBar); got != def {
		t.Fatalf("b shows %d", got)
	}

	// again: the row overwritten, still one
	setView(t, game, host, gameTypeCheatBar, shipB)
	if got := storedViews(t, game, host.CommanderID); len(got) != 1 || got[gameTypeCheatBar] != shipB {
		t.Fatalf("overwritten: stored %v", got)
	}
	if got := viewShip(room.members[host.CommanderID], gameTypeCheatBar); got != shipB {
		t.Fatalf("overwritten: shown %d", got)
	}

	// another game type: a second row, both shown
	setView(t, game, host, auction, shipA)
	if got := storedViews(t, game, host.CommanderID); len(got) != 2 || got[gameTypeCheatBar] != shipB || got[auction] != shipA {
		t.Fatalf("two game types: stored %v", got)
	}
	if got, other := viewShip(room.members[host.CommanderID], gameTypeCheatBar), viewShip(room.members[host.CommanderID], auction); got != shipB || other != shipA {
		t.Fatalf("two game types: shown %d / %d", got, other)
	}

	// queued: still shown
	room.phase = playMatching
	setView(t, game, host, gameTypeCheatBar, shipA)
	if got := viewShip(room.members[host.CommanderID], gameTypeCheatBar); got != shipA {
		t.Fatalf("queued: shown %d", got)
	}
	// loading: stored, the room keeps the look it had
	room.phase = playLoading
	setView(t, game, host, gameTypeCheatBar, shipB)
	room.phase = playWait
	if got := storedViews(t, game, host.CommanderID); got[gameTypeCheatBar] != shipB {
		t.Fatalf("loading: stored %v", got)
	}
	if got := viewShip(room.members[host.CommanderID], gameTypeCheatBar); got != shipA {
		t.Fatalf("loading: shown %d, want the look before %d", got, shipA)
	}

	// outside a room: stored, no room for it
	setView(t, game, d, gameTypeCheatBar, shipA)
	if got := storedViews(t, game, d.CommanderID); len(got) != 1 || got[gameTypeCheatBar] != shipA {
		t.Fatalf("outside a room: stored %v", got)
	}
	if pr.of[d.CommanderID] != nil || len(pr.rooms) != 1 {
		t.Fatalf("outside a room: %d rooms", len(pr.rooms))
	}
}

func TestPlayRoomHandlerRanking(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	ctx := context.Background()
	season, open := playRoomSeason(gameTypeCheatBar, time.Now())
	if !open || season.ID != playRoomSeasonAct {
		t.Fatalf("season %d open %v, want %d", season.ID, open, playRoomSeasonAct)
	}
	if playRankSize != 100 {
		t.Fatalf("rank size %d, want 100", playRankSize)
	}
	const auction = 105
	host, b, cc, d := c[0].CommanderID, c[1].CommanderID, c[2].CommanderID, c[3].CommanderID
	for _, row := range []db.SetPlayRoomScoreParams{
		{CommanderID: host, GameType: gameTypeCheatBar, Season: season.ID, Score: 1500, MaxScore: 1500},
		{CommanderID: b, GameType: gameTypeCheatBar, Season: season.ID, Score: 1500, MaxScore: 1600},
		{CommanderID: cc, GameType: gameTypeCheatBar, Season: season.ID, Score: 1300, MaxScore: 1300},
		{CommanderID: d, GameType: gameTypeCheatBar, Season: season.ID, Score: 1600, MaxScore: 1600},
		{CommanderID: b, GameType: gameTypeCheatBar, Season: 0, Score: 9000, MaxScore: 9000}, // another season
		{CommanderID: cc, GameType: auction, Season: season.ID, Score: 8000, MaxScore: 8000}, // another game type
	} {
		must(t, game.DB.SetPlayRoomScore(ctx, row))
	}
	list := func(gameType, season uint32, limit int64) []uint32 {
		t.Helper()
		rows, err := game.DB.ListPlayRoomRanking(ctx, db.ListPlayRoomRankingParams{GameType: gameType, Season: season, Limit: limit})
		must(t, err)
		ids := []uint32{}
		for _, row := range rows {
			ids = append(ids, row.CommanderID)
		}
		return ids
	}
	same := func(a, b []uint32) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	// best score first, a tie by commander id, the season and game type only
	lo, hi := min(host, b), max(host, b)
	if got, want := list(gameTypeCheatBar, season.ID, playRankSize), []uint32{d, lo, hi, cc}; !same(got, want) {
		t.Fatalf("ranking %v, want %v", got, want)
	}
	if got, want := list(gameTypeCheatBar, season.ID, 2), []uint32{d, lo}; !same(got, want) {
		t.Fatalf("top 2 %v, want %v", got, want)
	}
	if got, want := list(gameTypeCheatBar, 0, playRankSize), []uint32{b}; !same(got, want) {
		t.Fatalf("season 0 %v, want %v", got, want)
	}
	if got, want := list(auction, season.ID, playRankSize), []uint32{cc}; !same(got, want) {
		t.Fatalf("auction %v, want %v", got, want)
	}

	// through the handler: it fails nothing, with rows and without
	must(t, game.handlePlayRoomRank(c[0], &protobuf.CS_23025{GameType: proto.Uint32(gameTypeCheatBar)}))
	must(t, game.handlePlayRoomRank(c[0], &protobuf.CS_23025{GameType: proto.Uint32(106)}))
}

func TestPlayRoomHandlerInfoChat(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b := c[0], c[1]
	info := func(client *connection.Client) {
		t.Helper()
		must(t, game.handlePlayRoomInfo(client, &protobuf.CS_23003{Arg: proto.Uint32(0)}))
	}
	chat := func(client *connection.Client, content string) {
		t.Helper()
		must(t, game.handlePlayRoomChat(client, &protobuf.CS_23023{Type: proto.Uint32(1), Content: proto.String(content)}))
	}

	// outside a room: info and chat fail nothing, no room opens
	info(host)
	chat(host, "hello")
	if len(pr.rooms) != 0 || pr.of[host.CommanderID] != nil {
		t.Fatalf("outside a room: %d rooms", len(pr.rooms))
	}

	// in a room: an empty chat, a chat, info: the room as it was
	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	joinRoom(t, game, b, host.CommanderID)
	room := pr.of[host.CommanderID]
	if room == nil {
		t.Fatal("no room")
	}
	chat(host, "")
	chat(b, "hello")
	info(b)
	info(host)
	if len(pr.rooms) != 1 || pr.of[b.CommanderID] != room || room.phase != playWait || len(room.players()) != 2 || len(room.members) != 2 {
		t.Fatalf("after info and chat: %d rooms phase %d players %v", len(pr.rooms), room.phase, room.players())
	}
}
