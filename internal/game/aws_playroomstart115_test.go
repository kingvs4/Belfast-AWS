package game

import (
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 115 (2026-12-12): the lobby's requests 补丁 114 left out, through
// their handlers: CS_23017 start (a lobby room fills with bots and loads, a
// MATCH room queues), CS_23019 a table's accept / refuse, CS_23021 invite
// (its refusals only: a delivered invitation goes through the target's
// connection, which a test can't build) and CS_23027 load. As in 补丁 114,
// what is checked is the lobby the requests leave behind.

func startRoom(t *testing.T, game *Game, client *connection.Client) {
	t.Helper()
	must(t, game.handlePlayRoomStart(client, &protobuf.CS_23017{Arg: proto.Uint32(0)}))
}

func acceptTable(t *testing.T, game *Game, client *connection.Client, ready uint32) {
	t.Helper()
	must(t, game.handlePlayRoomMatchReady(client, &protobuf.CS_23019{Ready: proto.Uint32(ready)}))
}

func inviteTo(t *testing.T, game *Game, client *connection.Client, target uint32) {
	t.Helper()
	must(t, game.handlePlayRoomInvite(client, &protobuf.CS_23021{UserId: proto.Uint32(target)}))
}

func loadScene(t *testing.T, game *Game, client *connection.Client, progress uint32) {
	t.Helper()
	must(t, game.handlePlayRoomLoad(client, &protobuf.CS_23027{Progress: proto.Uint32(progress)}))
}

func TestPlayRoomHandlerStart(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b := c[0], c[1]

	startRoom(t, game, host) // outside any room: nothing
	if len(pr.rooms) != 0 {
		t.Fatalf("a start outside a room opened %d rooms", len(pr.rooms))
	}

	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	joinRoom(t, game, b, host.CommanderID)
	room := pr.rooms[host.CommanderID]
	if room == nil || !room.seated(b.CommanderID) {
		t.Fatal("b seated in the host's room")
	}
	// b not ready; b not the host: refused
	startRoom(t, game, host)
	startRoom(t, game, b)
	if room.phase != playWait || len(room.players()) != 2 {
		t.Fatalf("refused starts: phase %d players %v", room.phase, room.players())
	}
	// b not the host, even with everyone else ready (the host never is
	// through CS_23015: set by hand here): refused
	room.ready[b.CommanderID] = true
	room.ready[host.CommanderID] = true
	startRoom(t, game, b)
	delete(room.ready, host.CommanderID)
	if room.phase != playWait || len(room.players()) != 2 {
		t.Fatalf("b started the host's room: phase %d players %v", room.phase, room.players())
	}
	// everyone seated ready (not the host): bots fill the room, the load starts
	startRoom(t, game, host)
	if room.phase != playLoading || !room.full() || len(room.players()) != 4 || room.game != nil {
		t.Fatalf("start: phase %d full %v players %v", room.phase, room.full(), room.players())
	}
	for _, id := range room.players() {
		want := uint32(0)
		if isPlayBot(id) {
			want = 100
		}
		if load, ok := room.loads[id]; !ok || load != want {
			t.Fatalf("load of %d: %d (%v), want %d", id, load, ok, want)
		}
	}
	// loading already: nothing more
	startRoom(t, game, host)
	if room.phase != playLoading || len(room.players()) != 4 {
		t.Fatalf("a second start: phase %d players %v", room.phase, room.players())
	}
	game.closePlayRoom(room)

	// a MATCH room queues for a table, bots only after its wait
	cc := c[2]
	createRoom(t, game, cc, playRoomMatch, gameTypeCheatBar)
	match := pr.rooms[cc.CommanderID]
	if match == nil || match.kind != playRoomMatch || match.phase != playWait {
		t.Fatal("c's MATCH room")
	}
	before := time.Now()
	startRoom(t, game, cc)
	if match.phase != playMatching || match.matchSince.Before(before) || match.botAfter <= 0 || match.score != 0 {
		t.Fatalf("queued: phase %d since %v bot wait %v score %d", match.phase, match.matchSince, match.botAfter, match.score)
	}
	// queued already: nothing changes (the queue time set back a minute by
	// hand first, so a restarted clock shows even within one clock tick)
	since := match.matchSince.Add(-time.Minute)
	match.matchSince = since
	startRoom(t, game, cc)
	if match.phase != playMatching || !match.matchSince.Equal(since) {
		t.Fatalf("queued again: phase %d since %v, was %v", match.phase, match.matchSince, since)
	}
}

func TestPlayRoomHandlerMatchReady(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b := c[0], c[1]
	bot1, bot2 := uint32(playBotBase+1), uint32(playBotBase+2)

	// outside a table: a refusal is fine, an accept refused, no cooldown
	acceptTable(t, game, host, 0)
	acceptTable(t, game, host, 1)
	if _, ok := pr.penalties[host.CommanderID]; ok || len(pr.rooms) != 0 {
		t.Fatalf("outside a table: cooldown %v rooms %d", ok, len(pr.rooms))
	}

	table := func() *playRoom {
		room := leaveRoom(game, host.CommanderID, playRoomMatch, playReady, []uint32{host.CommanderID, b.CommanderID, bot1, bot2}, nil)
		room.accepted = map[uint32]bool{bot1: true, bot2: true}
		room.deadline = time.Now().Add(playRoomRules.refuseTime)
		return room
	}

	// the host accepts (twice: the same), b not yet: still being accepted
	room := table()
	acceptTable(t, game, host, 1)
	acceptTable(t, game, host, 1)
	if room.phase != playReady || !room.accepted[host.CommanderID] || room.accepted[b.CommanderID] {
		t.Fatalf("one accepted: phase %d accepted %v", room.phase, room.accepted)
	}
	// b accepts too: the load starts
	acceptTable(t, game, b, 1)
	if room.phase != playLoading || room.game != nil || room.loads[host.CommanderID] != 0 || room.loads[b.CommanderID] != 0 || room.loads[bot1] != 100 || room.loads[bot2] != 100 {
		t.Fatalf("all accepted: phase %d loads %v", room.phase, room.loads)
	}
	if len(pr.penalties) != 0 {
		t.Fatalf("cooldowns after accepting: %v", pr.penalties)
	}
	// accepting a game being loaded: refused, nothing changes
	acceptTable(t, game, b, 1)
	if room.phase != playLoading {
		t.Fatalf("an accept while loading: phase %d", room.phase)
	}
	game.closePlayRoom(room)

	// b refuses: b's cooldown, the table closes, the one who accepted none
	room = table()
	room.accepted[host.CommanderID] = true
	before := time.Now()
	acceptTable(t, game, b, 0)
	if until, ok := pr.penalties[b.CommanderID]; !ok || until.Before(before.Add(playRoomRules.penalty)) {
		t.Fatalf("the refuser's cooldown %v (%v)", until, ok)
	}
	if _, ok := pr.penalties[host.CommanderID]; ok {
		t.Fatal("the one who accepted got a cooldown")
	}
	if pr.rooms[host.CommanderID] != nil || pr.of[host.CommanderID] != nil || pr.of[b.CommanderID] != nil {
		t.Fatal("the refused table is still open")
	}

	// a lobby room: an accept is refused, a refusal does nothing
	delete(pr.penalties, b.CommanderID)
	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	lobby := pr.rooms[host.CommanderID]
	acceptTable(t, game, host, 1)
	acceptTable(t, game, host, 0)
	if lobby == nil || pr.rooms[host.CommanderID] != lobby || lobby.phase != playWait || len(lobby.accepted) != 0 {
		t.Fatal("accept / refuse in a lobby room changed it")
	}
	if _, ok := pr.penalties[host.CommanderID]; ok {
		t.Fatal("a refusal in a lobby room gave a cooldown")
	}
}

func TestPlayRoomHandlerInviteRefused(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b, d := c[0], c[1], c[3]
	target := c[2].CommanderID
	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	room := pr.rooms[host.CommanderID]
	if room == nil {
		t.Fatal("the host's room")
	}
	none := func(what string, invites int) {
		t.Helper()
		if len(room.invited) != 0 || len(pr.invites) != invites {
			t.Fatalf("%s: invited %v invites %v", what, room.invited, pr.invites)
		}
	}

	// itself, a bot, someone offline: refused
	inviteTo(t, game, host, host.CommanderID)
	inviteTo(t, game, host, playBotBase+1)
	inviteTo(t, game, host, target)
	none("self, bot, offline", 0)

	// the target online (no connection behind it: nothing may reach it)
	game.online.mu.Lock()
	if game.online.clients == nil {
		game.online.clients = map[uint32]*connection.Client{}
	}
	game.online.clients[target] = &connection.Client{CommanderID: target}
	game.online.mu.Unlock()
	t.Cleanup(func() {
		game.online.mu.Lock()
		delete(game.online.clients, target)
		game.online.mu.Unlock()
	})
	if !game.isOnline(target) {
		t.Fatal("the target online")
	}

	// in the room already: refused
	pr.of[target] = room
	inviteTo(t, game, host, target)
	delete(pr.of, target)
	none("in the room already", 0)

	// invited a moment ago: refused, the time kept
	key := [2]uint32{host.CommanderID, target}
	at := time.Now().Add(-time.Second)
	pr.invites[key] = at
	inviteTo(t, game, host, target)
	if got := pr.invites[key]; !got.Equal(at) {
		t.Fatalf("the invitation time moved: %v, was %v", got, at)
	}
	none("invited a moment ago", 1)
	delete(pr.invites, key)

	// the room out of the lobby: refused
	room.phase = playMatching
	inviteTo(t, game, host, target)
	room.phase = playWait
	none("out of the lobby", 0)

	// outside a room: refused
	inviteTo(t, game, b, target)
	none("outside a room", 0)

	// from a MATCH room: refused
	createRoom(t, game, d, playRoomMatch, gameTypeCheatBar)
	match := pr.rooms[d.CommanderID]
	if match == nil || match.kind != playRoomMatch {
		t.Fatal("d's MATCH room")
	}
	inviteTo(t, game, d, target)
	if len(match.invited) != 0 {
		t.Fatalf("invited to a MATCH room: %v", match.invited)
	}
	none("from a MATCH room", 0)
}

func TestPlayRoomHandlerLoad(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b, watcher := c[0], c[1], c[2]
	bot1, bot2 := uint32(playBotBase+1), uint32(playBotBase+2)

	loadScene(t, game, host, 50) // outside a room: refused, nothing
	if len(pr.rooms) != 0 {
		t.Fatalf("a load outside a room opened %d rooms", len(pr.rooms))
	}

	room := leaveRoom(game, host.CommanderID, playRoomMatch, playLoading, []uint32{host.CommanderID, b.CommanderID, bot1, bot2}, []uint32{watcher.CommanderID})
	room.loads = map[uint32]uint32{host.CommanderID: 0, b.CommanderID: 0, bot1: 100, bot2: 100}
	room.deadline = time.Now().Add(playLoadTime)
	loadScene(t, game, host, 40)
	loadScene(t, game, host, 20)     // never back
	loadScene(t, game, b, 150)       // at most 100
	loadScene(t, game, watcher, 100) // a spectator: refused
	if room.loads[host.CommanderID] != 40 || room.loads[b.CommanderID] != 100 {
		t.Fatalf("loads %v, want host 40 b 100", room.loads)
	}
	if _, ok := room.loads[watcher.CommanderID]; ok {
		t.Fatal("the spectator's load was kept")
	}
	if room.phase != playLoading || room.game != nil {
		t.Fatalf("not everyone loaded: phase %d game %v", room.phase, room.game != nil)
	}
	// the last one loads: the game starts
	loadScene(t, game, host, 100)
	if room.phase != playPlaying || room.game == nil || room.game.seatOf(b.CommanderID) == nil {
		t.Fatalf("everyone loaded: phase %d game %v", room.phase, room.game != nil)
	}
	// back in the game: the load is over at once, nothing changes
	loadScene(t, game, host, 10)
	if room.phase != playPlaying || room.loads[host.CommanderID] != 100 {
		t.Fatalf("a load while playing: phase %d load %d", room.phase, room.loads[host.CommanderID])
	}
	game.closePlayRoom(room)

	// a lobby room: refused
	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	lobby := pr.rooms[host.CommanderID]
	loadScene(t, game, host, 100)
	if lobby == nil || lobby.phase != playWait || len(lobby.loads) != 0 {
		t.Fatal("a load in a lobby room changed it")
	}
}
