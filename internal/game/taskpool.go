package game

import (
	"cmp"
	"context"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 社区修复补丁 19 (2026-12-07): ACTIVITY_TYPE_TASK_POOL (86), the skin story
// pages ("SkinMagazinePage*", "SkinGuide*Page", the voting reward pages):
// config_data lists the activity's tasks, config_id how many unlock each day.
//
// Client, static (SkinMagazinePage1, Activity.lua, TaskProxy):
//   - the page reads every task of config_data through TaskProxy:getTaskVO: the
//     unclaimed ones must be in SC_20001 (accepted), the claimed ones in it
//     with their submit_time (TaskProxy keeps them as finished);
//   - usedCnt = how many are claimed, unlockCnt = min(days since the
//     activity's start (Activity:getDayIndex) * config_id, number of tasks),
//     remainCnt = unlockCnt - usedCnt: the "get" button is shown while it
//     is > 0 and then sends the ordinary CS_20005 for the task shown;
//   - the 104 tasks of the 27 activities are all type 14, sub_type 1011 (the
//     commander level, target 1: done when accepted).
// So the server accepts the tasks while the activity runs (login, rerun
// pick), keeps the claimed ones in SC_20001, and lets a claim through only
// while claimed < unlocked. A task of an activity that isn't running is
// neither listed nor claimable.

const activityTypeTaskPool = 86

func taskPoolTasks(config activityConfig) []uint32 { return gamedata.IDs(config.ConfigData) }

// taskPoolOwners are the task pool activities by the tasks they list.
func taskPoolOwners() map[uint32][]activityConfig {
	owners := map[uint32][]activityConfig{}
	for _, config := range activitySnapshot().configs {
		if config.Type != activityTypeTaskPool {
			continue
		}
		for _, id := range taskPoolTasks(config) {
			owners[id] = append(owners[id], config)
		}
	}
	return owners
}

// runningTaskPools are the task pool activities the commander runs at now.
func runningTaskPools(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) ([]activityConfig, error) {
	own, err := commanderActivities(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	var running []activityConfig
	for id, config := range activitySnapshot().configs {
		if config.Type != activityTypeTaskPool {
			continue
		}
		if _, open := openActivity(id, now); open {
			running = append(running, config)
		} else if _, ok := own[id]; ok {
			running = append(running, config)
		}
	}
	slices.SortFunc(running, func(a, b activityConfig) int { return cmp.Compare(a.ID, b.ID) })
	return running, nil
}

// syncTaskPoolTasks gives the commander the tasks of the pools they run.
func syncTaskPoolTasks(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) (*protobuf.SC_20003, error) {
	running, err := runningTaskPools(ctx, queries, commanderID, now)
	if err != nil || len(running) == 0 {
		return nil, err
	}
	var ids []uint32
	for _, config := range running {
		ids = append(ids, taskPoolTasks(config)...)
	}
	return acceptTaskPool(ctx, queries, commanderID, ids, uint32(now.Unix()))
}

// acceptTaskPool is acceptTasks for the tasks of a pool, which are all "commander
// level" tasks (sub_type 1011): they start from the commander's level, which is
// not always counted (the counter only moves when the level does).
func acceptTaskPool(ctx context.Context, queries *db.Queries, commanderID uint32, ids []uint32, now uint32) (*protobuf.SC_20003, error) {
	added, err := acceptTasks(ctx, queries, commanderID, ids, now)
	if err != nil || added == nil {
		return added, err
	}
	commander, err := queries.GetCommander(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	for _, info := range added.Info {
		config := taskConfigs[info.GetId()]
		progress := min(commander.Level, config.TargetNum)
		if config.SubType != TaskSubLevel || progress <= info.GetProgress() {
			continue
		}
		if err := queries.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: commanderID, TaskID: info.GetId(), Progress: progress}); err != nil {
			return nil, err
		}
		info.Progress = proto.Uint32(progress)
	}
	return added, nil
}

// taskPoolKept are the tasks of the running pools: their claimed ones go in
// SC_20001 with their submit_time.
func taskPoolKept(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) (map[uint32]bool, error) {
	running, err := runningTaskPools(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	kept := map[uint32]bool{}
	for _, config := range running {
		for _, id := range taskPoolTasks(config) {
			kept[id] = true
		}
	}
	return kept, nil
}

// staleTaskPoolTasks are the listed tasks that only belong to pools that
// aren't running.
func staleTaskPoolTasks(ctx context.Context, queries *db.Queries, commanderID uint32, listed []uint32, now time.Time) (map[uint32]bool, error) {
	owners := taskPoolOwners()
	if len(owners) == 0 {
		return nil, nil
	}
	kept, err := taskPoolKept(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	stale := map[uint32]bool{}
	for _, id := range listed {
		if _, pooled := owners[id]; pooled && !kept[id] {
			stale[id] = true
		}
	}
	return stale, nil
}

// taskPoolTaskAllowed tells whether a claim of task id may go through: a task
// no pool lists isn't this feature's business (true); otherwise one of the
// pools that list it runs and has a day's task left to claim.
func taskPoolTaskAllowed(ctx context.Context, queries *db.Queries, commanderID, id uint32, now time.Time) (bool, error) {
	owners, pooled := taskPoolOwners()[id]
	if !pooled {
		return true, nil
	}
	running, err := runningTaskPools(ctx, queries, commanderID, now)
	if err != nil {
		return false, err
	}
	submitted, err := queries.ListSubmittedTasks(ctx, commanderID)
	if err != nil {
		return false, err
	}
	claimed := map[uint32]bool{}
	for _, task := range submitted {
		claimed[task.TaskID] = true
	}
	for _, owner := range owners {
		if !slices.ContainsFunc(running, func(config activityConfig) bool { return config.ID == owner.ID }) {
			continue
		}
		start, err := manualSignStart(ctx, queries, commanderID, owner, now)
		if err != nil {
			return false, err
		}
		tasks := taskPoolTasks(owner)
		unlocked := min(int(activityDayIndex(start, now))*int(owner.ConfigID), len(tasks))
		used := 0
		for _, task := range tasks {
			if claimed[task] {
				used++
			}
		}
		if used < unlocked {
			return true, nil
		}
	}
	return false, nil
}

