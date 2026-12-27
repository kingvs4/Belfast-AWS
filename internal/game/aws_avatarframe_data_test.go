package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// A1 (夜班修复窗口 2026-12-06): activity_event_avatarframe now carries config_id
// 10-37 and 39-41 (client sharecfg values), so every type 87 activity in
// activity_template has a frame row. Data-only change; these tests pin it.

func TestAvatarFrameRowsCoverEveryType87Activity(t *testing.T) {
	fullManualFixture(t)
	count := 0
	for id, config := range activityConfigs {
		if config.Type != activityTypePTOther {
			continue
		}
		count++
		frame, ok := avatarFrameEvents[config.ConfigID]
		if !ok {
			t.Errorf("type 87 activity %d: no activity_event_avatarframe row for config_id %d", id, config.ConfigID)
			continue
		}
		if frame.Target == 0 || frame.IconFrame == 0 || frame.PtID == 0 || frame.LinkEvent == 0 {
			t.Errorf("type 87 activity %d (config %d): incomplete frame row %+v", id, config.ConfigID, frame)
		}
	}
	if count < 38 {
		t.Fatalf("only %d type 87 activities loaded, expected at least 38", count)
	}
}

// A new row behaves like the D-P2 row: refused below target, granted once at it.
func TestAvatarFrameNewRowIsClaimedOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, 4903) // config_id 10, link_event 4898
	frame, ok := avatarFrameEvents[config.ConfigID]
	if !ok || config.ConfigID != 10 || frame.Target != 3400 || frame.PtID != 59462 || frame.LinkEvent != 4898 || frame.IconFrame != 315 {
		t.Fatalf("frame row for activity 4903: %+v ok=%v config_id=%d", frame, ok, config.ConfigID)
	}
	grant := func(amount uint32) {
		t.Helper()
		if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: frame.PtID, Amount: amount}); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(4903, 1, 0, 0)); err != nil {
			t.Fatal(err)
		}
	}
	grant(frame.Target - 1)
	claim()
	if got := state(t, game, player.ID, 4903).Data2; got != 0 {
		t.Fatalf("claimed at %d of %d", frame.Target-1, frame.Target)
	}
	grant(1)
	claim()
	if got := state(t, game, player.ID, 4903).Data2; got != 1 {
		t.Fatal("the claim at the target was refused")
	}
	after := walletPT(t, game, player.ID, frame.PtID)
	claim()
	if got := walletPT(t, game, player.ID, frame.PtID); got != after {
		t.Fatalf("claimed twice: %d points, was %d", got, after)
	}
}
