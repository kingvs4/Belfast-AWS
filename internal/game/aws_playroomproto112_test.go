package game

import (
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 112 (2026-12-12): what the client is shown of a room: its state
// (PlayFlag), PTGC_ROOM (proto: ready list without the host) and
// PTGC_ROOM_SIMPLE (simple: the host's name, the seated count), the lobby
// order (sortedRooms), the looks per game type (playRoomViews) and a bot
// (newPlayBot).

func TestPlayRoomState(t *testing.T) {
	room := &playRoom{teams: [][]uint32{{1, 0}}}
	for _, c := range []struct {
		phase playPhase
		seats []uint32
		want  uint32
	}{
		{playWait, []uint32{1, 0}, playRoomStateWait},
		{playWait, []uint32{1, 2}, playRoomStateFull},
		{playMatching, []uint32{1, 0}, playRoomStateWait},
		{playReady, []uint32{1, 2}, playRoomStateFull},
		{playLoading, []uint32{1, 0}, playRoomStatePlaying},
		{playLoading, []uint32{1, 2}, playRoomStatePlaying},
		{playPlaying, []uint32{1, 2}, playRoomStatePlaying},
	} {
		room.phase, room.teams[0] = c.phase, slices.Clone(c.seats)
		if got := room.state(); got != c.want {
			t.Errorf("state of phase %d seats %v = %d, want %d", c.phase, c.seats, got, c.want)
		}
	}
}

func TestPlayRoomProto(t *testing.T) {
	host, a, b, watcher := uint32(11), uint32(12), uint32(13), uint32(14)
	room := &playRoom{id: host, kind: playRoomCommon, gameType: gameTypeCheatBar,
		teams:   [][]uint32{{a, host}, {b, 0}},
		order:   []uint32{host, watcher, a, b},
		ready:   map[uint32]bool{host: true, b: true, watcher: true},
		members: map[uint32]*protobuf.PTGC_PLAYER{}}
	for _, id := range room.order {
		room.members[id] = &protobuf.PTGC_PLAYER{Id: proto.Uint32(id), Name: proto.String(string(rune('A' + id - host)))}
	}
	p := room.proto()
	if p.GetId() != host || p.GetType() != playRoomCommon || p.GetGameType() != gameTypeCheatBar || p.GetPlayFlag() != playRoomStateWait {
		t.Fatalf("PTGC_ROOM id %d type %d game %d flag %d", p.GetId(), p.GetType(), p.GetGameType(), p.GetPlayFlag())
	}
	// ready: the seated but the host, by seat
	if !slices.Equal(p.GetReadyList(), []uint32{b}) {
		t.Fatalf("ready list %v, want [%d] (not the host, not a spectator)", p.GetReadyList(), b)
	}
	var players []uint32
	for _, player := range p.GetPlayerList() {
		players = append(players, player.GetId())
	}
	if !slices.Equal(players, room.order) {
		t.Fatalf("player list %v, want %v (by arrival)", players, room.order)
	}
	if len(p.GetTeamList()) != 2 || !slices.Equal(p.GetTeamList()[0].GetUserIdList(), []uint32{a, host}) || !slices.Equal(p.GetTeamList()[1].GetUserIdList(), []uint32{b, 0}) {
		t.Fatalf("team list %v", p.GetTeamList())
	}
	// a copy: the room seating someone later doesn't change what was sent
	room.teams[1][1] = watcher
	if p.GetTeamList()[1].GetUserIdList()[1] != 0 {
		t.Fatal("the team list sent shares the room's seats")
	}
	room.teams[1][1] = 0

	s := room.simple()
	if s.GetId() != host || s.GetName() != "A" || s.GetPlayerNum() != 3 || s.GetType() != playRoomCommon || s.GetGameType() != gameTypeCheatBar || s.GetPlayFlag() != playRoomStateWait {
		t.Fatalf("PTGC_ROOM_SIMPLE id %d name %q players %d flag %d", s.GetId(), s.GetName(), s.GetPlayerNum(), s.GetPlayFlag())
	}
	room.teams[1][1] = watcher
	if s := room.simple(); s.GetPlayerNum() != 4 || s.GetPlayFlag() != playRoomStateFull {
		t.Fatalf("full room: players %d flag %d", s.GetPlayerNum(), s.GetPlayFlag())
	}
}

func TestPlayRoomSortedByCreation(t *testing.T) {
	now := time.Now()
	rooms := map[uint32]*playRoom{
		1: {id: 1, created: now.Add(2 * time.Second)},
		2: {id: 2, created: now},
		3: {id: 3, created: now.Add(time.Second)},
		4: {id: 4, created: now.Add(-time.Minute)},
	}
	var ids []uint32
	for _, room := range sortedRooms(rooms) {
		ids = append(ids, room.id)
	}
	if !slices.Equal(ids, []uint32{4, 2, 3, 1}) {
		t.Fatalf("lobby order %v, want [4 2 3 1] (oldest first)", ids)
	}
}

func TestPlayRoomViews(t *testing.T) {
	playRoomScoreFixture(t)
	if playRoomRules.defaultShip != 10703 {
		t.Fatalf("bar_default_character = %d, want 10703", playRoomRules.defaultShip)
	}
	types := []uint32{101, 105, 106, 107} // mode_room but 0
	stored := []db.CommanderPlayRoomView{
		{GameType: 105, ShipID: 20101, SkinID: 3, Color: 2, DressList: db.IDList{7, 8}},
		{GameType: 999, ShipID: 1}, // not a mode_room game type
	}
	check := func(views []*protobuf.PTGC_GAME_USER_VIEW, ship uint32) {
		t.Helper()
		var got []uint32
		for _, v := range views {
			got = append(got, v.GetGameType())
		}
		if !slices.Equal(got, types) {
			t.Fatalf("game types %v, want %v", got, types)
		}
		for _, v := range views {
			if v.GetGameType() == 105 {
				if v.GetShipId() != 20101 || v.GetSkinId() != 3 || v.GetColor() != 2 || !slices.Equal(v.GetDressList(), []uint32{7, 8}) {
					t.Errorf("stored view of 105: ship %d skin %d color %d dress %v", v.GetShipId(), v.GetSkinId(), v.GetColor(), v.GetDressList())
				}
				continue
			}
			if v.GetShipId() != ship || v.GetSkinId() != 0 || v.GetColor() != 0 || len(v.GetDressList()) != 0 {
				t.Errorf("view of %d: ship %d skin %d color %d dress %v, want ship %d and nothing else", v.GetGameType(), v.GetShipId(), v.GetSkinId(), v.GetColor(), v.GetDressList(), ship)
			}
		}
	}
	check(playRoomViews(stored, 0), 10703)     // a commander: bar_default_character
	check(playRoomViews(stored, 30201), 30201) // a bot: its own ship
}

func TestPlayRoomNewBot(t *testing.T) {
	game, _, _ := playRoomLeaveFixture(t)
	pr := &game.playRooms
	if len(islandBotLooks) == 0 {
		t.Fatal("no island_chara_template ship a bot can sit as")
	}
	pr.nextBot = 0
	first, second := pr.newPlayBot(0), pr.newPlayBot(37)
	if first.GetId() != playBotBase+1 || second.GetId() != playBotBase+2 || !isPlayBot(first.GetId()) {
		t.Fatalf("bot ids %#x %#x, want %#x %#x", first.GetId(), second.GetId(), playBotBase+1, playBotBase+2)
	}
	if first.GetLevel() != 1 || second.GetLevel() != 37 {
		t.Fatalf("bot levels %d %d, want 1 (at least) and 37", first.GetLevel(), second.GetLevel())
	}
	for _, bot := range []*protobuf.PTGC_PLAYER{first, second} {
		views := bot.GetUserView()
		if len(views) == 0 {
			t.Fatal("a bot without looks")
		}
		ship := views[0].GetShipId()
		if !slices.Contains(islandBotLooks, ship) {
			t.Fatalf("bot sits as %d, not an island ship character", ship)
		}
		for _, v := range views {
			if v.GetShipId() != ship {
				t.Fatalf("bot looks differ by game type: %d and %d", ship, v.GetShipId())
			}
		}
		if bot.GetName() != islandCharas[ship].Name || bot.GetName() == "" || bot.GetGuildName() != "" {
			t.Fatalf("bot %d name %q guild %q, want %q", ship, bot.GetName(), bot.GetGuildName(), islandCharas[ship].Name)
		}
		_, icon := shipTemplates[ship*10+1]
		if icon && bot.GetDisplay().GetIcon() != ship*10+1 || !icon && bot.GetDisplay().Icon != nil {
			t.Fatalf("bot %d icon %d (template %d known %v)", ship, bot.GetDisplay().GetIcon(), ship*10+1, icon)
		}
	}
	// the icon, by ship: with a ship template, its icon; without, none
	saved := islandBotLooks
	t.Cleanup(func() { islandBotLooks = saved })
	withIcon, without := uint32(0), uint32(0)
	for _, ship := range saved {
		if _, ok := shipTemplates[ship*10+1]; ok {
			if withIcon == 0 {
				withIcon = ship
			}
		} else if without == 0 {
			without = ship
		}
	}
	if without == 0 {
		without = 99999 // no island ship lacks a template: a made-up one
	}
	if _, ok := shipTemplates[without*10+1]; ok {
		t.Fatalf("ship %d has a template", without)
	}
	if withIcon == 0 {
		t.Fatal("no island ship character with a ship template")
	}
	islandBotLooks = []uint32{withIcon}
	if icon := pr.newPlayBot(1).GetDisplay().GetIcon(); icon != withIcon*10+1 {
		t.Fatalf("bot as %d: icon %d, want %d", withIcon, icon, withIcon*10+1)
	}
	islandBotLooks = []uint32{without}
	if display := pr.newPlayBot(1).GetDisplay(); display.Icon != nil {
		t.Fatalf("bot as %d (no template): icon %d, want none", without, display.GetIcon())
	}
	islandBotLooks = saved

	// the counter wraps at 0x0FFFFFFF: the id comes back to playBotBase
	pr.nextBot = 0x0FFFFFFE
	if id := pr.newPlayBot(1).GetId(); id != playBotBase || !isPlayBot(id) {
		t.Fatalf("bot id at the wrap %#x, want %#x", id, uint32(playBotBase))
	}
}
