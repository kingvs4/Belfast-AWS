package game

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 社区修复补丁 13 (2026-12-07): the avatar frame task chain.
//
// A type 87 activity (PT_OTHER) of activity_event_avatarframe has its own tasks
// in the row: task_level (defeat a stage's boss N times with a ship of a group
// that is alive and has broken through enough) and task_ship (get a ship, or
// break it fully). Their ids are local to the activity (1, 2, ...), which is
// how the client builds them (model/vo/task/avatarframetask.lua) and why they
// can't be task_data_template rows. TotalTaskProxy routes type 87 to
// AvatarFrameProxy, fed by SC_20201 / SC_20203 / SC_20202 / SC_20204 with the
// activity's real id. Progress and claims live in commander_activity_tasks
// (commander, act_id, local id); claiming CS_20205 gives [8, pt_id, n] to the
// wallet, which is the progress the frame page and ptOtherClaim read
// (avatarFrameProgress takes what is held).
//
// The task rules are based on the client configuration and scripts.

// avatarLevelTask is a task_level entry [id, group, breakthrough, [stages], times, pt].
type avatarLevelTask struct {
	ID, Group, Break uint32
	Stages           []uint32
	Times, PT        uint32
}

// avatarShipTask is a task_ship entry [id, group, action, pt]: action 1 gets the
// ship, 2 breaks it through fully.
type avatarShipTask struct {
	ID, Group, Action, PT uint32
}

type avatarFrameTaskSet struct {
	level []avatarLevelTask
	ship  []avatarShipTask
}

func number(v any) (uint32, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f != float64(uint32(f)) {
		return 0, false
	}
	return uint32(f), true
}

// avatarFrameTaskDefs reads a frame's tasks, false when the row has none or an
// entry is malformed (zero or repeated ids, a zero group, times or pt, no stage):
// such an activity gets no tasks rather than half of them.
func avatarFrameTaskDefs(frame avatarFrameEvent) (avatarFrameTaskSet, bool) {
	var set avatarFrameTaskSet
	var level [][]any
	var ship [][]any
	if json.Unmarshal(frame.TaskLevel, &level) != nil || json.Unmarshal(frame.TaskShip, &ship) != nil || len(level)+len(ship) == 0 {
		return set, false
	}
	seen := map[uint32]bool{}
	for _, row := range level {
		if len(row) != 6 {
			return avatarFrameTaskSet{}, false
		}
		var task avatarLevelTask
		var ok [5]bool
		task.ID, ok[0] = number(row[0])
		task.Group, ok[1] = number(row[1])
		task.Break, ok[2] = number(row[2])
		task.Times, ok[3] = number(row[4])
		task.PT, ok[4] = number(row[5])
		stages, isList := row[3].([]any)
		if !isList || slices.Contains(ok[:], false) || task.ID == 0 || task.Group == 0 || task.Break > 3 || task.Times == 0 || task.PT == 0 || len(stages) == 0 || seen[task.ID] {
			return avatarFrameTaskSet{}, false
		}
		for _, s := range stages {
			stage, good := number(s)
			if !good || stage == 0 {
				return avatarFrameTaskSet{}, false
			}
			task.Stages = append(task.Stages, stage)
		}
		seen[task.ID] = true
		set.level = append(set.level, task)
	}
	for _, row := range ship {
		if len(row) != 4 {
			return avatarFrameTaskSet{}, false
		}
		var task avatarShipTask
		var ok [4]bool
		task.ID, ok[0] = number(row[0])
		task.Group, ok[1] = number(row[1])
		task.Action, ok[2] = number(row[2])
		task.PT, ok[3] = number(row[3])
		if slices.Contains(ok[:], false) || task.ID == 0 || task.Group == 0 || (task.Action != 1 && task.Action != 2) || task.PT == 0 || seen[task.ID] {
			return avatarFrameTaskSet{}, false
		}
		seen[task.ID] = true
		set.ship = append(set.ship, task)
	}
	return set, true
}

// avatarFrameOf is the frame row and tasks of a type 87 activity.
func avatarFrameOf(config activityConfig) (avatarFrameEvent, avatarFrameTaskSet, bool) {
	if config.Type != activityTypePTOther {
		return avatarFrameEvent{}, avatarFrameTaskSet{}, false
	}
	frame, ok := avatarFrameEvents[config.ConfigID]
	if !ok || frame.PtID == 0 {
		return avatarFrameEvent{}, avatarFrameTaskSet{}, false
	}
	set, ok := avatarFrameTaskDefs(frame)
	return frame, set, ok
}

