package game

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 108 (2026-12-12): matchTables / seatTable (playroom.go), the ranked
// matchmaking: the queued MATCH rooms, longest waiting first, sit at a
// table of 4 (mode_room 101 count) with the commanders whose score is
// within the gap (match_expand 100, + match_time_expand [3,100] [5,200]
// [10,300] once the first waited that long: GUESSes of the code); a table
// short of players waits for the first's botAfter, then bots fill it. A
// table goes to playReady, merged into the first room, to accept within
// match_refuseCD (10 s), the bots accepted. Lobby ids only, no account.

// queueRoom puts a queued MATCH room of id in the lobby.
func queueRoom(game *Game, id, score uint32, created, since time.Time, botAfter time.Duration) *playRoom {
	pr := &game.playRooms
	room := &playRoom{id: id, kind: playRoomMatch, gameType: gameTypeCheatBar, phase: playMatching, created: created,
		members: map[uint32]*protobuf.PTGC_PLAYER{id: {Id: proto.Uint32(id), Level: proto.Uint32(30)}},
		ready: map[uint32]bool{}, order: []uint32{id}, teams: [][]uint32{{id, 0, 0, 0}},
		matchSince: since, score: score, botAfter: botAfter}
	pr.rooms[id] = room
	pr.of[id] = room
	return room
}

func TestPlayRoomMatchByScoreGap(t *testing.T) {
	game, player, _ := playRoomLeaveFixture(t)
	pr := &game.playRooms
	if playRoomRules.matchGap != 100 || !slices.Equal(playRoomRules.gapGrowth, [][2]uint32{{3, 100}, {5, 200}, {10, 300}}) || playRoomRules.refuseTime != 10*time.Second {
		t.Fatalf("match rules: gap %d growth %v refuse %v", playRoomRules.matchGap, playRoomRules.gapGrowth, playRoomRules.refuseTime)
	}
	now := time.Now()
	ids := []uint32{player.ID, player.ID + 1000, player.ID + 1001, player.ID + 1002}
	scores := []uint32{1000, 1050, 1100, 1300}
	rooms := make([]*playRoom, 4)
	for i, id := range ids {
		rooms[i] = queueRoom(game, id, scores[i], now.Add(time.Duration(i-10)*time.Second), now, time.Minute)
	}
	queued := func(why string) {
		t.Helper()
		for i, room := range rooms {
			if room.phase != playMatching || pr.rooms[ids[i]] != room || len(room.players()) != 1 {
				t.Fatalf("%s: room %d phase %d players %v", why, ids[i], room.phase, room.players())
			}
		}
	}

	// just queued: gap 100, 1300 is out, 3 of 4 and no bots yet
	box := game.playOutbox(nil)
	game.matchTables(box, now)
	box.flush()
	queued("gap 100")
	// 3 s: gap 200, 1300 still out
	game.matchTables(box, now.Add(3*time.Second))
	box.flush()
	queued("gap 200")

	// 5 s: gap 300, the four sit at the first's table
	at := now.Add(5 * time.Second)
	game.matchTables(box, at)
	box.flush()
	table := rooms[0]
	if table.phase != playReady || !slices.Equal(table.players(), ids) {
		t.Fatalf("gap 300: phase %d players %v, want ready with %v", table.phase, table.players(), ids)
	}
	for _, id := range ids[1:] {
		if pr.rooms[id] != nil || pr.of[id] != table {
			t.Fatalf("%d: its own room is still listed, or it isn't at the table", id)
		}
	}
	if !table.deadline.Equal(at.Add(10*time.Second)) || len(table.accepted) != 0 {
		t.Fatalf("to accept by %v (accepted %v), want %v and nobody", table.deadline, table.accepted, at.Add(10*time.Second))
	}
}

// A table is of one game type: two cheat bar rooms and two auction rooms
// (mode_room 105, 4 seats too) of the same score don't make a table.
func TestPlayRoomMatchSameGameTypeOnly(t *testing.T) {
	game, player, _ := playRoomLeaveFixture(t)
	if seats := len(modeRooms[105].Count); seats != 4 {
		t.Fatalf("mode_room 105: %d seats, want 4", seats)
	}
	now := time.Now()
	var rooms []*playRoom
	for i, gameType := range []uint32{gameTypeCheatBar, 105, gameTypeCheatBar, 105} {
		room := queueRoom(game, player.ID+uint32(i)*1000, 1000, now.Add(time.Duration(i-10)*time.Second), now, time.Minute)
		room.gameType = gameType
		rooms = append(rooms, room)
	}
	box := game.playOutbox(nil)
	game.matchTables(box, now)
	box.flush()
	for _, room := range rooms {
		if room.phase != playMatching || len(room.players()) != 1 {
			t.Fatalf("room %d (type %d): phase %d players %v, want still queued alone", room.id, room.gameType, room.phase, room.players())
		}
	}
}

func TestPlayRoomMatchBotsFill(t *testing.T) {
	game, player, _ := playRoomLeaveFixture(t)
	now := time.Now()
	room := queueRoom(game, player.ID, 1000, now.Add(-time.Minute), now, 20*time.Second)

	// alone, before its bot wait: still queued
	box := game.playOutbox(nil)
	game.matchTables(box, now.Add(19*time.Second))
	box.flush()
	if room.phase != playMatching || len(room.players()) != 1 {
		t.Fatalf("before the bot wait: phase %d players %v", room.phase, room.players())
	}

	// once it's over: three bots, accepted already
	game.matchTables(box, now.Add(20*time.Second))
	box.flush()
	if room.phase != playReady || len(room.players()) != 4 {
		t.Fatalf("after the bot wait: phase %d players %v", room.phase, room.players())
	}
	bots := 0
	for _, id := range room.players() {
		if isPlayBot(id) {
			bots++
			if !room.accepted[id] || room.members[id] == nil {
				t.Fatalf("bot %d: accepted %v member %v", id, room.accepted[id], room.members[id] != nil)
			}
		}
	}
	if bots != 3 || room.accepted[player.ID] {
		t.Fatalf("bots %d, commander accepted %v", bots, room.accepted[player.ID])
	}
}
