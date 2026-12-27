package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 104 (2026-12-12): the play room's season score (playroom.go
// addPlayRoomScore / integralDelta), what the cheat bar's result (SC_23108)
// saves. island_integral_rank: 0-1199 +30/+25/+10/0, 1200-1399 +30/+20/+5/0,
// 1400-1599 +30/+20/+5/-20, 1600-1999 and 2000 +30/+15/0/-30. The season is
// 990013 (type 801, mode_room 101 activity_type).

const playRoomSeasonAct = 990013

func playRoomScoreFixture(t *testing.T) (*Game, db.Commander) {
	t.Helper()
	game, player, _ := fullManualFixture(t)
	if len(integralRanks) == 0 {
		if err := loadPlayRoomData(); err != nil {
			t.Fatal(err)
		}
	}
	if len(integralRanks) != 5 {
		t.Fatalf("island_integral_rank: %d brackets, want 5", len(integralRanks))
	}
	openForTest(t, playRoomSeasonAct)
	return game, player
}

func playRoomRow(t *testing.T, game *Game, commander, season uint32) (db.GetPlayRoomScoreRow, bool) {
	t.Helper()
	row, err := game.DB.GetPlayRoomScore(context.Background(), db.GetPlayRoomScoreParams{CommanderID: commander, GameType: gameTypeCheatBar, Season: season})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return row, true
}

// The bracket is the last whose lower_limit the score reaches, the top one
// above every upper_limit.
func TestPlayRoomIntegralBrackets(t *testing.T) {
	playRoomScoreFixture(t)
	for _, c := range []struct {
		score, rank uint32
		want        int64
	}{
		{0, 1, 30}, {0, 2, 25}, {0, 3, 10}, {1199, 4, 0},
		{1200, 3, 5}, {1399, 2, 20}, {1400, 4, -20}, {1599, 3, 5},
		{1600, 2, 15}, {1999, 4, -30}, {2000, 3, 0}, {5000, 4, -30}, {5000, 9, -30},
	} {
		if got := integralDelta(c.score, c.rank); got != c.want {
			t.Errorf("integralDelta(%d, %d) = %d, want %d", c.score, c.rank, got, c.want)
		}
	}
}

// A ranked game moves the season score by its rank and keeps the best; the
// season activity mirrors them in data1 / data2. An unranked one saves
// nothing.
func TestPlayRoomScoreRankedAndSeason(t *testing.T) {
	game, player := playRoomScoreFixture(t)
	ctx := context.Background()
	season, open := playRoomSeason(gameTypeCheatBar, time.Now())
	if !open || season.ID != playRoomSeasonAct {
		t.Fatalf("season %d open %v, want %d", season.ID, open, playRoomSeasonAct)
	}
	add := func(rank uint32, ranked bool, want uint32) {
		t.Helper()
		got, err := game.addPlayRoomScore(ctx, player.ID, gameTypeCheatBar, rank, ranked)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("rank %d ranked %v: score %d, want %d", rank, ranked, got, want)
		}
	}
	mirror := func(score, best uint32) {
		t.Helper()
		if row, ok := playRoomRow(t, game, player.ID, playRoomSeasonAct); !ok || row.Score != score || row.MaxScore != best {
			t.Fatalf("score row %+v (%v), want %d / %d", row, ok, score, best)
		}
		if st := state(t, game, player.ID, playRoomSeasonAct); st.Data1 != score || st.Data2 != best {
			t.Fatalf("990013 data1 %d data2 %d, want %d / %d", st.Data1, st.Data2, score, best)
		}
	}

	add(1, false, 0)
	if _, ok := playRoomRow(t, game, player.ID, playRoomSeasonAct); ok {
		t.Fatal("an unranked game saved a score")
	}
	add(1, true, 30)
	mirror(30, 30)
	add(3, true, 40)
	add(4, true, 40)
	mirror(40, 40)

	// 1400-1599: the 4th loses 20, the best stays
	if err := game.DB.SetPlayRoomScore(ctx, db.SetPlayRoomScoreParams{CommanderID: player.ID, GameType: gameTypeCheatBar, Season: playRoomSeasonAct, Score: 1400, MaxScore: 1500}); err != nil {
		t.Fatal(err)
	}
	add(4, true, 1380)
	mirror(1380, 1500)
	// 1380 is in 1200-1399: the 2nd gets 20
	add(2, true, 1400)
	mirror(1400, 1500)

	// the season over: the score goes to season 0, the activity is left alone
	closed := activityConfigs[playRoomSeasonAct]
	closed.Time = gamedata.Window{}
	activityConfigs[playRoomSeasonAct] = closed
	add(1, true, 30)
	if row, ok := playRoomRow(t, game, player.ID, 0); !ok || row.Score != 30 {
		t.Fatalf("out of season: row %+v (%v), want 30 in season 0", row, ok)
	}
	if st := state(t, game, player.ID, playRoomSeasonAct); st.Data1 != 1400 {
		t.Fatalf("a closed season's data1 changed: %d", st.Data1)
	}
	// nor is a row written for the empty season (activity 0)
	rows, err := game.DB.ListActivities(ctx, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ActivityID == 0 {
			t.Fatalf("out of season, an activity 0 row was saved: %+v", row)
		}
	}
}

// The score never goes below 0. No bracket of the data can take a score
// under its own loss (the losing brackets start at 1400), so the 0-1199
// bracket's 4th place is made -50 for this test.
func TestPlayRoomScoreNotBelowZero(t *testing.T) {
	game, player := playRoomScoreFixture(t)
	saved := slices.Clone(integralRanks)
	t.Cleanup(func() { integralRanks = saved })
	integralRanks = slices.Clone(saved)
	integralRanks[0].Integral4 = -50
	ctx := context.Background()
	if _, err := game.addPlayRoomScore(ctx, player.ID, gameTypeCheatBar, 1, true); err != nil {
		t.Fatal(err)
	}
	got, err := game.addPlayRoomScore(ctx, player.ID, gameTypeCheatBar, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	if got != 0 {
		t.Fatalf("30 - 50 = %d, want 0", got)
	}
	if row, ok := playRoomRow(t, game, player.ID, playRoomSeasonAct); !ok || row.Score != 0 || row.MaxScore != 30 {
		t.Fatalf("row %+v (%v), want 0 / best 30", row, ok)
	}
}
