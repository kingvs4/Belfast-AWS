package game

import (
	"testing"
	"time"
)

// 补丁 109 (2026-12-12): playRoomTick (playroom.go), what the lobby timer
// does once a deadline is reached: a table being accepted (playReady) whose
// match_refuseCD ran out falls apart (dissolveTable: who didn't accept gets
// the match_time_limit cooldown, the room closes); a room loading
// (playLoading) whose playLoadTime ran out starts its game even if someone
// didn't load; the cooldowns and invitations over are dropped. Lobby ids
// only, nobody online: the pushes (SC_23096, SC_23094) aren't checked.

func TestPlayRoomTickAcceptTimeout(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	if playRoomRules.penalty != 50*time.Second {
		t.Fatalf("match_time_limit: %v, want 50s", playRoomRules.penalty)
	}
	now := time.Now()
	room := leaveRoom(game, player.ID, playRoomMatch, playReady, []uint32{player.ID, other, playBotBase + 1, playBotBase + 2}, nil)
	room.accepted = map[uint32]bool{other: true, playBotBase + 1: true, playBotBase + 2: true}
	room.deadline = now.Add(10 * time.Second)

	// just before the deadline: still to accept
	box := game.playOutbox(nil)
	game.playRoomTick(box, room.deadline.Add(-time.Nanosecond))
	box.flush()
	if pr.rooms[player.ID] != room || pr.of[player.ID] != room || pr.of[other] != room || len(pr.penalties) != 0 {
		t.Fatalf("before the deadline: room listed %v, penalties %v", pr.rooms[player.ID] == room, pr.penalties)
	}

	// at the deadline: the table falls apart, who didn't accept cools down
	at := room.deadline
	game.playRoomTick(box, at)
	box.flush()
	if pr.rooms[player.ID] != nil || pr.of[player.ID] != nil || pr.of[other] != nil {
		t.Fatalf("at the deadline: room listed %v, of %v / %v", pr.rooms[player.ID] != nil, pr.of[player.ID] != nil, pr.of[other] != nil)
	}
	if until, ok := pr.penalties[player.ID]; !ok || !until.Equal(at.Add(50*time.Second)) {
		t.Fatalf("the one who didn't accept: cooldown until %v (%v), want %v", until, ok, at.Add(50*time.Second))
	}
	if _, ok := pr.penalties[other]; ok {
		t.Fatal("the one who accepted got a cooldown")
	}
}

func TestPlayRoomTickLoadTimeout(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	if playLoadTime != 30*time.Second {
		t.Fatalf("playLoadTime %v, want 30s", playLoadTime)
	}
	now := time.Now()
	room := leaveRoom(game, player.ID, playRoomMatch, playLoading, []uint32{player.ID, other, playBotBase + 1, playBotBase + 2}, nil)
	room.loads = map[uint32]uint32{player.ID: 30, other: 100, playBotBase + 1: 100, playBotBase + 2: 100}
	room.deadline = now.Add(playLoadTime)

	// just before the deadline: still loading
	box := game.playOutbox(nil)
	game.playRoomTick(box, room.deadline.Add(-time.Nanosecond))
	box.flush()
	if room.phase != playLoading || room.game != nil {
		t.Fatalf("before the deadline: phase %d game %v", room.phase, room.game != nil)
	}

	// at the deadline: the game starts, one of them at 30 %
	game.playRoomTick(box, room.deadline)
	box.flush()
	if room.phase != playPlaying || room.game == nil || len(room.game.seats) != 4 {
		t.Fatalf("at the deadline: phase %d game %v", room.phase, room.game != nil)
	}
	if game.playRooms.rooms[player.ID] != room || game.playRooms.of[player.ID] != room {
		t.Fatal("the started room isn't listed, or the commander isn't in it")
	}
}

func TestPlayRoomTickDropsExpired(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	now := time.Now()
	pr.penalties[player.ID] = now                   // ends now: kept
	pr.penalties[other] = now.Add(-time.Nanosecond) // over: dropped
	keep := [2]uint32{player.ID, other}
	drop := [2]uint32{other, player.ID}
	pr.invites[keep] = now.Add(-10 * time.Second)                 // match_refuseCD ago: kept
	pr.invites[drop] = now.Add(-10*time.Second - time.Nanosecond) // longer: dropped

	box := game.playOutbox(nil)
	game.playRoomTick(box, now)
	box.flush()
	if _, ok := pr.penalties[player.ID]; !ok {
		t.Fatal("a cooldown ending now was dropped")
	}
	if _, ok := pr.penalties[other]; ok {
		t.Fatal("a cooldown over is kept")
	}
	if _, ok := pr.invites[keep]; !ok {
		t.Fatal("an invitation of match_refuseCD ago was dropped")
	}
	if _, ok := pr.invites[drop]; ok {
		t.Fatal("an invitation older than match_refuseCD is kept")
	}
}
