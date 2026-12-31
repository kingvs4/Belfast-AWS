package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

const (
	blackSunActivity  = 51695
	blackSunStoryPage = 51696
	blackSunFirstTask = 28001
	blackSunLoginTask = 28002
	blackSunStoryTask = 28015
	blackSunStory     = 8237
)

func blackSunTask(id uint32) bool {
	return id >= blackSunFirstTask && id <= blackSunStoryTask
}

// All fourteen counters start together. The client uses unlock_task for
// claiming, and the single config_data group for CS_11202 and data3.
func blackSunSchedule(config activityConfig) [][]uint32 {
	var page struct {
		Pairs     [][]uint32 `json:"unlock_task"`
		StoryTask uint32     `json:"task_id"`
	}
	if config.Type != activityTypeTaskList || json.Unmarshal(config.ConfigClient, &page) != nil ||
		page.StoryTask != blackSunStoryTask || len(page.Pairs) != 7 {
		return nil
	}
	days := taskListDays(config)
	if len(days) != 1 || len(days[0]) != 14 {
		return nil
	}
	seen := make(map[uint32]bool, 14)
	for _, pair := range page.Pairs {
		if len(pair) != 2 {
			return nil
		}
		for _, id := range pair {
			if id < blackSunFirstTask || id >= blackSunStoryTask || seen[id] || !slices.Contains(days[0], id) {
				return nil
			}
			seen[id] = true
		}
	}
	return page.Pairs
}

// Both pages feed TaskProxy, keyed by task ID. Only the paired page may
// publish 28015 as an activity task, and only while its parent is running.
func blackSunStoryPaired(data activityData, now time.Time) bool {
	story := data.configs[blackSunStoryPage]
	parent := data.configs[blackSunActivity]
	return story.Type == activityTypeTasks && story.Time.Open(now) &&
		len(story.tasks) == 1 && story.tasks[0] == blackSunStoryTask &&
		parent.Time.Open(now) && len(blackSunSchedule(parent)) > 0
}

// A rerun of 51695 alone uses the ordinary task. An older 51696 finish
// still counts, even if there is no ordinary row to attach it to.
func ordinaryBlackSunStory(ctx context.Context, q *db.Queries, commanderID uint32, now time.Time) (visible, paidByActivity bool, err error) {
	data := activitySnapshot()
	if !data.configs[blackSunActivity].Time.Open(now) || data.configs[blackSunStoryPage].Time.Open(now) {
		return false, false, nil
	}
	rows, err := q.ListActivityTasks(ctx, commanderID)
	if err != nil {
		return false, false, err
	}
	for _, row := range rows {
		if row.ActID == blackSunStoryPage && row.TaskID == blackSunStoryTask {
			return true, row.Finished, nil
		}
	}
	return true, false, nil
}

func ordinaryBlackSunPending(ctx context.Context, q *db.Queries, commanderID uint32) (bool, error) {
	visible, paid, err := ordinaryBlackSunStory(ctx, q, commanderID, time.Now())
	return visible && !paid, err
}

// A pair opens on its server day once both rewards of every prior pair
// have been taken. The story reward follows the last pair.
func blackSunClaimAllowed(ctx context.Context, q *db.Queries, commanderID, id uint32, now time.Time) (bool, error) {
	if id == blackSunStoryTask {
		visible, paid, err := ordinaryBlackSunStory(ctx, q, commanderID, now)
		if err != nil || !visible || paid {
			return false, err
		}
	}
	return blackSunScheduleAllows(ctx, q, commanderID, id, now)
}

func blackSunScheduleAllows(ctx context.Context, q *db.Queries, commanderID, id uint32, now time.Time) (bool, error) {
	if !blackSunTask(id) {
		return true, nil
	}
	config, open := openActivity(blackSunActivity, now)
	if !open {
		return false, nil
	}
	pairs := blackSunSchedule(config)
	if len(pairs) == 0 {
		return false, nil
	}
	state, err := activityState(ctx, q, commanderID, config)
	if err != nil {
		return false, err
	}
	start := state.Data1
	if start == 0 && !config.Time.Start.IsZero() {
		start = uint32(config.Time.Start.Unix())
	}
	due := taskListOpenDays(len(pairs), start, now)
	for day, pair := range pairs {
		if day >= due {
			return false, nil
		}
		if slices.Contains(pair, id) {
			return true, nil
		}
		for _, prior := range pair {
			row, err := q.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: prior})
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			if err != nil || row.SubmitTime == 0 {
				return false, err
			}
		}
	}
	return blackSunStoryRead(ctx, q, commanderID)
}

// Older clients may already have recorded the story before accepting 28015.
// Only the explicit story ID in task_data_template is evidence of a read.
func blackSunStoryRead(ctx context.Context, q *db.Queries, commanderID uint32) (bool, error) {
	stories, err := q.ListStories(ctx, commanderID)
	return slices.Contains(stories, blackSunStory), err
}

// Earlier task lists can have all fourteen rows but no separate story task.
// Only resume a page the commander already opened. Login sends SC_20001
// after this transaction, so it needs no incremental progress push.
func resumeBlackSunTasks(ctx context.Context, q *db.Queries, commanderID uint32, now time.Time) error {
	config, open := openActivity(blackSunActivity, now)
	if !open || len(blackSunSchedule(config)) == 0 {
		return nil
	}
	_, err := q.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: blackSunLoginTask})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := acceptTasks(ctx, q, commanderID, []uint32{blackSunStoryTask}, uint32(now.Unix())); err != nil {
		return err
	}
	_, err = syncBlackSunProgress(ctx, q, commanderID)
	return err
}

// An existing row is skipped by CreateTask. Restore only the two facts
// available now: the commander logged in and, if recorded, read story 8237.
func syncBlackSunProgress(ctx context.Context, q *db.Queries, commanderID uint32) (*protobuf.SC_20002, error) {
	var changed *protobuf.SC_20002
	for _, id := range []uint32{blackSunLoginTask, blackSunStoryTask} {
		row, err := q.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: id})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if row.SubmitTime != 0 || row.Progress != 0 {
			continue
		}
		if id == blackSunStoryTask {
			pending, err := ordinaryBlackSunPending(ctx, q, commanderID)
			if err != nil {
				return nil, err
			}
			if !pending {
				continue
			}
			read, err := blackSunStoryRead(ctx, q, commanderID)
			if err != nil {
				return nil, err
			}
			if !read {
				continue
			}
		}
		if err := q.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: commanderID, TaskID: id, Progress: 1}); err != nil {
			return nil, err
		}
		if changed == nil {
			changed = &protobuf.SC_20002{}
		}
		changed.Info = append(changed.Info, &protobuf.TASK_PROGRESS{Id: proto.Uint32(id), Progress: proto.Uint32(1)})
	}
	return changed, nil
}
