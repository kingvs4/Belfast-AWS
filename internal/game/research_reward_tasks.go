package game

import (
	"context"
	"fmt"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

const (
	TaskSubResearchShipLevel = 1013
	TaskSubResearchShipOwned = 1014
	TaskSubResearchOath      = 1015
)

// Scope is the configured permanent research-reward task set, not every task
// sharing these subtypes. No tasks are inserted and no rewards are submitted.
func researchRewardStateTask(id uint32) bool {
	activity, ok := activitySnapshot().configs[632]
	if !ok || activity.Type != 71 {
		return false
	}
	found := false
	for _, task := range gamedata.IDs(activity.ConfigData) {
		if task == id {
			found = true
			break
		}
	}
	config := taskConfigs[id]
	return found && (config.SubType == TaskSubResearchShipLevel ||
		config.SubType == TaskSubResearchShipOwned || config.SubType == TaskSubResearchOath)
}

func researchRewardStateProgress(ctx context.Context, q *db.Queries, commander uint32, config taskConfig) (uint32, error) {
	ships, err := q.ListShipsByCommander(ctx, commander)
	if err != nil {
		return 0, err
	}
	var progress uint32
	switch config.SubType {
	case TaskSubResearchShipLevel:
		if !config.target.any || config.TargetNum == 0 {
			return 0, fmt.Errorf("unsupported research ship level filter")
		}
		for _, ship := range ships {
			progress = max(progress, ship.Level)
		}
	case TaskSubResearchOath, TaskSubResearchShipOwned:
		groups, err := q.ListShipGroups(ctx, commander)
		if err != nil {
			return 0, err
		}
		for _, ship := range ships {
			if (config.SubType == TaskSubResearchOath && ship.Propose > 0) ||
				(config.SubType == TaskSubResearchShipOwned && config.target.matches(shipGroup(ship.TemplateID))) {
				progress = 1
			}
		}
		for _, group := range groups {
			if (config.SubType == TaskSubResearchOath && group.MarryFlag > 0) ||
				(config.SubType == TaskSubResearchShipOwned && config.target.matches(group.GroupID)) {
				progress = 1
			}
		}
		if config.SubType == TaskSubResearchShipOwned {
			blueprints, err := q.ListBlueprints(ctx, commander)
			if err != nil {
				return 0, err
			}
			for _, blueprint := range blueprints {
				if blueprint.ShipID > 0 && config.target.matches(blueprint.BlueprintID) {
					progress = 1
				}
			}
		}
	default:
		return 0, fmt.Errorf("unsupported research state subtype")
	}
	return min(progress, config.TargetNum), nil
}

func syncResearchRewardStateTasks(ctx context.Context, q *db.Queries, commander uint32) (*protobuf.SC_20002, error) {
	tasks, err := q.ListTasks(ctx, commander)
	if err != nil {
		return nil, err
	}
	changed := &protobuf.SC_20002{}
	for _, task := range tasks {
		if !researchRewardStateTask(task.TaskID) {
			continue
		}
		progress, err := researchRewardStateProgress(ctx, q, commander, taskConfigs[task.TaskID])
		if err != nil {
			return nil, err
		}
		progress = max(task.Progress, progress)
		if progress == task.Progress {
			continue
		}
		if err := q.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: commander, TaskID: task.TaskID, Progress: progress}); err != nil {
			return nil, err
		}
		changed.Info = append(changed.Info, &protobuf.TASK_PROGRESS{Id: proto.Uint32(task.TaskID), Progress: proto.Uint32(progress)})
	}
	if len(changed.Info) == 0 {
		return nil, nil
	}
	return changed, nil
}
