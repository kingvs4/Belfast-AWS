package game

import (
	"slices"
	"testing"
)

// 补丁 77 (2026-12-11): the world boss / beacon tests read the real clock
// (serverNow) and need a current season. The table's last timed season (24)
// ends 2026-12-10 23:59:59, so from 12-11 on there is none and those tests
// failed with "no active season in fixture data". The game code is right; the
// tests depended on the date.
//
// openWorldBossSeasonForTest keeps the current season when there is one;
// otherwise it opens the highest timed season (not always, not stop, not
// newuser) from a day ago to three days ahead, for this test only, and puts
// it back afterwards. Game tests do not run in parallel (no t.Parallel), as
// llOpen also relies on.
func openWorldBossSeasonForTest(t *testing.T) uint32 {
	t.Helper()
	now := serverNow()
	if id := currentWorldBoss(now); id != 0 {
		return id
	}
	ids := make([]uint32, 0, len(worldBossTemplates))
	for id, config := range worldBossTemplates {
		if !config.State.Always && config.State.NewUser == nil && !config.State.Start.IsZero() {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		t.Fatal("no timed world boss season in the table to open")
	}
	id := slices.Max(ids)
	original := worldBossTemplates[id]
	opened := original
	opened.State.Start, opened.State.End = now.AddDate(0, 0, -1), now.AddDate(0, 0, 3)
	worldBossTemplates[id] = opened
	t.Cleanup(func() { worldBossTemplates[id] = original })
	if got := currentWorldBoss(now); got != id {
		t.Fatalf("opened season %d, but the current one is %d", id, got)
	}
	return id
}
