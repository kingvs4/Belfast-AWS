package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 114 (2026-12-12): the lobby's requests (CS_23005 create / switch,
// CS_23007 join, CS_23009 seat / spectate, CS_23015 ready, CS_23013 kick,
// CS_23011 exit) through their handlers. The replies stay in the client's
// unexported buffers, so what is checked is the lobby they leave behind.
// The lobby's timers (playRoomLoop) are kept from starting: its Once is
// spent before the first request.

func playRoomHandlerFixture(t *testing.T) (*Game, []*connection.Client) {
	t.Helper()
	game, player, _ := playRoomLeaveFixture(t)
	if !playRoomsOn {
		t.Fatal("the play rooms are off")
	}
	game.playRooms.loop.Do(func() {}) // no timers in these tests
	clients := []*connection.Client{{CommanderID: player.ID}}
	registered := time.Now().Add(-time.Hour).Unix()
	for _, params := range []db.CreateCommanderParams{
		{AccountID: 70001, Name: "RoomB", StarterShip: 101171, RegisteredAt: registered},
		{AccountID: 70002, Name: "RoomC", StarterShip: 101171, RegisteredAt: registered},
		{AccountID: 70003, Name: "RoomD", StarterShip: 101171, RegisteredAt: registered},
	} {
		commander, err := game.DB.CreateCommander(context.Background(), params)
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, &connection.Client{CommanderID: commander.ID})
	}
	return game, clients
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func createRoom(t *testing.T, game *Game, client *connection.Client, kind, gameType uint32) {
	t.Helper()
	must(t, game.handlePlayRoomCreate(client, &protobuf.CS_23005{Type: proto.Uint32(kind), GameType: proto.Uint32(gameType)}))
}

func joinRoom(t *testing.T, game *Game, client *connection.Client, room uint32) {
	t.Helper()
	must(t, game.handlePlayRoomJoin(client, &protobuf.CS_23007{RoomId: proto.Uint32(room)}))
}

func TestPlayRoomHandlerCreateJoin(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b, cc, d := c[0], c[1], c[2], c[3]

	// refused: game type 0, a type out of range, MATCH of a game without one
	createRoom(t, game, b, playRoomCommon, 0)
	createRoom(t, game, b, 4, gameTypeCheatBar)
	createRoom(t, game, b, playRoomMatch, 105)
	if len(pr.rooms) != 0 || pr.of[b.CommanderID] != nil {
		t.Fatalf("refused creations opened %d rooms", len(pr.rooms))
	}

	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	room := pr.rooms[host.CommanderID]
	if room == nil || pr.of[host.CommanderID] != room || room.kind != playRoomCommon || room.gameType != gameTypeCheatBar || !room.seated(host.CommanderID) || room.phase != playWait {
		t.Fatalf("created room %+v", room)
	}
	if len(room.teams) != len(modeRooms[gameTypeCheatBar].Count) {
		t.Fatalf("%d teams, want mode_room's %d", len(room.teams), len(modeRooms[gameTypeCheatBar].Count))
	}

	joinRoom(t, game, b, host.CommanderID)
	joinRoom(t, game, b, host.CommanderID) // again: nothing more
	if pr.of[b.CommanderID] != room || !room.seated(b.CommanderID) || !slices.Equal(room.order, []uint32{host.CommanderID, b.CommanderID}) {
		t.Fatalf("after b joined: order %v teams %v", room.order, room.teams)
	}
	// the host joining its own room: nothing (it doesn't leave and come back)
	joinRoom(t, game, host, host.CommanderID)
	if room.id != host.CommanderID || pr.rooms[host.CommanderID] != room || !slices.Equal(room.order, []uint32{host.CommanderID, b.CommanderID}) {
		t.Fatalf("the host rejoined: id %d order %v", room.id, room.order)
	}

	// a PERSON room of d; c's quick join goes to the COMMON room
	createRoom(t, game, d, playRoomPerson, gameTypeCheatBar)
	personal := pr.rooms[d.CommanderID]
	if personal == nil || personal.kind != playRoomPerson {
		t.Fatal("d's PERSON room")
	}
	joinRoom(t, game, cc, 0)
	if pr.of[cc.CommanderID] != room || !room.seated(cc.CommanderID) {
		t.Fatalf("quick join: c in %v", pr.of[cc.CommanderID])
	}

	// not invited to the PERSON room: refused, c stays; invited: c moves
	joinRoom(t, game, cc, d.CommanderID)
	if pr.of[cc.CommanderID] != room || slices.Contains(personal.order, cc.CommanderID) {
		t.Fatal("joined a PERSON room uninvited")
	}
	personal.invited[cc.CommanderID] = true
	joinRoom(t, game, cc, d.CommanderID)
	if pr.of[cc.CommanderID] != personal || !personal.seated(cc.CommanderID) || slices.Contains(room.order, cc.CommanderID) || room.seated(cc.CommanderID) {
		t.Fatalf("invited join: c in the PERSON room %v, still in the first %v", pr.of[cc.CommanderID] == personal, slices.Contains(room.order, cc.CommanderID))
	}

	// the host switches its room to PERSON: the same room
	createRoom(t, game, host, playRoomPerson, gameTypeCheatBar)
	if pr.rooms[host.CommanderID] != room || room.kind != playRoomPerson || len(pr.rooms) != 2 || !slices.Equal(room.order, []uint32{host.CommanderID, b.CommanderID}) {
		t.Fatalf("switch: kind %d rooms %d order %v", room.kind, len(pr.rooms), room.order)
	}

	// a quick join with no COMMON room: nothing
	joinRoom(t, game, c[0], 0)
	if pr.of[host.CommanderID] != room {
		t.Fatal("a failed quick join moved the host")
	}
}

