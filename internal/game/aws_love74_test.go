package game

import (
	"slices"
	"testing"
)

// 补丁 74 (2026-12-10): the 50401 sign-in days pay the wiki's 500/800/1500
// sweet memories, not award_display's 100; other tasks keep their awards.
func TestValentineSignInPaysTheWikiAmounts(t *testing.T) {
	fullManualFixture(t)
	for id, want := range map[uint32]uint32{90309: 500, 90310: 800, 90311: 1500} {
		got := taskConfigs[id].awards
		if !slices.EqualFunc(got, [][]uint32{{dropTypeVItem, 120002, want}}, slices.Equal) {
			t.Fatalf("task %d awards %v, want [[8 120002 %d]]", id, got, want)
		}
	}
	// a neighbour task of the same table keeps its award_display
	if got := taskConfigs[90305].awards; !slices.EqualFunc(got, [][]uint32{{dropTypeVItem, 65757, 20}}, slices.Equal) {
		t.Fatalf("task 90305 awards changed: %v", got)
	}
}
