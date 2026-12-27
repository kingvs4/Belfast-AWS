package game

import (
	"slices"
	"testing"
	"time"
)

// Patch 110: botWait, the wait before bots fill a ranked table, drawn per
// island_integral_rank bracket from gameset barbot_match_waittime
// [bracket, min s, max s] (a GUESS in playroom.go).

// botWaitSeen draws botWait(score) n times and returns the seconds seen; it
// fails on a wait that is not whole seconds or outside [lo, hi].
func botWaitSeen(t *testing.T, score, lo, hi uint32, n int) map[uint32]bool {
	t.Helper()
	seen := map[uint32]bool{}
	for i := 0; i < n; i++ {
		d := botWait(score)
		if d%time.Second != 0 {
			t.Fatalf("botWait(%d) = %v, not whole seconds", score, d)
		}
		s := uint32(d / time.Second)
		if s < lo || s > hi {
			t.Fatalf("botWait(%d) = %ds, want %d..%d", score, s, lo, hi)
		}
		seen[s] = true
	}
	return seen
}

// Each bracket draws from its own row, both ends included.
func TestPlayRoomBotWaitByBracket(t *testing.T) {
	playRoomScoreFixture(t)
	want := [][3]uint32{{1, 10, 15}, {2, 16, 20}, {3, 21, 25}, {4, 26, 30}, {5, 31, 40}}
	if !slices.Equal(playRoomRules.botWait, want) {
		t.Fatalf("barbot_match_waittime = %v, want %v", playRoomRules.botWait, want)
	}
	for _, c := range []struct{ score, lo, hi uint32 }{
		{0, 10, 15}, {1199, 10, 15},
		{1200, 16, 20}, {1399, 16, 20},
		{1400, 21, 25}, {1599, 21, 25},
		{1600, 26, 30}, {1999, 26, 30},
		{2000, 31, 40}, {5000, 31, 40},
	} {
		seen := botWaitSeen(t, c.score, c.lo, c.hi, 3000)
		for s := c.lo; s <= c.hi; s++ {
			if !seen[s] {
				t.Errorf("botWait(%d): %ds never drawn in 3000 (want every second of %d..%d)", c.score, s, c.lo, c.hi)
			}
		}
	}
}

// A bracket without a row takes the last row; a row with min == max always
// gives that wait.
func TestPlayRoomBotWaitFallback(t *testing.T) {
	playRoomScoreFixture(t)
	saved := slices.Clone(playRoomRules.botWait)
	t.Cleanup(func() { playRoomRules.botWait = saved })

	playRoomRules.botWait = [][3]uint32{{2, 16, 20}, {5, 31, 40}}
	botWaitSeen(t, 0, 31, 40, 500)    // bracket 1 has no row: the last one
	botWaitSeen(t, 1200, 16, 20, 500) // bracket 2 has its own

	playRoomRules.botWait = [][3]uint32{{1, 7, 7}}
	for i := 0; i < 100; i++ {
		if d := botWait(0); d != 7*time.Second {
			t.Fatalf("botWait(0) with [1,7,7] = %v, want 7s", d)
		}
	}
}