func TestPlayRoomHandlerSeatsReadyKickExit(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	host, b, cc, d := c[0], c[1], c[2], c[3]
	createRoom(t, game, host, playRoomCommon, gameTypeCheatBar)
	room := pr.rooms[host.CommanderID]
	joinRoom(t, game, b, host.CommanderID)
	joinRoom(t, game, cc, host.CommanderID)
	ready := func(client *connection.Client, arg uint32) {
		t.Helper()
		must(t, game.handlePlayRoomReady(client, &protobuf.CS_23015{Arg: proto.Uint32(arg)}))
	}
	switchTo := func(client *connection.Client, team uint32) {
		t.Helper()
		must(t, game.handlePlayRoomSwitchViewer(client, &protobuf.CS_23009{TeamId: proto.Uint32(team)}))
	}
	kick := func(client *connection.Client, target uint32) {
		t.Helper()
		must(t, game.handlePlayRoomKick(client, &protobuf.CS_23013{UserId: proto.Uint32(target)}))
	}
	exit := func(client *connection.Client) {
		t.Helper()
		must(t, game.handlePlayRoomExit(client, &protobuf.CS_23011{}))
	}

	// ready: not the host; 1 / 0, nothing else
	ready(host, 1)
	ready(b, 1)
	if room.ready[host.CommanderID] || !room.ready[b.CommanderID] {
		t.Fatalf("ready host %v b %v", room.ready[host.CommanderID], room.ready[b.CommanderID])
	}
	ready(b, 2)
	if !room.ready[b.CommanderID] {
		t.Fatal("ready arg 2 changed it")
	}
	ready(b, 0)
	if room.ready[b.CommanderID] {
		t.Fatal("ready 0 kept it")
	}

	// spectate: not the host; a seated player stands up, readiness gone
	ready(b, 1)
	switchTo(host, 0)
	switchTo(b, 0)
	if !room.seated(host.CommanderID) || room.seated(b.CommanderID) || room.ready[b.CommanderID] || room.viewers() != 1 {
		t.Fatalf("spectate: host seated %v b seated %v ready %v viewers %d", room.seated(host.CommanderID), room.seated(b.CommanderID), room.ready[b.CommanderID], room.viewers())
	}
	// a spectator spectating, a full team, a team that isn't there: refused
	switchTo(b, 0)
	switchTo(b, 1)
	switchTo(b, uint32(len(room.teams)+1))
	if room.seated(b.CommanderID) {
		t.Fatalf("b seated by a refused switch: %v", room.teams)
	}
	// the team of the free seat (1-based)
	free := 0
	for i, seats := range room.teams {
		if slices.Contains(seats, 0) {
			free = i
			break
		}
	}
	switchTo(b, uint32(free+1))
	if !slices.Contains(room.teams[free], b.CommanderID) {
		t.Fatalf("b not seated in team %d: %v", free+1, room.teams)
	}
	// seated already: another team's free seat is refused
	last := len(room.teams) - 1
	if !slices.Contains(room.teams[last], 0) {
		t.Fatalf("no free seat in the last team: %v", room.teams)
	}
	switchTo(b, uint32(last+1))
	if slices.Contains(room.teams[last], b.CommanderID) {
		t.Fatalf("a seated player took a second seat: %v", room.teams)
	}

	// kick: only the host, not itself, only someone in its room (d is in
	// a room of its own)
	createRoom(t, game, d, playRoomCommon, gameTypeCheatBar)
	own := pr.rooms[d.CommanderID]
	kick(b, cc.CommanderID)
	kick(host, host.CommanderID)
	kick(host, d.CommanderID)
	if pr.of[cc.CommanderID] != room || pr.of[host.CommanderID] != room || len(room.order) != 3 {
		t.Fatalf("refused kicks changed the room: order %v", room.order)
	}
	if own == nil || pr.of[d.CommanderID] != own || !own.seated(d.CommanderID) {
		t.Fatal("kicking d from another room touched d's own")
	}
	room.invited[cc.CommanderID] = true
	kick(host, cc.CommanderID)
	if _, member := room.members[cc.CommanderID]; member || pr.of[cc.CommanderID] != nil || room.seated(cc.CommanderID) || room.invited[cc.CommanderID] {
		t.Fatalf("kicked c: member %v of %v invited %v", member, pr.of[cc.CommanderID] != nil, room.invited[cc.CommanderID])
	}

	// exit: b goes, the room stays the host's; the host goes, it closes
	exit(b)
	if pr.of[b.CommanderID] != nil || slices.Contains(room.order, b.CommanderID) || pr.rooms[host.CommanderID] != room {
		t.Fatal("b's exit")
	}
	exit(host)
	if pr.of[host.CommanderID] != nil || pr.rooms[host.CommanderID] != nil || len(pr.rooms) != 1 {
		t.Fatalf("the host's exit: %d rooms", len(pr.rooms))
	}
	exit(d)
	if len(pr.rooms) != 0 {
		t.Fatalf("d's exit: %d rooms", len(pr.rooms))
	}
	exit(d) // outside any room: nothing

	// ready / spectate / kick outside a room: refused, nothing changes
	ready(d, 1)
	switchTo(d, 1)
	kick(d, host.CommanderID)
	if len(pr.rooms) != 0 || len(pr.of) != 0 {
		t.Fatalf("requests outside a room: rooms %d of %d", len(pr.rooms), len(pr.of))
	}
}

