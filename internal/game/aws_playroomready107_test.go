package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 107 (2026-12-12). Test leavePlayRoom during matchmaking and at the end
// of a game: a table being accepted (playReady) falls apart with a
// cooldown for the leaver and no points (breakTable); a game being loaded
// (playLoading) starts once the others loaded, the leaver delegated and
// gone, or closes when no commander is left; endPlayGame takes a room back
// to its lobby without its bots and offline commanders. Nobody is online
// in these tests: the online path of endPlayGame isn't covered.

func TestPlayRoomLeaveReadyAndLoading(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	ctx := context.Background()
	now := time.Now()
	if err := game.DB.SetPlayRoomScore(ctx, db.SetPlayRoomScoreParams{CommanderID: player.ID, GameType: gameTypeCheatBar, Season: playRoomSeasonAct, Score: 1400, MaxScore: 1500}); err != nil {
		t.Fatal(err)
	}
	score := func(want uint32) {
		t.Helper()
		if row, ok := playRoomRow(t, game, player.ID, playRoomSeasonAct); !ok || row.Score != want {
			t.Fatalf("score %+v (%v), want %d", row, ok, want)
		}
	}

	// a table being accepted: the leaver's cooldown, the table closes, no points
	room := leaveRoom(game, player.ID, playRoomMatch, playReady, []uint32{player.ID, other, playBotBase + 1, playBotBase + 2}, nil)
	room.accepted = map[uint32]bool{other: true}
	box := game.playOutbox(nil)
	if cd, want := game.leavePlayRoom(box, player.ID, now), uint32(now.Add(playRoomRules.penalty).Unix()); cd != want {
		t.Fatalf("leaving a table being accepted: cooldown %d, want %d", cd, want)
	}
	box.flush()
	if pr.rooms[player.ID] != nil || pr.of[player.ID] != nil || pr.of[other] != nil {
		t.Fatal("the table being accepted is still open")
	}
	if _, ok := pr.penalties[other]; ok {
		t.Fatal("the one who accepted got a cooldown")
	}
	score(1400)

	// a game being loaded, the other loaded: the leaver's points, the game
	// starts with the leaver delegated and gone
	delete(pr.penalties, player.ID)
	room = leaveRoom(game, player.ID, playRoomMatch, playLoading, []uint32{player.ID, other, playBotBase + 1, playBotBase + 2}, nil)
	room.loads = map[uint32]uint32{player.ID: 30, other: 100, playBotBase + 1: 100, playBotBase + 2: 100}
	box = game.playOutbox(nil)
	if cd := game.leavePlayRoom(box, player.ID, now); cd == 0 {
		t.Fatal("leaving a ranked game being loaded: no cooldown")
	}
	box.flush()
	score(1380)
	if room.phase != playPlaying || room.game == nil {
		t.Fatalf("everyone loaded: phase %d game %v, want playing", room.phase, room.game != nil)
	}
	if seat := room.game.seatOf(player.ID); seat == nil || !seat.auto || !seat.gone {
		t.Fatalf("the leaver's seat %+v, want delegated and gone", seat)
	}
	if room.id != other || pr.rooms[other] != room || pr.of[player.ID] != nil {
		t.Fatalf("after the host left the loading: id %d", room.id)
	}
	game.closePlayRoom(room)

	// a game being loaded with bots only left: it closes
	delete(pr.penalties, player.ID)
	room = leaveRoom(game, player.ID, playRoomMatch, playLoading, []uint32{player.ID, playBotBase + 1, playBotBase + 2, playBotBase + 3}, nil)
	room.loads = map[uint32]uint32{player.ID: 0, playBotBase + 1: 100, playBotBase + 2: 100, playBotBase + 3: 100}
	box = game.playOutbox(nil)
	game.leavePlayRoom(box, player.ID, now)
	box.flush()
	if pr.rooms[player.ID] != nil || room.game != nil || room.phase != playLoading {
		t.Fatalf("a load nobody plays: rooms %v game %v phase %d", pr.rooms[player.ID] != nil, room.game != nil, room.phase)
	}
	// 1380 is in 1200-1399, the 4th's points are 0
	score(1380)
}

// endPlayGame: back to the lobby, the bots and the offline commanders out;
// with nobody left the room closes.
func TestPlayRoomEndGameOffline(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	room := leaveRoom(game, player.ID, playRoomCommon, playPlaying, []uint32{player.ID, other, playBotBase + 1, playBotBase + 2}, nil)
	room.game = newCheatBar(game, room, time.Now())
	room.ready[other] = true
	box := game.playOutbox(nil)
	game.endPlayGame(box, room)
	box.flush()
	if room.phase != playWait || room.game != nil || len(room.ready) != 0 {
		t.Fatalf("after the game: phase %d game %v ready %v", room.phase, room.game != nil, room.ready)
	}
	if len(room.members) != 0 || len(room.order) != 0 || len(room.players()) != 0 {
		t.Fatalf("bots or offline commanders stayed: members %d order %v players %v", len(room.members), room.order, room.players())
	}
	if pr.of[player.ID] != nil || pr.of[other] != nil || pr.rooms[player.ID] != nil || pr.rooms[other] != nil {
		t.Fatal("a room nobody is in is still open")
	}
}
