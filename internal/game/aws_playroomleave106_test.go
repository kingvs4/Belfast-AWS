package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 106 (2026-12-12): leavePlayRoom (playroom.go), what each phase does
// when a commander leaves: a lobby room passes to its next commander or
// closes, a queued MATCH room closes, a game goes on with the leaver
// delegated (a ranked one costs points and a cooldown, quitRanked) and
// hands the room over, closing once no commander plays; a spectator just
// goes. playReady (breakTable) isn't covered. The other commander is an id
// of the lobby only (no account): rooms live in memory.

func playRoomLeaveFixture(t *testing.T) (*Game, db.Commander, uint32) {
	t.Helper()
	game, player := playRoomScoreFixture(t)
	game.playRooms.init()
	return game, player, player.ID + 1000
}

// leaveRoom puts a room of host in the lobby: seats at one table, others
// watching, everyone a member.
func leaveRoom(game *Game, host, kind uint32, phase playPhase, seats, watchers []uint32) *playRoom {
	pr := &game.playRooms
	room := &playRoom{id: host, kind: kind, gameType: gameTypeCheatBar, phase: phase,
		members: map[uint32]*protobuf.PTGC_PLAYER{}, ready: map[uint32]bool{}, teams: [][]uint32{seats}}
	for _, id := range append(append([]uint32{}, seats...), watchers...) {
		room.members[id] = &protobuf.PTGC_PLAYER{}
		room.order = append(room.order, id)
		if !isPlayBot(id) {
			pr.of[id] = room
		}
	}
	pr.rooms[host] = room
	return room
}

func TestPlayRoomLeaveLobbyAndQueue(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	now := time.Now()

	// the host leaves a lobby room: the next commander seated hosts it
	room := leaveRoom(game, player.ID, playRoomCommon, playWait, []uint32{player.ID, other, playBotBase + 1, 0}, nil)
	box := game.playOutbox(nil)
	if cd := game.leavePlayRoom(box, player.ID, now); cd != 0 {
		t.Fatalf("leaving a lobby room: cooldown %d", cd)
	}
	box.flush()
	if pr.of[player.ID] != nil || room.seated(player.ID) || room.id != other || pr.rooms[other] != room || pr.rooms[player.ID] != nil {
		t.Fatalf("lobby after the host left: id %d rooms[other] %v of[player] %v", room.id, pr.rooms[other] == room, pr.of[player.ID] != nil)
	}

	// the last commander leaves: the room closes (bots don't keep it)
	box = game.playOutbox(nil)
	game.leavePlayRoom(box, other, now)
	box.flush()
	if pr.rooms[other] != nil || pr.of[other] != nil {
		t.Fatal("a room of bots only is still open")
	}

	// leaving a queued MATCH room closes it, no cooldown
	leaveRoom(game, player.ID, playRoomMatch, playMatching, []uint32{player.ID, 0, 0, 0}, nil)
	box = game.playOutbox(nil)
	if cd := game.leavePlayRoom(box, player.ID, now); cd != 0 {
		t.Fatalf("leaving the queue: cooldown %d", cd)
	}
	if pr.rooms[player.ID] != nil || pr.of[player.ID] != nil {
		t.Fatal("the queued room is still there")
	}

	// outside any room: nothing, the cooldown left
	pr.punish(player.ID, now)
	if cd := game.leavePlayRoom(game.playOutbox(nil), player.ID, now); cd != uint32(now.Add(playRoomRules.penalty).Unix()) {
		t.Fatalf("outside a room: cooldown %d", cd)
	}
}

func TestPlayRoomLeaveGame(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	ctx := context.Background()
	now := time.Now()
	if err := game.DB.SetPlayRoomScore(ctx, db.SetPlayRoomScoreParams{CommanderID: player.ID, GameType: gameTypeCheatBar, Season: playRoomSeasonAct, Score: 1400, MaxScore: 1500}); err != nil {
		t.Fatal(err)
	}

	// a ranked game with another commander and a spectator
	watcher := other + 1
	room := leaveRoom(game, player.ID, playRoomMatch, playPlaying, []uint32{player.ID, other, playBotBase + 1, playBotBase + 2}, []uint32{watcher})
	room.game = newCheatBar(game, room, now)
	// nobody is online here, so newCheatBar delegates every seat: the leaver
	// plays its own turns until it leaves
	if seat := room.game.seatOf(player.ID); seat == nil || seat.gone {
		t.Fatalf("the leaver's seat before leaving %+v", seat)
	}
	room.game.seatOf(player.ID).auto = false

	// the spectator leaves: it goes, nothing else
	box := game.playOutbox(nil)
	if cd := game.leavePlayRoom(box, watcher, now); cd != 0 {
		t.Fatalf("a spectator leaving: cooldown %d", cd)
	}
	box.flush()
	if pr.of[watcher] != nil || slices.Contains(room.order, watcher) || room.game == nil {
		t.Fatal("the spectator is still in, or the game stopped")
	}

	// the host leaves the game: delegated and gone, the last rank's points
	// (1400-1599: -20) and a cooldown, the room keyed under the other
	box = game.playOutbox(nil)
	if cd, want := game.leavePlayRoom(box, player.ID, now), uint32(now.Add(playRoomRules.penalty).Unix()); cd != want {
		t.Fatalf("leaving a ranked game: cooldown %d, want %d", cd, want)
	}
	box.flush()
	seat := room.game.seatOf(player.ID)
	if seat == nil || !seat.auto || !seat.gone {
		t.Fatalf("the leaver's seat %+v, want delegated and gone", seat)
	}
	if row, ok := playRoomRow(t, game, player.ID, playRoomSeasonAct); !ok || row.Score != 1380 {
		t.Fatalf("score after leaving %+v (%v), want 1380", row, ok)
	}
	if pr.of[player.ID] != nil || room.id != other || pr.rooms[other] != room || room.game == nil {
		t.Fatalf("after the host left: id %d rooms[other] %v game %v", room.id, pr.rooms[other] == room, room.game != nil)
	}

	// the last commander leaves: the room closes
	box = game.playOutbox(nil)
	game.leavePlayRoom(box, other, now)
	box.flush()
	if pr.rooms[other] != nil || pr.of[other] != nil || room.game != nil {
		t.Fatal("a game nobody plays is still open")
	}

	// a lobby room's game: no points, no cooldown
	delete(pr.penalties, player.ID)
	room = leaveRoom(game, player.ID, playRoomCommon, playPlaying, []uint32{player.ID, playBotBase + 1, playBotBase + 2, playBotBase + 3}, nil)
	room.game = newCheatBar(game, room, now)
	box = game.playOutbox(nil)
	if cd := game.leavePlayRoom(box, player.ID, now); cd != 0 {
		t.Fatalf("leaving a lobby room's game: cooldown %d", cd)
	}
	box.flush()
	if row, _ := playRoomRow(t, game, player.ID, playRoomSeasonAct); row.Score != 1380 {
		t.Fatalf("a lobby room's game cost points: %d", row.Score)
	}
	if pr.rooms[player.ID] != nil {
		t.Fatal("a game of bots only is still open")
	}
}
