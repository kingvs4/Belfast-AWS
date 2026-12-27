package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 111 (2026-12-12): the seats of a room (seat / unseat / remove /
// full), who hosts a room once its host is gone (rehost) and who keys a game
// whose host leaves (handOver). D164 covered the host leaving a lobby room
// to the next seated commander and the room closing with commanders gone.

// noEmptyMembers drops the id 0 leaveRoom (补丁 106) makes a member for each
// empty seat; a real room never has one, and humans() would count it.
func noEmptyMembers(room *playRoom) *playRoom {
	delete(room.members, 0)
	room.order = slices.DeleteFunc(room.order, func(id uint32) bool { return id == 0 })
	return room
}

func TestPlayRoomSeats(t *testing.T) {
	room := &playRoom{teams: [][]uint32{make([]uint32, 2), make([]uint32, 2)},
		members: map[uint32]*protobuf.PTGC_PLAYER{}, ready: map[uint32]bool{},
		accepted: map[uint32]bool{}, loads: map[uint32]uint32{}}
	if !room.seat(1, -1) || !room.seat(2, 1) || !room.seat(3, -1) {
		t.Fatalf("seating 1, 2 (team 2), 3: %v", room.teams)
	}
	if room.seat(4, 0) || room.seat(4, 5) {
		t.Fatalf("4 seated in a full team or one that isn't there: %v", room.teams)
	}
	if room.full() {
		t.Fatal("full with a free seat")
	}
	if !room.seat(4, -1) {
		t.Fatalf("4 found no seat: %v", room.teams)
	}
	if want := [][]uint32{{1, 3}, {2, 4}}; !slices.EqualFunc(room.teams, want, slices.Equal[[]uint32]) {
		t.Fatalf("seats %v, want %v (first free seat, by team)", room.teams, want)
	}
	if !room.full() || room.seat(5, -1) {
		t.Fatalf("every seat taken: full %v", room.full())
	}

	// unseat frees the seat and the readiness
	room.ready[3] = true
	room.unseat(3)
	if room.seated(3) || room.teams[0][1] != 0 || room.ready[3] || room.full() {
		t.Fatalf("after unseat(3): %v ready %v", room.teams, room.ready[3])
	}

	// remove takes everything of the member
	for _, id := range []uint32{1, 2, 4} {
		room.members[id] = &protobuf.PTGC_PLAYER{}
		room.order = append(room.order, id)
	}
	room.ready[2], room.accepted[2], room.loads[2] = true, true, 40
	room.remove(2)
	_, member := room.members[2]
	_, accepted := room.accepted[2]
	_, loads := room.loads[2]
	if room.seated(2) || member || room.ready[2] || accepted || loads || !slices.Equal(room.order, []uint32{1, 4}) {
		t.Fatalf("after remove(2): seated %v member %v ready %v accepted %v loads %v order %v",
			room.seated(2), member, room.ready[2], accepted, loads, room.order)
	}
}

func TestPlayRoomRehost(t *testing.T) {
	game, player, _ := playRoomLeaveFixture(t)
	pr := &game.playRooms
	base := player.ID + 2000
	bot := uint32(playBotBase + 7)

	// the host still in it: nothing changes
	room := leaveRoom(game, base+1, playRoomCommon, playWait, []uint32{base + 1, base + 2, 0, 0}, nil)
	room.ready[base+1] = true
	if !pr.rehost(room) || room.id != base+1 || pr.rooms[base+1] != room || !room.ready[base+1] {
		t.Fatalf("host still in: id %d", room.id)
	}

	// the host gone: a seated commander, past a seated bot, before a
	// spectator who came first; it isn't ready any more
	a, b := base+11, base+12
	room = leaveRoom(game, base+10, playRoomCommon, playWait, []uint32{bot, b, 0, 0}, []uint32{a})
	room.order = []uint32{a, bot, b}
	room.ready[b] = true
	if !pr.rehost(room) || room.id != b || pr.rooms[b] != room || pr.rooms[base+10] != nil {
		t.Fatalf("seated commander: id %d, want %d", room.id, b)
	}
	if room.ready[b] || room.seated(a) {
		t.Fatalf("new host ready %v, spectator seated %v", room.ready[b], room.seated(a))
	}

	// nobody seated but bots: the first spectator takes a seat and hosts
	a, b = base+21, base+22
	room = noEmptyMembers(leaveRoom(game, base+20, playRoomCommon, playWait, []uint32{bot, 0, 0, 0}, []uint32{a, b}))
	if !pr.rehost(room) || room.id != a || !room.seated(a) || room.seated(b) || pr.rooms[a] != room {
		t.Fatalf("spectator host: id %d seated %v / %v", room.id, room.seated(a), room.seated(b))
	}

	// a bot hosting: a commander takes over
	a = base + 31
	room = leaveRoom(game, bot, playRoomCommon, playWait, []uint32{bot, a, 0, 0}, nil)
	if !pr.rehost(room) || room.id != a || pr.rooms[a] != room || pr.rooms[bot] == room {
		t.Fatalf("bot host: id %d", room.id)
	}

	// bots in every seat, the spectators can't sit: the room closes, only
	// the pointers to it go
	a, b = base+41, base+42
	elsewhere := &playRoom{}
	room = leaveRoom(game, base+40, playRoomCommon, playWait, []uint32{bot, bot + 1, bot + 2, bot + 3}, []uint32{a, b})
	pr.of[b] = elsewhere
	if pr.rehost(room) {
		t.Fatalf("no seat for a host: kept, id %d", room.id)
	}
	if pr.rooms[base+40] != nil || pr.of[a] != nil || pr.of[b] != elsewhere {
		t.Fatalf("closed: listed %v of[a] %v of[b] elsewhere %v", pr.rooms[base+40] != nil, pr.of[a] != nil, pr.of[b] == elsewhere)
	}
}

func TestPlayRoomHandOver(t *testing.T) {
	game, player, _ := playRoomLeaveFixture(t)
	pr := &game.playRooms
	host, a, b := player.ID+3001, player.ID+3002, player.ID+3003
	bot := uint32(playBotBase + 9)
	hand := func(room *playRoom, id uint32) {
		box := game.playOutbox(nil)
		pr.handOver(box, room, id)
		box.flush()
	}

	// not the host leaving: nothing (a came first, so a hand-over would show)
	room := leaveRoom(game, host, playRoomMatch, playPlaying, []uint32{host, a, b, bot}, nil)
	room.order = []uint32{a, host, b, bot}
	hand(room, b)
	if room.id != host || pr.rooms[host] != room {
		t.Fatalf("a non-host left: id %d", room.id)
	}

	// the host leaves: the first commander still in it, past one gone
	delete(pr.of, a)
	hand(room, host)
	if room.id != b || pr.rooms[b] != room || pr.rooms[host] != nil {
		t.Fatalf("host left: id %d, want %d", room.id, b)
	}

	// a room no more listed under its id: nothing
	delete(pr.rooms, b)
	hand(room, b)
	if room.id != b || pr.rooms[host] != nil {
		t.Fatalf("unlisted room handed over: id %d", room.id)
	}

	// nobody else: it stays under the host
	host = player.ID + 3010
	room = leaveRoom(game, host, playRoomMatch, playPlaying, []uint32{host, bot, bot + 1, bot + 2}, nil)
	hand(room, host)
	if room.id != host || pr.rooms[host] != room {
		t.Fatalf("alone with bots: id %d", room.id)
	}
}
