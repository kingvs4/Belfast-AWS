package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

const (
	activityTypeNewServerTasks = 82
	taskTypeNewServerDaily     = 36
	TaskSubShipLevel           = 1017
	TaskSubTacticalTraining    = 71
	TaskSubTrainMeowfficer     = 170
	TaskSubHardChapter         = 185
	TaskSubDailyChallenge      = 186
	TaskSubGuildShopShip       = 151
)

var newServerTaskOwners map[uint32]bool

// newServerActivity follows the same commander-specific span and timer as
// ActivityProxy's newUserActivities. A newer event supersedes an older one.
func newServerActivity(commander db.Commander, now time.Time) (activityConfig, bool) {
	var selected activityConfig
	for _, config := range activitySnapshot().configs {
		if config.Type != activityTypeNewServerTasks {
			continue
		}
		open := config.Time.Open(now)
		if user := config.Time.NewUser; user != nil {
			start, end, ok := user.Span(time.Unix(commander.RegisteredAt, 0), config.Time.End)
			open = ok && !now.Before(config.Time.Start) && now.Before(config.Time.End) &&
				!now.Before(start) && now.Before(end)
		}
		if open && config.ID > selected.ID {
			selected = config
		}
	}
	return selected, selected.ID != 0
}

func newServerTaskIDs(config activityConfig) []uint32 {
	return config.tasks
}

func isNewServerTask(id uint32) bool {
	return activitySnapshot().newServerOwners[id]
}

func newServerTaskAllowed(ctx context.Context, queries *db.Queries, commander, task uint32, now time.Time) (bool, error) {
	if !isNewServerTask(task) {
		return true, nil
	}
	player, err := queries.GetCommander(ctx, commander)
	if err != nil {
		return false, err
	}
	config, open := newServerActivity(player, now)
	return open && slices.Contains(newServerTaskIDs(config), task), nil
}

func newServerCounter(config taskConfig, counters map[taskCounterKey]uint32) uint32 {
	if config.target.any {
		return counters[taskCounterKey{config.SubType, 0}]
	}
	var total uint32
	for key, value := range counters {
		if key.subType == config.SubType && key.target != 0 && config.target.matches(key.target) {
			total += value
		}
	}
	return total
}

func newServerStateProgress(ctx context.Context, queries *db.Queries, commander uint32, config taskConfig,
	counters map[taskCounterKey]uint32) (uint32, error) {
	progress := newServerCounter(config, counters)
	switch config.SubType {
	case TaskSubShipLevel:
		threshold := gamedata.IDs(config.TargetID2)
		if !config.target.any || len(threshold) != 1 {
			return 0, fmt.Errorf("unsupported new-server ship-level filter")
		}
		ships, err := queries.ListShipsByCommander(ctx, commander)
		if err != nil {
			return 0, err
		}
		progress = 0
		for _, ship := range ships {
			if ship.Level >= threshold[0] {
				progress++
			}
		}
	case TaskSubClearStage:
		chapters, err := queries.ListChapterProgress(ctx, commander)
		if err != nil {
			return 0, err
		}
		for _, chapter := range chapters {
			if config.target.matches(chapter.ChapterID) && chapter.Progress >= 100 {
				progress = max(progress, 1)
			}
		}
	}
	return min(progress, config.TargetNum), nil
}

