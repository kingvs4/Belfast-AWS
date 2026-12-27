package game

import "testing"

// 补丁 61: the crumb drop of 5691; 补丁 72: the wiki's 40-100 on the event's
// stages, none on its TTL / EX ones and other events', 20 (self-made) on the
// main line from the third chapter.

func TestPuzzleConnectCrumbChapters(t *testing.T) {
	for chapter, want := range map[uint32]uint32{
		0: 0, 101: 0, 204: 0, 301: 20, 804: 20, 1604: 20, 10101: 0, 10301: 20, 20001: 0,
		1870001: 40, 1870002: 50, 1870003: 60, 1870004: 70, 1870005: 80, 1870041: 100,
		1870021: 0, 1870025: 0, 1870051: 0, 1870052: 0, 2100341: 0, 1520001: 0,
	} {
		if got := puzzleConnectChapterCrumbs(chapter); got != want {
			t.Errorf("chapter %d: %d crumbs, want %d", chapter, got, want)
		}
	}
}

func TestPuzzleConnectCrumbsFromABossWin(t *testing.T) {
	g, p, surface, boss, fleet := shipBossFixture(t, 805031)
	if resourceAmount(t, g, p.ID, pcCrumb) != 0 {
		t.Fatal("crumbs to start with")
	}
	// the activity is closed: nothing
	finishBossBattle(t, g, p, surface, boss, fleet, 100)
	if got := resourceAmount(t, g, p.ID, pcCrumb); got != 0 {
		t.Fatalf("crumbs with the activity closed: %d", got)
	}
	// open: the next boss win (chapter 804, a main line chapter from the third) gives 20
	openForTest(t, pcActivity)
	finishBossBattle(t, g, p, surface, boss, fleet, 100)
	if got := resourceAmount(t, g, p.ID, pcCrumb); got != puzzleConnectCrumbs {
		t.Fatalf("crumbs after a boss win: %d, want %d", got, puzzleConnectCrumbs)
	}
}
