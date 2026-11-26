package game

import (
	"context"
	"fmt"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

const taskTypeCommanderManual = 17

func manualShipLevelTask(config taskConfig) bool {
	return config.Type == taskTypeCommanderManual && config.SubType == TaskSubShipLevel
}

// These tasks count ships currently owned, not commander level or past events.
// The reviewed manual configs all accept any ship with one level threshold.
func manualShipLevelProgress(ctx context.Context, q *db.Queries, commanderID uint32, config taskConfig) (uint32, error) {
	threshold := gamedata.IDs(config.TargetID2)
	if !config.target.any || config.target.min != nil || len(threshold) != 1 || threshold[0] == 0 || config.TargetNum == 0 {
		return 0, fmt.Errorf("unsupported manual ship-level filter")
	}
	ships, err := q.ListShipsByCommander(ctx, commanderID)
	if err != nil {
		return 0, err
	}
	var count uint32
	for _, ship := range ships {
		if ship.Level >= threshold[0] {
			count++
		}
	}
	return min(count, config.TargetNum), nil
}

// Only refresh tasks already accepted and still unclaimed. Do not seed later
// phases, submit manual tasks, change timestamps, or grant any reward.
func syncManualShipLevelTasks(ctx context.Context, q *db.Queries, commanderID uint32) (*protobuf.SC_20002, error) {
	tasks, err := q.ListTasks(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	changed := &protobuf.SC_20002{}
	for _, task := range tasks {
		config, ok := taskConfigs[task.TaskID]
		if !ok || !manualShipLevelTask(config) {
			continue
		}
		progress, err := manualShipLevelProgress(ctx, q, commanderID, config)
		if err != nil {
			return nil, err
		}
		if progress == task.Progress {
			continue
		}
		if err := q.SetTaskProgress(ctx, db.SetTaskProgressParams{
			CommanderID: commanderID, TaskID: task.TaskID, Progress: progress,
		}); err != nil {
			return nil, err
		}
		changed.Info = append(changed.Info, &protobuf.TASK_PROGRESS{Id: proto.Uint32(task.TaskID), Progress: proto.Uint32(progress)})
	}
	if len(changed.Info) == 0 {
		return nil, nil
	}
	return changed, nil
}
