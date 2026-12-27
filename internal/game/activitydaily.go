package game

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 30 (接手窗 2026-12-07): the daily tasks of a task activity start over at
// every server midnight. Activity 51405 (BossRush Veritas Academy's task
// page, activity type 13) lists three of them (29208 build ships, 29209 win
// battles, 29210 clear a hard main stage; task type 36), but its rows in
// commander_activity_tasks hold only progress and finished, so they never
// started over.
//
// Only the activities listed here are rolled: other task activities carry
// type 36 tasks too (1111-1113 and 970001 run by timer, the stop ones of
// the other rerun packs), and rolling them would change what the baseline
// does. Add an id to the set to roll another one. 1000145 (Capsule Rerun 9,
// always) is in it since 31: the user says its daily tasks refresh daily.
var dailyTaskActivities = map[uint32]bool{51405: true, 1000145: true}

// dailyActivityTaskIDs are the type 36 tasks of a rolled activity, none for
// any other activity.
func dailyActivityTaskIDs(activityID uint32) []uint32 {
	if !dailyTaskActivities[activityID] {
		return nil
	}
	config, ok := activitySnapshot().configs[activityID]
	if !ok {
		return nil
	}
	var ids []uint32
	for _, id := range config.tasks {
		if task, ok := taskConfigs[id]; ok && task.Type == taskTypeNewServerDaily {
			ids = append(ids, id)
		}
	}
	return ids
}

// rollActivityDay starts the commander's daily tasks of the activity over
// when a server day began since it last looked: their rows are removed (no
// progress, not claimed, the game counts them from none). The day is kept in
// the same table the new-server tasks keep theirs in (cline_newserver_days,
// keyed by this activity's id, so no migration), as a "2006-01-02" server
// day.
//
// The first time it looks it only notes the day and keeps the rows: they may
// be today's or an older day's, and nothing says which. A clock that moved
// backwards starts nothing over. It tells whether tasks were started over,
// and which.
func rollActivityDay(ctx context.Context, queries *db.Queries, commanderID, activityID uint32, now time.Time) (bool, []uint32, error) {
	ids := dailyActivityTaskIDs(activityID)
	if len(ids) == 0 {
		return false, nil, nil
	}
	day := now.In(gamedata.Zone()).Format("2006-01-02")
	state, err := queries.GetNewServerDay(ctx, commanderID, activityID)
	unknown := errors.Is(err, sql.ErrNoRows)
	if err != nil && !unknown {
		return false, nil, err
	}
	if !unknown && state.Day >= day {
		return false, nil, nil
	}
	if err := queries.SaveNewServerDay(ctx, commanderID, activityID, db.NewServerDay{Day: day, Baseline: "{}"}); err != nil {
		return false, nil, err
	}
	if unknown {
		return false, nil, nil
	}
	for _, id := range ids {
		if err := queries.AdminActivityDeleteTask(ctx, db.AdminActivityDeleteTaskParams{CommanderID: commanderID, ActID: activityID, TaskID: id}); err != nil {
			return false, nil, err
		}
	}
	return true, ids, nil
}

// rollDailyActivityTasks is what the server pushes at midnight to a client
// playing, for the rolled activities that are running: SC_20204 drops their
// daily tasks (TaskProxy:deleteTaskById forgets the claimed ones too) and
// SC_20203 gives them back with no progress (TaskProxy:addTask ignores a
// task it still has, which is why they are dropped first). Nothing when no
// activity started over. Never captured: built from the Lua alone.
func (game *Game) rollDailyActivityTasks(ctx context.Context, commanderID uint32, day time.Time) ([]proto.Message, error) {
	var removed *protobuf.SC_20204
	var added *protobuf.SC_20203
	err := game.DB.InTx(ctx, func(queries *db.Queries) error {
		removed, added = &protobuf.SC_20204{}, &protobuf.SC_20203{}
		for _, activity := range openTaskActivities(day) {
			rolled, ids, err := rollActivityDay(ctx, queries, commanderID, activity.id, day)
			if err != nil {
				return err
			}
			if !rolled {
				continue
			}
			gone := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(activity.id)}
			again := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(activity.id)}
			for _, id := range ids {
				gone.Tasks = append(gone.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(id), Progress: proto.Uint32(0)})
				again.Tasks = append(again.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(id), Progress: proto.Uint32(0)})
			}
			removed.Info = append(removed.Info, gone)
			added.Info = append(added.Info, again)
		}
		return nil
	})
	if err != nil || len(removed.Info) == 0 {
		return nil, err
	}
	return []proto.Message{removed, added}, nil
}
