package game

import (
	"testing"
)

// A4 (夜班修复窗口 2026-12-06): a rerun package leaves out the activities the
// server can't run (rerunWithheld), so a player who picks it meets no half-built
// entrance.

func TestRerunPackage9WithholdsWhatTheServerCannotRun(t *testing.T) {
	fullManualFixture(t)
	stops := activitySnapshot().rerunActivityStops(9, 1)
	if len(stops) == 0 {
		t.Fatal("package 9 in period 1 has no activities")
	}
	for _, id := range []uint32{1000150} {
		if _, ok := stops[id]; ok {
			t.Fatalf("activity %d is given with package 9 although the server can't run it", id)
		}
	}
	// what is implemented (02-05), and the rest of the package, stays
	for _, id := range []uint32{1000141, 1000142, 1000143, 1000144, 1000145, 1000146, 1000147, 1000148, 1000149, 1000151, 1000152, 1000153, 1000154, 1000155, 1000156, 1000157, 1000158} {
		if _, ok := stops[id]; !ok {
			t.Fatalf("activity %d went missing from package 9", id)
		}
	}
}

func TestRerunWithholdOnlyTouchesTheListedActivities(t *testing.T) {
	fullManualFixture(t)
	for pack := uint32(1); pack <= 8; pack++ {
		config := activitySnapshot().rerunConfigs[pack]
		stops := activitySnapshot().rerunActivityStops(pack, 1)
		if len(stops) != len(config.ActID) {
			t.Fatalf("package %d: %d activities of %d given", pack, len(stops), len(config.ActID))
		}
	}
}