func TestPlayRoomHandlerMatchCooldown(t *testing.T) {
	game, c := playRoomHandlerFixture(t)
	pr := &game.playRooms
	pr.punish(c[3].CommanderID, time.Now())
	createRoom(t, game, c[3], playRoomMatch, gameTypeCheatBar)
	if pr.rooms[c[3].CommanderID] != nil {
		t.Fatal("a MATCH room opened during the cooldown")
	}
	// a lobby room during the cooldown is fine
	createRoom(t, game, c[3], playRoomCommon, gameTypeCheatBar)
	if room := pr.rooms[c[3].CommanderID]; room == nil || room.kind != playRoomCommon {
		t.Fatal("a COMMON room refused during the cooldown")
	}
	createRoom(t, game, c[2], playRoomMatch, gameTypeCheatBar)
	if room := pr.rooms[c[2].CommanderID]; room == nil || room.kind != playRoomMatch || room.phase != playWait {
		t.Fatal("a MATCH room without a cooldown")
	}
	// nobody joins a MATCH room
	joinRoom(t, game, c[1], c[2].CommanderID)
	if pr.of[c[1].CommanderID] != nil {
		t.Fatal("joined a MATCH room")
	}
	// the list: no error, nothing changes
	must(t, game.handlePlayRoomList(c[1], &protobuf.CS_23001{}))
	if len(pr.rooms) != 2 {
		t.Fatalf("%d rooms after the list", len(pr.rooms))
	}

	// the quick join takes the fullest COMMON room with a free seat: c[0]'s
	// (2 seated) before c[3]'s (1); c[2] leaves its MATCH room for it
	createRoom(t, game, c[0], playRoomCommon, gameTypeCheatBar)
	joinRoom(t, game, c[1], c[0].CommanderID)
	fullest := pr.rooms[c[0].CommanderID]
	if fullest == nil || len(fullest.players()) != 2 || len(pr.rooms[c[3].CommanderID].players()) != 1 {
		t.Fatal("the two COMMON rooms")
	}
	joinRoom(t, game, c[2], 0)
	if pr.of[c[2].CommanderID] != fullest || pr.rooms[c[2].CommanderID] != nil {
		t.Fatalf("quick join: in the fullest %v, MATCH room left %v", pr.of[c[2].CommanderID] == fullest, pr.rooms[c[2].CommanderID] == nil)
	}
}