// shipBreakStage is how far a ship template is limit broken, 0 to 3: base
// templates end in 1, each break is the next one (dockyard.go limitBreak).
func shipBreakStage(template uint32) uint32 {
	return min(max(template%10, 1)-1, 3)
}

// runningAvatarFrames are the type 87 activities with tasks the commander runs
// at now: at their activity_template time or at their own (a rerun package).
func runningAvatarFrames(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) ([]activityConfig, error) {
	own, err := commanderActivities(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	var running []activityConfig
	for _, id := range slices.Sorted(mapsKeysConfigs()) {
		config := activitySnapshot().configs[id]
		if _, _, ok := avatarFrameOf(config); !ok {
			continue
		}
		if _, open := openActivity(id, now); open {
			running = append(running, config)
		} else if _, mine := own[id]; mine {
			running = append(running, config)
		}
	}
	return running, nil
}

func mapsKeysConfigs() func(yield func(uint32) bool) {
	return func(yield func(uint32) bool) {
		for id, config := range activitySnapshot().configs {
			if config.Type == activityTypePTOther && !yield(id) {
				return
			}
		}
	}
}

type avatarTaskState struct {
	id       uint32
	progress uint32
	target   uint32
	pt       uint32
	finished bool
}

// avatarFrameTaskStates are the frame's tasks with the commander's progress: a
// ship task is what the commander owns (a ship of the group; one of its fully
// broken template), a level task the count stored by recordAvatarFrameBoss.
func avatarFrameTaskStates(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) ([]avatarTaskState, error) {
	_, set, ok := avatarFrameOf(config)
	if !ok {
		return nil, nil
	}
	rows, err := queries.ListActivityTasks(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	stored := map[uint32]db.ListActivityTasksRow{}
	for _, row := range rows {
		if row.ActID == config.ID {
			stored[row.TaskID] = row
		}
	}
	var ships []db.Ship
	if len(set.ship) > 0 {
		if ships, err = queries.ListShipsByCommander(ctx, commanderID); err != nil {
			return nil, err
		}
	}
	var states []avatarTaskState
	for _, task := range set.level {
		row := stored[task.ID]
		states = append(states, avatarTaskState{id: task.ID, progress: min(row.Progress, task.Times), target: task.Times, pt: task.PT, finished: row.Finished})
	}
	for _, task := range set.ship {
		row := stored[task.ID]
		progress := uint32(0)
		for _, ship := range ships {
			if shipGroup(ship.TemplateID) != task.Group {
				continue
			}
			if task.Action == 1 || shipBreakStage(ship.TemplateID) >= 3 {
				progress = 1
				break
			}
		}
		if row.Finished {
			progress = 1
		}
		states = append(states, avatarTaskState{id: task.ID, progress: progress, target: 1, pt: task.PT, finished: row.Finished})
	}
	return states, nil
}

// avatarFrameTaskInit are the type 87 activities' entries of SC_20201.
func avatarFrameTaskInit(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) ([]*protobuf.ACT_TASK_INIT_LIST, error) {
	running, err := runningAvatarFrames(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	var lists []*protobuf.ACT_TASK_INIT_LIST
	for _, config := range running {
		states, err := avatarFrameTaskStates(ctx, queries, commanderID, config)
		if err != nil {
			return nil, err
		}
		info := &protobuf.ACT_TASK_INIT_LIST{ActId: proto.Uint32(config.ID)}
		for _, task := range states {
			if task.finished {
				info.FinishIds = append(info.FinishIds, task.id)
				continue
			}
			info.Tasks = append(info.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.id), Progress: proto.Uint32(task.progress)})
		}
		lists = append(lists, info)
	}
	return lists, nil
}

// avatarFrameNewTasks are an activity's unfinished tasks as SC_20203 gives
// them (a rerun package just picked).
func avatarFrameNewTasks(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (*protobuf.ACT_TASK_LIST, error) {
	states, err := avatarFrameTaskStates(ctx, queries, commanderID, config)
	if err != nil || len(states) == 0 {
		return nil, err
	}
	list := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(config.ID)}
	for _, task := range states {
		if !task.finished {
			list.Tasks = append(list.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.id), Progress: proto.Uint32(task.progress)})
		}
	}
	return list, nil
}

