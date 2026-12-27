package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
)

func TestCandidateStoppedActivities(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	ctx := context.Background()
	now := time.Date(2026, time.December, 26, 12, 0, 0, 0, gamedata.Zone())
	for _, act := range []uint32{51166, 51167, 51168} {
		if cfg, open := openActivity(act, now); !open || !cfg.Time.Always {
			t.Fatalf("vote activity %d is not always open", act)
		}
	}
	for _, act := range []uint32{51695, 51698} {
		cfg, open, err := g.commanderActivity(ctx, id, act, now)
		must(t, err)
		if cfg.ID != act || open || slices.ContainsFunc(openActivities(now), func(c activityConfig) bool { return c.ID == act }) {
			t.Fatalf("activity %d missing or open inside the former timer", act)
		}
	}
	page := activityConfigs[51695]
	if page.Type != activityTypeTaskList || len(taskListDays(page)) != 1 || len(taskListDays(page)[0]) != 14 {
		t.Fatal("51695 task list changed")
	}
	frame, set, ok := avatarFrameOf(activityConfigs[51698])
	if !ok || frame.PtID != 67021 || frame.Target != 2800 || frame.IconFrame != 345 || len(set.ship) == 0 {
		t.Fatalf("51698 frame %+v", frame)
	}
	// Even a completed ship task and sufficient PT must not bypass the stop.
	task := set.ship[0]
	if task.Action != 1 {
		t.Fatalf("expected an acquisition task, got %+v", task)
	}
	afGiveShip(t, g, id, task.Group*10+1)
	cr128Give(t, g, id, frame.PtID, frame.Target)
	frames, err := g.DB.ListAttireFrames(ctx, id)
	must(t, err)
	check := func() {
		t.Helper()
		list, err := g.activityList(ctx, player)
		must(t, err)
		for _, info := range list.GetActivityList() {
			if info.GetId() == 51695 || info.GetId() == 51698 {
				t.Fatalf("stopped activity %d in SC_11200", info.GetId())
			}
		}
		tasks, err := g.activityTasksList(ctx, g.DB.Queries, id, now)
		must(t, err)
		for _, info := range tasks.GetInfo() {
			if info.GetActId() == 51695 || info.GetActId() == 51698 {
				t.Fatalf("stopped activity %d in SC_20201", info.GetActId())
			}
		}
		ordinary, err := g.DB.ListTasks(ctx, id)
		must(t, err)
		for _, row := range ordinary {
			if row.TaskID >= 28001 && row.TaskID <= 28015 {
				t.Fatalf("51695 handed out task %d", row.TaskID)
			}
		}
		progress, err := g.DB.ListActivityTasks(ctx, id)
		must(t, err)
		for _, row := range progress {
			if row.ActID == 51695 || row.ActID == 51698 {
				t.Fatalf("unexpected activity progress %+v", row)
			}
		}
		stored, err := g.DB.ListActivities(ctx, id)
		must(t, err)
		for _, row := range stored {
			if row.ActivityID == 51695 || row.ActivityID == 51698 {
				t.Fatalf("stopped activity wrote state %+v", row)
			}
		}
		owned, err := g.DB.ListAttireFrames(ctx, id)
		must(t, err)
		if !slices.Equal(owned, frames) || walletPT(t, g, id, frame.PtID) != frame.Target {
			t.Fatal("closed frame paid PT or changed frame ownership")
		}
	}
	check()
	client := &connection.Client{CommanderID: id}
	must(t, g.handleActivityOperation(client, ops(51695, 1, 0, 0)))
	afSubmit(t, g, client, 51698, task.ID)
	must(t, g.handleActivityOperation(client, ops(51698, 1, 0, 0)))
	check()
}