// syncNewServerTasks runs inside its caller's transaction, before new events.
// Existing submitted tasks and milestones are never reset. Daily tasks renew
// once at server midnight after archiving claims. Counters have no historical
// timestamps: the first unknown older day takes a conservative baseline rather
// than guessing or granting rewards. Existing relay baselines are reused.
func syncNewServerTasks(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) (*protobuf.SC_20003, error) {
	commander, err := queries.GetCommander(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	activity, open := newServerActivity(commander, now)
	if !open {
		return nil, nil
	}
	counters, err := listTaskCounters(ctx, queries, commanderID)
	if err != nil {
		return nil, err
	}
	day := now.In(gamedata.Zone()).Format("2006-01-02")
	state, err := queries.GetNewServerDay(ctx, commanderID, activity.ID)
	unknown := errors.Is(err, sql.ErrNoRows)
	if err != nil && !unknown {
		return nil, err
	}
	if state.Day > day {
		return nil, fmt.Errorf("new-server clock moved backwards; refusing daily reset")
	}
	renew := !unknown && state.Day != day
	baseline := map[string]uint32{}
	if !unknown && !renew {
		if err := json.Unmarshal([]byte(state.Baseline), &baseline); err != nil || baseline == nil {
			return nil, fmt.Errorf("invalid new-server daily baseline")
		}
	} else {
		if !unknown || !sameServerDay(time.Unix(commander.RegisteredAt, 0), now) {
			for key, value := range counters {
				baseline[fmt.Sprintf("%d:%d", key.subType, key.target)] = value
			}
		}
		data, err := json.Marshal(baseline)
		if err != nil {
			return nil, err
		}
		if err := queries.SaveNewServerDay(ctx, commanderID, activity.ID, db.NewServerDay{Day: day, Baseline: string(data)}); err != nil {
			return nil, err
		}
	}
	dailyCounters := map[taskCounterKey]uint32{}
	for key, value := range counters {
		previous := baseline[fmt.Sprintf("%d:%d", key.subType, key.target)]
		dailyCounters[key] = value - min(value, previous)
	}
	changed := &protobuf.SC_20003{}
	for _, id := range newServerTaskIDs(activity) {
		config, ok := taskConfigs[id]
		if !ok || (config.Type != 26 && config.Type != taskTypeNewServerDaily) || config.AutoCommit != 0 {
			return nil, fmt.Errorf("unsupported new-server task %d", id)
		}
		task, err := queries.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: id})
		missing := errors.Is(err, sql.ErrNoRows)
		if err != nil && !missing {
			return nil, err
		}
		if err := queries.ArchiveNewServerClaim(ctx, task); err != nil {
			return nil, err
		}
		reset := renew && config.Type == taskTypeNewServerDaily && !missing
		if reset {
			if err := queries.RenewNewServerTask(ctx, commanderID, id, uint32(now.Unix())); err != nil {
				return nil, err
			}
			task.Progress, task.SubmitTime, task.AcceptTime = 0, 0, uint32(now.Unix())
		}
		if task.SubmitTime != 0 {
			continue
		}
		var progress uint32
		if config.Type == taskTypeNewServerDaily {
			progress = min(newServerCounter(config, dailyCounters), config.TargetNum)
		} else {
			progress, err = newServerStateProgress(ctx, queries, commanderID, config, counters)
			if err != nil {
				return nil, err
			}
		}
		progress = min(max(progress, task.Progress), config.TargetNum)
		if missing {
			if _, err := queries.CreateTask(ctx, db.CreateTaskParams{CommanderID: commanderID, TaskID: id, Progress: progress, AcceptTime: uint32(now.Unix())}); err != nil {
				return nil, err
			}
			task.AcceptTime = uint32(now.Unix())
		} else if progress != task.Progress {
			if err := queries.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: commanderID, TaskID: id, Progress: progress}); err != nil {
				return nil, err
			}
		} else if !reset {
			continue
		}
		changed.Info = append(changed.Info, &protobuf.TASK_ADD{Id: proto.Uint32(id), Progress: proto.Uint32(progress),
			AcceptTime: proto.Uint32(task.AcceptTime), SubmitTime: proto.Uint32(0)})
	}
	if len(changed.Info) == 0 {
		return nil, nil
	}
	return changed, nil
}

func (game *Game) syncNewServerTasks(ctx context.Context, commander uint32, now time.Time) (*protobuf.SC_20003, error) {
	var changed *protobuf.SC_20003
	err := game.DB.InTx(ctx, func(q *db.Queries) (err error) {
		changed, err = syncNewServerTasks(ctx, q, commander, now)
		return err
	})
	return changed, err
}
