package game

import (
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 113 (2026-12-12): the load of a game (loadList: SC_23094;
// startLoading), who still plays a room (anyonePlaying) and the order the
// lobby's outbox runs in (playOutbox: steps run at flush, in order, once).
// What tellTable pushes isn't read: it goes through closures to clients.

func TestPlayRoomLoadList(t *testing.T) {
	a, b := uint32(21), uint32(22)
	bot := uint32(playBotBase + 3)
	deadline := time.Unix(1_800_000_000, 0)
	room := &playRoom{gameType: gameTypeCheatBar, deadline: deadline,
		teams:   [][]uint32{{a, bot}, {0, b}},
		loads:   map[uint32]uint32{a: 40, bot: 100},
		members: map[uint32]*protobuf.PTGC_PLAYER{}}
	for _, id := range []uint32{a, b, bot} {
		room.members[id] = &protobuf.PTGC_PLAYER{Id: proto.Uint32(id)}
	}
	loads := func(msg *protobuf.SC_23094) (ids, values []uint32) {
		for _, l := range msg.GetLoadList() {
			ids, values = append(ids, l.GetUserId()), append(values, l.GetLoad())
		}
		return
	}
	msg := room.loadList(false)
	if msg.GetGameType() != gameTypeCheatBar || msg.GetTime() != uint32(deadline.Unix()) {
		t.Fatalf("SC_23094 game %d time %d, want %d %d", msg.GetGameType(), msg.GetTime(), gameTypeCheatBar, deadline.Unix())
	}
	var players []uint32
	for _, p := range msg.GetPlayerList() {
		players = append(players, p.GetId())
	}
	if !slices.Equal(players, []uint32{a, bot, b}) {
		t.Fatalf("player list %v, want the seated by seat", players)
	}
	if len(msg.GetTeamList()) != 2 || !slices.Equal(msg.GetTeamList()[1].GetUserIdList(), []uint32{0, b}) {
		t.Fatalf("team list %v", msg.GetTeamList())
	}
	if ids, values := loads(msg); !slices.Equal(ids, []uint32{a, bot, b}) || !slices.Equal(values, []uint32{40, 100, 0}) {
		t.Fatalf("loads %v %v, want [%d %d %d] [40 100 0]", ids, values, a, bot, b)
	}
	if _, values := loads(room.loadList(true)); !slices.Equal(values, []uint32{100, 100, 100}) {
		t.Fatalf("loads once over %v, want all 100", values)
	}
	if room.loads[b] != 0 || room.loads[a] != 40 {
		t.Fatalf("loadList changed the loads: %v", room.loads)
	}
}

func TestPlayRoomStartLoading(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	if playLoadTime != 30*time.Second {
		t.Fatalf("playLoadTime %v, want 30s", playLoadTime)
	}
	bot := uint32(playBotBase + 5)
	watcher := other + 1
	room := leaveRoom(game, player.ID, playRoomMatch, playReady, []uint32{player.ID, bot, other, bot + 1}, []uint32{watcher})
	room.ready[player.ID], room.ready[other] = true, true
	now := time.Now()
	box := game.playOutbox(nil)
	game.startLoading(box, room, now)
	box.flush()
	if room.phase != playLoading || !room.deadline.Equal(now.Add(playLoadTime)) {
		t.Fatalf("phase %d deadline %v, want loading until %v", room.phase, room.deadline, now.Add(playLoadTime))
	}
	if len(room.ready) != 0 {
		t.Fatalf("readiness kept: %v", room.ready)
	}
	want := map[uint32]uint32{player.ID: 0, other: 0, bot: 100, bot + 1: 100}
	if len(room.loads) != len(want) {
		t.Fatalf("loads %v, want %v (no spectator)", room.loads, want)
	}
	for id, load := range want {
		if got, ok := room.loads[id]; !ok || got != load {
			t.Fatalf("load of %d = %d (%v), want %d", id, got, ok, load)
		}
	}
	if room.game != nil {
		t.Fatal("the game started with commanders still loading")
	}
}

func TestPlayRoomAnyonePlaying(t *testing.T) {
	game, player, other := playRoomLeaveFixture(t)
	pr := &game.playRooms
	bot := uint32(playBotBase + 8)
	room := leaveRoom(game, player.ID, playRoomMatch, playPlaying, []uint32{player.ID, other, bot, bot + 1}, nil)
	if !game.anyonePlaying(room) {
		t.Fatal("two commanders in it: nobody playing")
	}
	delete(pr.of, player.ID)
	if !game.anyonePlaying(room) {
		t.Fatal("one commander left in it: nobody playing")
	}
	pr.of[other] = &playRoom{} // gone to another room
	if game.anyonePlaying(room) {
		t.Fatal("commanders all elsewhere: still playing")
	}
	bots := leaveRoom(game, bot, playRoomMatch, playPlaying, []uint32{bot, bot + 1, bot + 2, bot + 3}, nil)
	if game.anyonePlaying(bots) {
		t.Fatal("bots only: playing")
	}
}

func TestPlayRoomOutboxOrder(t *testing.T) {
	game, _, _ := playRoomLeaveFixture(t)
	box := game.playOutbox(nil)
	var got []int
	box.do(func() { got = append(got, 1) })
	box.push(playBotBase+1, &protobuf.SC_23096{Reason: proto.Uint32(playRoomOutClosed)}) // a bot: dropped
	box.after(playBotBase+2, &protobuf.SC_23096{Reason: proto.Uint32(playRoomOutClosed)})
	box.do(func() { got = append(got, 2) })
	box.do(func() { got = append(got, 3) })
	if len(got) != 0 {
		t.Fatalf("steps ran before flush: %v", got)
	}
	if len(box.steps) != 5 {
		t.Fatalf("%d steps queued, want 5", len(box.steps))
	}
	box.flush()
	if !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("steps ran %v, want [1 2 3]", got)
	}
	if box.steps != nil {
		t.Fatalf("%d steps left after flush", len(box.steps))
	}
	box.flush()
	if len(got) != 3 {
		t.Fatalf("a second flush ran them again: %v", got)
	}
}
