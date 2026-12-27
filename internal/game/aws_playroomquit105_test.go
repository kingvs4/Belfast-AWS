package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 105 (2026-12-12): quitRanked (playroom.go), a commander leaving a
// game being loaded or played: in a ranked (MATCH) room it costs the last
// rank's points (rank = the players at the table) and a matchmaking
// cooldown of match_time_limit (50 s); both are GUESSes of the code. The
// score is saved when the outbox is flushed. Other rooms cost nothing.
func TestPlayRoomQuitRanked(t *testing.T) {
	game, player := playRoomScoreFixture(t)
	game.playRooms.init()
	ctx := context.Background()
	if playRoomRules.penalty != 50*time.Second {
		t.Fatalf("match_time_limit %v, want 50s", playRoomRules.penalty)
	}
	if err := game.DB.SetPlayRoomScore(ctx, db.SetPlayRoomScoreParams{CommanderID: player.ID, GameType: gameTypeCheatBar, Season: playRoomSeasonAct, Score: 1400, MaxScore: 1500}); err != nil {
		t.Fatal(err)
	}
	score := func(want uint32) {
		t.Helper()
		if row, ok := playRoomRow(t, game, player.ID, playRoomSeasonAct); !ok || row.Score != want || row.MaxScore != 1500 {
			t.Fatalf("score row %+v (%v), want %d / best 1500", row, ok, want)
		}
	}
	room := func(kind uint32, bots int) *playRoom {
		seats := []uint32{player.ID}
		for i := 1; i <= bots; i++ {
			seats = append(seats, playBotBase+uint32(i))
		}
		return &playRoom{id: player.ID, kind: kind, gameType: gameTypeCheatBar, teams: [][]uint32{seats}}
	}
	now := time.Now()

	// a table of four: the 4th's points (1400-1599: -20), saved on flush
	box := game.playOutbox(nil)
	game.quitRanked(box, room(playRoomMatch, 3), player.ID, now)
	score(1400)
	box.flush()
	score(1380)
	if st := state(t, game, player.ID, playRoomSeasonAct); st.Data1 != 1380 || st.Data2 != 1500 {
		t.Fatalf("990013 data1 %d data2 %d, want 1380 / 1500", st.Data1, st.Data2)
	}
	if got, want := game.playRooms.cooldown(player.ID, now), uint32(now.Add(50*time.Second).Unix()); got != want {
		t.Fatalf("cooldown %d, want %d", got, want)
	}
	if got := game.playRooms.cooldown(player.ID, now.Add(51*time.Second)); got != 0 {
		t.Fatalf("cooldown after 51 s: %d, want 0", got)
	}

	// a table of two: the last rank is 2nd (1380 is in 1200-1399: +20)
	box = game.playOutbox(nil)
	game.quitRanked(box, room(playRoomMatch, 1), player.ID, now)
	box.flush()
	score(1400)

	// a lobby room: no points, no cooldown
	delete(game.playRooms.penalties, player.ID)
	box = game.playOutbox(nil)
	game.quitRanked(box, room(playRoomCommon, 3), player.ID, now)
	box.flush()
	score(1400)
	if _, ok := game.playRooms.penalties[player.ID]; ok {
		t.Fatal("leaving a lobby room's game set a cooldown")
	}
}