// recordAvatarFrameBoss counts a won boss battle of chapter for the level tasks:
// each task of a running frame that lists the chapter and whose group has a ship
// in the fleet, alive and broken through enough, gets +1 up to its times. ships
// are shipBossEvents' events (one per ship template of the fleet). Progress is
// pushed (SC_20202). Called inside the battle's transaction.
func (tx *Tx) recordAvatarFrameBoss(chapter uint32, ships []TaskEvent) error {
	if len(ships) == 0 {
		return nil
	}
	now := time.Now()
	running, err := runningAvatarFrames(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil || len(running) == 0 {
		return err
	}
	rows, err := tx.ListActivityTasks(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	stored := map[[2]uint32]db.ListActivityTasksRow{}
	for _, row := range rows {
		stored[[2]uint32{row.ActID, row.TaskID}] = row
	}
	var changed []*protobuf.ACT_TASK_LIST
	for _, config := range running {
		_, set, _ := avatarFrameOf(config)
		list := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(config.ID)}
		for _, task := range set.level {
			row := stored[[2]uint32{config.ID, task.ID}]
			if row.Finished || row.Progress >= task.Times || !slices.Contains(task.Stages, chapter) {
				continue
			}
			qualifies := slices.ContainsFunc(ships, func(event TaskEvent) bool {
				return event.Survived && shipGroup(event.TargetType) == task.Group && shipBreakStage(event.TargetType) >= task.Break
			})
			if !qualifies {
				continue
			}
			progress := row.Progress + 1
			if err := tx.SetActivityTaskProgress(tx.ctx, db.SetActivityTaskProgressParams{CommanderID: tx.commanderID, ActID: config.ID, TaskID: task.ID, Progress: progress}); err != nil {
				return err
			}
			list.Tasks = append(list.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.ID), Progress: proto.Uint32(progress)})
		}
		if len(list.Tasks) > 0 {
			changed = append(changed, list)
		}
	}
	if len(changed) > 0 {
		tx.push(&protobuf.SC_20202{Info: changed})
	}
	return nil
}

// submitAvatarFrameTasks answers CS_20205 for a type 87 activity (SubmitActiveTaskCommand
// adds the claimed tasks' pt to data1 itself): each claimed task's [8, pt_id, n]
// into the wallet, the task finished, all or nothing. handled is false when
// the activity isn't an avatar frame with tasks (the generic path answers).
func (game *Game) submitAvatarFrameTasks(client *connection.Client, req *protobuf.CS_20205) (handled bool, err error) {
	config, ok := activitySnapshot().configs[req.GetActId()]
	if !ok {
		return false, nil
	}
	frame, _, ok := avatarFrameOf(config)
	if !ok {
		return false, nil
	}
	ids := req.GetTaskIds()
	reply := &protobuf.SC_20206{Result: result(nil)}
	var removed *protobuf.ACT_TASK_LIST
	err = errRefused
	if len(ids) > 0 {
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			now := time.Now()
			running, err := runningAvatarFrames(tx.ctx, tx.Queries, client.CommanderID, now)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(running, func(c activityConfig) bool { return c.ID == config.ID }) {
				return errRefused
			}
			states, err := avatarFrameTaskStates(tx.ctx, tx.Queries, client.CommanderID, config)
			if err != nil {
				return err
			}
			removed = &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(config.ID)}
			var points uint32
			for i, id := range ids {
				idx := slices.IndexFunc(states, func(s avatarTaskState) bool { return s.id == id })
				if idx < 0 || slices.Contains(ids[:i], id) || states[idx].finished || states[idx].progress < states[idx].target {
					return errRefused
				}
				task := states[idx]
				if err := tx.FinishActivityTask(tx.ctx, db.FinishActivityTaskParams{CommanderID: client.CommanderID, ActID: config.ID, TaskID: id, Progress: task.target}); err != nil {
					return err
				}
				if points > ^uint32(0)-task.pt {
					return errRefused
				}
				points += task.pt
				removed.Tasks = append(removed.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(id), Progress: proto.Uint32(task.target)})
			}
			awards := []*protobuf.DROPINFO{dropInfo(dropTypeVItem, frame.PtID, points)}
			if err := tx.grantDrops(awards); err != nil {
				return err
			}
			reply.AwardList = awards
			return nil
		})
	}
	if refused(err) {
		return true, client.Send(&protobuf.SC_20206{Result: result(errRefused)})
	}
	if err != nil {
		return true, err
	}
	if err := client.Push(&protobuf.SC_20204{Info: []*protobuf.ACT_TASK_LIST{removed}}); err != nil {
		return true, err
	}
	return true, client.Send(reply)
}
