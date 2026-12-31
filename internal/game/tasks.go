package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// task_data_template / weekly_task_template sub_type: what a task counts.
// Requests record them on their Tx when they happen.
const (
	TaskSubDefeatEnemy   = 11   // enemy ships sunk in a battle
	TaskSubDefeatMonster = 14   // 击破魔物数量: enemy ships sunk in a won single boss stage, target: the stage (补丁 96)
	TaskSubGuardianGot   = 419  // 解锁守护神数量: the lottery's guardians got (absolute; 补丁 96)
	TaskSubDailyStage    = 26   // daily challenge battles won, target: stage id
	TaskSubExercise      = 27   // exercises fought, target: exerciseTaskWin for a win
	TaskSubShipWin       = 18   // campaign wins with a specified ship group
	TaskSubWin           = 20   // battles won
	TaskSubDefeatBoss    = 21   // boss fleets defeated
	TaskSubWinA          = 23   // battles won with A rank or better
	TaskSubWinS          = 24   // battles won with S rank
	TaskSubBuild         = 30   // ships built
	TaskSubRetireShip    = 31   // ships retired
	TaskSubEnhanceGear   = 40   // gear upgrades
	TaskSubScrapGear     = 41   // pieces of gear disassembled
	TaskSubCraftGear     = 42   // gear crafted
	TaskSubOpenTechBox   = 50   // successful equipment box opens, not synthesis
	TaskSubAcademyLevel  = 85   // canteen / merchant level (absolute)
	TaskSubBossRushEXWin = 108  // boss rush E.X battles won, target: the battle's number in the round (补丁 91)
	TaskSubResearch      = 110  // Research Academy projects claimed
	TaskSubHandbookPhase = 114  // commander manual tasks claimed, target: page id
	TaskSubUseItem       = 120  // items used, target: item id
	TaskSubSpendOil      = 121  // oil spent
	TaskSubObtainItem    = 130  // items obtained, target: item id
	TaskSubWeeklyPt      = 161  // weekly mission points obtained
	TaskSubLevel         = 1011 // commander level (absolute)
	TaskSubClearStage    = 1020 // stage cleared, target: chapter id
	TaskSubCruisePt      = 1023 // cruise pass points (absolute)
	TaskSubStars         = 1026 // main campaign stars (absolute)
	TaskSubSortieExp     = 1041 // ship EXP earned from sorties
	TaskSubTechPoints    = 1050 // Fleet Technology points (absolute), target: nation id, 0 for all
)

// Sub types whose event carries the current value (a level, a total) rather
// than an amount to add. Progress is counted by the server: neither the Lua
// (Task.getProgress, model/vo/task/task.lua, only computes the sub types the
// client can count itself) nor task_data_template says it; their descs do
// ("Reach Commander lv. 15", "Upgrade the Canteen or the Merchant to Level
// 2", "Gain a total of 12 stars").
var taskAbsoluteSubTypes = map[uint32]bool{
	TaskSubAcademyLevel: true,
	TaskSubLevel:        true,
	TaskSubCruisePt:     true,
	taskSubActivityPT:   true,
	TaskSubStars:        true,
	TaskSubTechPoints:   true,
	212:                 true, // research ship development level, not the number of blueprints
	TaskSubCityDPS:      true,
	TaskSubCityWave:     true,
	// the auction's: its best lot and its coins
	TaskSubAuctionLot:      true,
	TaskSubAuctionLotTotal: true,
	TaskSubAuctionGold:     true,
	TaskSubGuardianGot:     true, // 补丁 96
}

// Sub types a newly accepted task starts from what the commander already did.
// In the capture, tasks accepted mid-tutorial came with the commander level,
// stages cleared, stars and academy level, and with the build count unless
// they are auto_commit (the manual's "Build 1 ship" started at 0 when "Build
// 10 times in total" started at 1), while gear crafts / upgrades, wins and
// kills started back at 0. Server behaviour no table holds:
// task_data_template.count_inherit names one earlier task to take the count
// of, not a sub type.
var taskInheritedSubTypes = map[uint32]bool{
	TaskSubAcademyLevel: true,
	TaskSubLevel:        true,
	TaskSubClearStage:   true,
	TaskSubCruisePt:     true,
	TaskSubStars:        true,
	TaskSubTechPoints:   true,
	TaskSubCityDPS:      true,
	TaskSubCityWave:     true,
	TaskSubAuctionGold:  true,
	// not TaskSubGuardianGot: its tasks (19887 / 25187) are on activity task
	// pages, which don't read this table; the page counts the lottery's own
	// draws (guardianTaskProgress). Its counter also keeps the first run's
	// (5264) guardians on the same pools, so it must not be inherited (补丁 96)
}

// item_virtual_data_statistics ids earned from tasks (drop type 8)
const (
	VirtualItemWeeklyPt = 59012 // weekly mission points (WeekTaskProgress)
	VirtualItemCruisePt = 59599 // cruise pass points (SubmitActiveTaskCommand)
)

// ActivityConst.ACTIVITY_TYPE_* of the activities whose tasks come in
// SC_20201 (TotalTaskProxy)
const (
	activityTypeTasks             = 13
	activityTypeCruise            = 54 // PT_CRUSING
	activityTypePtHei5            = 130
	activityTypeBossRushDalCollab = 132
	activityTypeTaskRyza          = 89
	activityTypeHotspring2        = 100
	activityTypeNotTraceable      = 121
)

// taskActivityTypes are the activity_template types whose tasks come in
// SC_20201: TaskProxy holds those of the first four (TotalTaskProxy's
// normal_task_type, model/proxy/totaltaskproxy.lua), ActivityTaskProxy the
// others' (activity_task_type).
var taskActivityTypes = map[uint32]bool{
	activityTypeTasks: true, activityTypeCruise: true, activityTypePtHei5: true, activityTypeBossRushDalCollab: true,
	activityTypeTaskRyza: true, activityTypeHotspring2: true, activityTypeNotTraceable: true,
}

// normalTaskActivityTypes are the taskActivityTypes whose tasks TaskProxy
// holds (normal_task_type): what CS_20207 and CS_20209 are about.
var normalTaskActivityTypes = map[uint32]bool{
	activityTypeTasks: true, activityTypeCruise: true, activityTypePtHei5: true, activityTypeBossRushDalCollab: true,
}

// TaskEvent is something that happened that tasks count.
type TaskEvent struct {
	SubType    uint32   // task_data_template.sub_type, see TaskSub*
	Target     uint32   // chapter id, item id...; 0 when the event has none
	Count      uint32   // amount to add, or the new value for absolute sub types
	TargetType uint32   // commodity type for tasks with typed targets
	TaskID     uint32   // when set, update only this active task and leave shared counters alone
	Survived   bool     // TaskSubShipDefeatBoss: the ship (TargetType) had hp left at the end
	ShipGroups []uint32 // participating groups for TaskSubShipWin
	Strategies []uint32 // taskSubClueStage: the strategies the battle was fought with
}

// A saved ordinary task can outlive the activity that issued it.
func scheduledTaskClosed(id uint32) bool {
	if page := winterTaskPage(id); page != 0 {
		_, open := openActivity(page, time.Now())
		return !open
	}
	return blackSunTaskClosed(id)
}

func blackSunTaskClosed(id uint32) bool {
	if !blackSunTask(id) {
		return false
	}
	_, open := openActivity(blackSunActivity, time.Now())
	return !open
}

// taskList is SC_20001, TaskProxy's tasks: the running ones, then the
// research ships' claimed ones with their submit_time, which TaskProxy
// keeps as finished (initTaskInfo's finishData): the Dev. Dock reads a
// research's state from them (ShipBluePrint:getTaskStateById,
// isFinishPrevTask). So are the claimed tasks of a running mini-event's task
// list (Activity:canPermanentFinish) and of a running returning player
// campaign (RefluxTaskView).
func taskList(ctx context.Context, queries *db.Queries, commanderID uint32) (*protobuf.SC_20001, error) {
	tasks, err := queries.ListTasks(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	kept, err := permanentClaimedTasks(ctx, queries, commanderID)
	if err != nil {
		return nil, err
	}
	reflux, err := refluxClaimedTasks(ctx, queries, commanderID, time.Now())
	if err != nil {
		return nil, err
	}
	maps.Copy(kept, reflux)
	poolKept, err := taskPoolKept(ctx, queries, commanderID, time.Now())
	if err != nil {
		return nil, err
	}
	maps.Copy(kept, poolKept)
	commander, err := queries.GetCommander(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	celebration, open := newServerActivity(commander, time.Now())
	activeCelebration := map[uint32]bool{}
	if open {
		for _, id := range newServerTaskIDs(celebration) {
			activeCelebration[id] = true
			kept[id] = true
		}
	}
	storyVisible, storyPaid, err := ordinaryBlackSunStory(ctx, queries, commanderID, time.Now())
	if err != nil {
		return nil, err
	}
	tasks = slices.DeleteFunc(tasks, func(task db.ListTasksRow) bool {
		if task.TaskID == blackSunStoryTask {
			return !storyVisible || storyPaid
		}
		return scheduledTaskClosed(task.TaskID) || (isNewServerTask(task.TaskID) && !activeCelebration[task.TaskID])
	})
	// random daily tasks (A2): not today's, or of an activity that is not running
	listed := make([]uint32, len(tasks))
	for i, task := range tasks {
		listed[i] = task.TaskID
	}
	stale, err := staleRandomDailyTasks(ctx, queries, commanderID, listed, time.Now())
	if err != nil {
		return nil, err
	}
	if len(stale) > 0 {
		tasks = slices.DeleteFunc(tasks, func(task db.ListTasksRow) bool { return stale[task.TaskID] })
	}
	// task pool tasks (type 86) of a pool that is not running (taskpool.go)
	listed = listed[:0]
	for _, task := range tasks {
		listed = append(listed, task.TaskID)
	}
	stalePool, err := staleTaskPoolTasks(ctx, queries, commanderID, listed, time.Now())
	if err != nil {
		return nil, err
	}
	if len(stalePool) > 0 {
		tasks = slices.DeleteFunc(tasks, func(task db.ListTasksRow) bool { return stalePool[task.TaskID] })
	}
	msg := &protobuf.SC_20001{Info: make([]*protobuf.TASKINFO, len(tasks))}
	for i, task := range tasks {
		msg.Info[i] = &protobuf.TASKINFO{
			Id:         proto.Uint32(task.TaskID),
			Progress:   proto.Uint32(task.Progress),
			AcceptTime: proto.Uint32(task.AcceptTime),
		}
	}
	claimed, err := queries.ListSubmittedTasks(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	for _, task := range claimed {
		if task.TaskID == blackSunStoryTask {
			if !storyVisible {
				continue
			}
			storyPaid = false // keep the original submit time when both records exist
		}
		// TaskProxy needs earlier claims to unlock the following group.
		if blackSunTask(task.TaskID) || winterTaskPage(task.TaskID) != 0 {
			kept[task.TaskID] = !scheduledTaskClosed(task.TaskID)
		}
		if blueprintTask(task.TaskID) || kept[task.TaskID] {
			msg.Info = append(msg.Info, &protobuf.TASKINFO{
				Id:         proto.Uint32(task.TaskID),
				Progress:   proto.Uint32(task.Progress),
				AcceptTime: proto.Uint32(task.AcceptTime),
				SubmitTime: proto.Uint32(task.SubmitTime),
			})
		}
	}
	if storyPaid {
		// Task.setTaskFinish uses 1 for an activity finish with no timestamp.
		msg.Info = append(msg.Info, &protobuf.TASKINFO{
			Id: proto.Uint32(blackSunStoryTask), Progress: proto.Uint32(1), SubmitTime: proto.Uint32(1),
		})
	}
	return msg, nil
}

// activityTasksList is SC_20201, the tasks of the open task activities
// (TotalTaskProxy).
func (game *Game) activityTasksList(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) (*protobuf.SC_20201, error) {
	activities, err := game.activityTaskLists(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	msg := &protobuf.SC_20201{}
	for _, activity := range activities {
		info := &protobuf.ACT_TASK_INIT_LIST{ActId: proto.Uint32(activity.id)}
		for _, task := range activity.tasks {
			if task.finished {
				info.FinishIds = append(info.FinishIds, task.taskID)
				continue
			}
			info.Tasks = append(info.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.taskID), Progress: proto.Uint32(task.progress)})
		}
		msg.Info = append(msg.Info, info)
	}
	// the avatar frames' own tasks (avatarframe.go)
	frames, err := avatarFrameTaskInit(ctx, queries, commanderID, now)
	if err != nil {
		return nil, err
	}
	msg.Info = append(msg.Info, frames...)
	return msg, nil
}

// weeklyInfo is SC_20101.info, the weekly missions: their progress, the
// points earned and the reward level claimed.
func (game *Game) weeklyInfo(ctx context.Context, queries *db.Queries, commanderID uint32) (*protobuf.WEEKLY_INFO, error) {
	tasks, err := queries.ListWeeklyTasks(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	rewardLevel, err := queries.GetWeeklyRewardLevel(ctx, commanderID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	pt, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: VirtualItemWeeklyPt})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	info := &protobuf.WEEKLY_INFO{Pt: proto.Uint32(pt), RewardLv: proto.Uint32(rewardLevel)}
	for _, task := range tasks {
		info.Task = append(info.Task, &protobuf.WEEKLY_TASK_P20{Id: proto.Uint32(task.TaskID), Progress: proto.Uint32(task.Progress)})
	}
	return info, nil
}

// Task types (task_data_template type, model/vo/task/task.lua)
const (
	taskTypeScenario  = 1  // Task.TYPE_SCENARIO, the main story
	taskTypeNewWeekly = 13 // Task.TYPE_NEW_WEEKLY
)

// starterTasks are the tasks besides the commander manual unlock ones a new
// commander at level gets: the head of the main story chain (TYPE_SCENARIO
// with is_head, task 1 "An Exercise") and a draw of weeklyBonusTasks
// TYPE_NEW_WEEKLY tasks open at level (the capture drew 7307 and 7310 out of
// 7304, 7306, 7307, 7310; weekly_fixed_task 7311 is level 80).
func starterTasks(level uint32) []uint32 {
	var tasks []uint32
	for id, config := range taskConfigs {
		if config.Level <= level && config.Type == taskTypeScenario && config.IsHead == 1 {
			tasks = append(tasks, id)
		}
	}
	slices.Sort(tasks)
	return append(tasks, weeklyBonusDraw(level)...)
}

// weeklyFixedTasksAt are the weeklyFixedTasks open at level.
func weeklyFixedTasksAt(level uint32) []uint32 {
	var ids []uint32
	for _, id := range weeklyFixedTasks {
		if config, ok := taskConfigs[id]; ok && config.Level <= level {
			ids = append(ids, id)
		}
	}
	return ids
}

// weeklyBonusDraw draws the weeklyBonusTasks TYPE_NEW_WEEKLY tasks a
// commander at level is offered for a week, after the weeklyFixedTasks
// open at level.
func weeklyBonusDraw(level uint32) []uint32 {
	var fixed, bonus []uint32
	for id, config := range taskConfigs {
		switch {
		case config.Level > level || config.Type != taskTypeNewWeekly:
		case slices.Contains(weeklyFixedTasks, id):
			fixed = append(fixed, id)
		default:
			bonus = append(bonus, id)
		}
	}
	slices.Sort(fixed)
	slices.Sort(bonus)
	rand.Shuffle(len(bonus), func(i, j int) { bonus[i], bonus[j] = bonus[j], bonus[i] })
	return append(fixed, bonus[:min(int(weeklyBonusTasks), len(bonus))]...)
}

// grantTasksStarter gives a new commander the capture's SC_20001 tasks: the
// tasks that unlock commander manual pages (tutorial_handbook_task.unlock,
// 23501-23517) and starterTasks, plus the first step of every weekly mission
// chain open at level 1 (weekly_task_template, 10001, 10011, ... 10141).
func grantTasksStarter(tx *Tx, commander db.Commander) error {
	ctx, queries := tx.ctx, tx.Queries
	// what a new commander already is, for tasks that start from it
	for _, counter := range []TaskEvent{{SubType: TaskSubLevel, Count: commander.Level}, {SubType: TaskSubAcademyLevel, Count: 1}} {
		if err := queries.SetTaskCounter(ctx, db.SetTaskCounterParams{CommanderID: commander.ID, SubType: counter.SubType, Value: counter.Count}); err != nil {
			return err
		}
	}
	tasks := append(slices.Clone(handbookUnlockTasks), starterTasks(commander.Level)...)
	if _, err := acceptTasks(ctx, queries, commander.ID, tasks, uint32(commander.RegisteredAt)); err != nil {
		return err
	}
	if _, err := unlockWeeklyTasks(ctx, queries, commander.ID, commander.Level); err != nil {
		return err
	}
	if err := queries.SetWeeklyRewardLevel(ctx, db.SetWeeklyRewardLevelParams{CommanderID: commander.ID, RewardLv: 0}); err != nil {
		return err
	}
	_, err := syncNewServerTasks(ctx, queries, commander.ID, time.Unix(commander.RegisteredAt, 0))
	return err
}

// unlockWeeklyTasks adds the first step of the weekly mission chains (ids
// grouped by tens: 10001-10007, 10011-10016...) open at level that the
// commander doesn't have yet, and returns them.
func unlockWeeklyTasks(ctx context.Context, queries *db.Queries, commanderID uint32, level uint32) ([]uint32, error) {
	// claimed steps included: a chain claimed to its end isn't given again
	current, err := queries.ListWeeklyTaskIDs(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	have := map[uint32]bool{}
	for _, id := range current {
		have[id/10] = true
	}
	first := map[uint32]weeklyTaskConfig{}
	for _, config := range weeklyTaskConfigs {
		if step, ok := first[config.ID/10]; !ok || config.ID < step.ID {
			first[config.ID/10] = config
		}
	}
	var added []uint32
	for chain, step := range first {
		if have[chain] || step.Level > level {
			continue
		}
		if err := queries.CreateWeeklyTask(ctx, db.CreateWeeklyTaskParams{CommanderID: commanderID, TaskID: step.ID, Progress: 0}); err != nil {
			return nil, err
		}
		added = append(added, step.ID)
	}
	slices.Sort(added)
	return added, nil
}

type taskCounterKey struct{ subType, target uint32 }

func listTaskCounters(ctx context.Context, queries *db.Queries, commanderID uint32) (map[taskCounterKey]uint32, error) {
	rows, err := queries.ListTaskCounters(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	counters := make(map[taskCounterKey]uint32, len(rows))
	for _, row := range rows {
		counters[taskCounterKey{row.SubType, row.Target}] = row.Value
	}
	return counters, nil
}

// taskCounter is one of the commander's task counters, 0 when nothing
// counted for it yet.
func taskCounter(ctx context.Context, queries *db.Queries, commanderID, subType, target uint32) (uint32, error) {
	value, err := queries.GetTaskCounter(ctx, db.GetTaskCounterParams{CommanderID: commanderID, SubType: subType, Target: target})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return value, err
}

// cruisePt is the current pass's virtual item 59599 total, including any
// absolute event already recorded in this transaction.
func (tx *Tx) cruisePt() (uint32, error) {
	for _, event := range slices.Backward(tx.events) {
		if event.SubType == TaskSubCruisePt {
			return event.Count, nil
		}
	}
	id := currentCruiseID(time.Now())
	if id == 0 {
		return 0, nil
	}
	config, ok := activitySnapshot().configs[id]
	if !ok {
		return 0, nil // reloaded without it between the two reads
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return 0, err
	}
	return cruiseActivityPT(tx.ctx, tx.Queries, tx.commanderID, state)
}

// initialProgress is where a task accepted now starts, see
// taskInheritedSubTypes.
func initialProgress(config taskConfig, counters map[taskCounterKey]uint32) uint32 {
	if !taskInheritedSubTypes[config.SubType] && !(config.SubType == TaskSubBuild && config.AutoCommit == 0) {
		return 0
	}
	target := config.target
	var progress uint32
	switch {
	case target.any || target.min != nil:
		progress = counters[taskCounterKey{config.SubType, 0}]
	default:
		for _, id := range target.ids {
			value := counters[taskCounterKey{config.SubType, id}]
			if taskAbsoluteSubTypes[config.SubType] {
				progress = max(progress, value)
			} else {
				progress += value
			}
		}
	}
	return min(progress, config.TargetNum)
}

// acceptTasks gives the commander the tasks they don't have yet and returns
// them as SC_20003 (nil when there is none). Unknown task ids are skipped.
func acceptTasks(ctx context.Context, queries *db.Queries, commanderID uint32, ids []uint32, now uint32) (*protobuf.SC_20003, error) {
	counters, err := listTaskCounters(ctx, queries, commanderID)
	if err != nil {
		return nil, err
	}
	added := &protobuf.SC_20003{}
	for _, id := range ids {
		config, ok := taskConfigs[id]
		if !ok || scheduledTaskClosed(id) {
			continue
		}
		progress := initialProgress(config, counters)
		// Login tasks are complete even on an old save without a level counter.
		if id == blackSunLoginTask || id == returnFirstTask || winterTaskPage(id) == winterLoginPage {
			progress = 1
		}
		if id == blackSunStoryTask {
			pending, err := ordinaryBlackSunPending(ctx, queries, commanderID)
			if err != nil {
				return nil, err
			}
			if !pending {
				continue
			}
			read, err := blackSunStoryRead(ctx, queries, commanderID)
			if err != nil {
				return nil, err
			}
			if read {
				progress = 1
			}
		}
		if manualShipLevelTask(config) {
			progress, err = manualShipLevelProgress(ctx, queries, commanderID, config)
			if err != nil {
				return nil, err
			}
		}
		if researchRewardStateTask(id) {
			// Separate from manual state despite shared subtype 1013.
			progress, err = researchRewardStateProgress(ctx, queries, commanderID, config)
			if err != nil {
				return nil, err
			}
		}
		if manualStateTask(config) {
			progress, err = manualStateProgress(ctx, queries, commanderID, config)
			if err != nil {
				return nil, err
			}
		}
		created, err := queries.CreateTask(ctx, db.CreateTaskParams{CommanderID: commanderID, TaskID: id, Progress: progress, AcceptTime: now})
		if err != nil {
			return nil, err
		}
		if created == 0 {
			continue
		}
		added.Info = append(added.Info, &protobuf.TASK_ADD{
			Id:         proto.Uint32(id),
			Progress:   proto.Uint32(progress),
			AcceptTime: proto.Uint32(now),
			SubmitTime: proto.Uint32(0),
		})
	}
	if len(added.Info) == 0 {
		return nil, nil
	}
	return added, nil
}

// acceptTasksPush gives the commander tasks (e.g. the ones an activity hands
// out) and pushes them (SC_20003).
func (game *Game) acceptTasksPush(ctx context.Context, client *connection.Client, ids ...uint32) error {
	added, err := acceptTasks(ctx, game.DB.Queries, client.CommanderID, ids, uint32(time.Now().Unix()))
	if err != nil || added == nil {
		return err
	}
	return client.Push(added)
}

func taskEventMatches(taskID uint32, rawTarget json.RawMessage, target taskTarget, event TaskEvent) bool {
	if event.TaskID != 0 {
		return event.TaskID == taskID
	}
	switch event.SubType {
	case taskSubCurrentBeacon:
		// A successful battle beginning counts as participation.
		// The analysis-only task is updated at successful beacon activation.
		return taskID != currentBeaconAnalysisTask && target.matches(event.Target)
	case taskSubCoreShopPurchase:
		return coreShopTargetMatches(rawTarget, target, event)
	case TaskSubShipWin:
		return slices.ContainsFunc(event.ShipGroups, target.matches)
	case TaskSubShipDefeatBoss:
		return target.matches(event.Target) && shipBossTaskMatches(taskID, event)
	case taskSubClueStage:
		return target.matches(event.Target) && clueStrategiesMatch(taskID, event.Strategies)
	default:
		return target.matches(event.Target)
	}
}

// applyTaskEvents stores events (counters and task progress) and returns the
// progress pushes to send: SC_20002 (tasks), SC_20102 (weekly missions),
// SC_20103 (weekly missions unlocked by a level up), SC_20202 (activity
// tasks). Game.tx runs it for the events a request records.
func (game *Game) applyTaskEvents(ctx context.Context, queries *db.Queries, commanderID uint32, events []TaskEvent) ([]proto.Message, error) {
	if len(events) == 0 {
		return nil, nil
	}
	counters, err := listTaskCounters(ctx, queries, commanderID)
	if err != nil {
		return nil, err
	}
	changed := map[taskCounterKey]bool{}
	subTypes := map[uint32]bool{}
	var level uint32
	for _, event := range events {
		subTypes[event.SubType] = true
		if event.TaskID != 0 {
			continue
		}
		keys := []taskCounterKey{{event.SubType, event.Target}}
		if event.Target != 0 {
			keys = append(keys, taskCounterKey{event.SubType, 0})
		}
		for _, key := range keys {
			switch {
			case !taskAbsoluteSubTypes[event.SubType]:
				counters[key] += event.Count
			case key.target == event.Target || event.Count > counters[key]:
				counters[key] = event.Count
			}
			changed[key] = true
		}
		if event.SubType == TaskSubLevel {
			level = event.Count
		}
	}
	for key := range changed {
		if err := queries.SetTaskCounter(ctx, db.SetTaskCounterParams{CommanderID: commanderID, SubType: key.subType, Target: key.target, Value: counters[key]}); err != nil {
			return nil, err
		}
	}

	// progress returns the task's progress after the events, and whether any
	// of them counted for it
	progress := func(taskID, subType uint32, rawTarget json.RawMessage, target taskTarget, current uint32) (uint32, bool) {
		counted := false
		for _, event := range events {
			if event.SubType != subType || !taskEventMatches(taskID, rawTarget, target, event) {
				continue
			}
			counted = true
			if taskAbsoluteSubTypes[subType] {
				current = event.Count
			} else {
				current += event.Count
			}
		}
		return current, counted
	}

	var pushes []proto.Message
	// the commander's tasks are only read when a task counts an event's
	// sub type at all
	counts := func(idsBySubType map[uint32][]uint32) bool {
		for subType := range subTypes {
			if len(idsBySubType[subType]) > 0 {
				return true
			}
		}
		return false
	}
	if counts(taskIDsBySubType) {
		tasks, err := queries.ListTasks(ctx, commanderID)
		if err != nil {
			return nil, err
		}
		taskProgress := &protobuf.SC_20002{}
		for _, task := range tasks {
			config, ok := taskConfigs[task.TaskID]
			if !ok || scheduledTaskClosed(task.TaskID) {
				continue
			}
			if isNewServerTask(task.TaskID) {
				allowed, err := newServerTaskAllowed(ctx, queries, commanderID, task.TaskID, time.Now())
				if err != nil {
					return nil, err
				}
				if !allowed || config.SubType == TaskSubShipLevel {
					continue
				}
			}
			value, counted := progress(task.TaskID, config.SubType, config.TargetID, config.target, task.Progress)
			if !counted {
				continue
			}
			if task.TaskID == blackSunStoryTask {
				pending, err := ordinaryBlackSunPending(ctx, queries, commanderID)
				if err != nil {
					return nil, err
				}
				if !pending {
					continue
				}
			}
			// TaskProxy tasks stop at their target (the second win re-sends
			// "An Exercise" at 1/1)
			value = min(value, config.TargetNum)
			if err := queries.SetTaskProgress(ctx, db.SetTaskProgressParams{Progress: value, CommanderID: commanderID, TaskID: task.TaskID}); err != nil {
				return nil, err
			}
			taskProgress.Info = append(taskProgress.Info, &protobuf.TASK_PROGRESS{Id: proto.Uint32(task.TaskID), Progress: proto.Uint32(value)})
		}
		if len(taskProgress.Info) > 0 {
			pushes = append(pushes, taskProgress)
		}
	}

	if counts(weeklyTaskIDsBySubType) {
		weekly, err := queries.ListWeeklyTasks(ctx, commanderID)
		if err != nil {
			return nil, err
		}
		weeklyProgress := &protobuf.SC_20102{}
		for _, task := range weekly {
			config, ok := weeklyTaskConfigs[task.TaskID]
			if !ok {
				continue
			}
			// weekly missions keep counting past their target (2/1 wins in the
			// capture)
			value, counted := progress(task.TaskID, config.SubType, config.TargetID, config.target, task.Progress)
			if !counted {
				continue
			}
			if err := queries.SetWeeklyTaskProgress(ctx, db.SetWeeklyTaskProgressParams{Progress: value, CommanderID: commanderID, TaskID: task.TaskID}); err != nil {
				return nil, err
			}
			weeklyProgress.Task = append(weeklyProgress.Task, &protobuf.WEEKLY_TASK_P20{Id: proto.Uint32(task.TaskID), Progress: proto.Uint32(value)})
		}
		if len(weeklyProgress.Task) > 0 {
			pushes = append(pushes, weeklyProgress)
		}
	}
	if level > 0 {
		unlocked, err := unlockWeeklyTasks(ctx, queries, commanderID, level)
		if err != nil {
			return nil, err
		}
		if len(unlocked) > 0 {
			pushes = append(pushes, &protobuf.SC_20103{Id: unlocked})
		}
		// the research ships' opening tasks of the level
		opened, err := acceptTasks(ctx, queries, commanderID, blueprintOpenTasksAt(level), uint32(time.Now().Unix()))
		if err != nil {
			return nil, err
		}
		if opened != nil {
			pushes = append(pushes, opened)
		}
	}

	// the same for the open activities' tasks
	activities := openTaskActivities(time.Now())
	activityCounts := false
	for _, activity := range activities {
		for _, task := range activity.tasks {
			config, ok := taskConfigs[task.taskID]
			activityCounts = activityCounts || (ok && subTypes[config.SubType])
		}
	}
	if !activityCounts {
		return pushes, nil
	}
	if err := activityTaskProgress(ctx, queries, commanderID, activities); err != nil {
		return nil, err
	}
	activityProgress := &protobuf.SC_20202{}
	for _, activity := range activities {
		info := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(activity.id)}
		for _, task := range activity.tasks {
			config, ok := taskConfigs[task.taskID]
			if !ok || task.finished {
				continue
			}
			value, counted := progress(task.taskID, config.SubType, config.TargetID, config.target, task.progress)
			if !counted {
				continue
			}
			if activity.id == blackSunStoryPage {
				// The story was stored before this event. Its projection already
				// includes the current read, so do not add the event a second time.
				value = task.progress
			}
			if err := queries.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: commanderID, ActID: activity.id, TaskID: task.taskID, Progress: value}); err != nil {
				return nil, err
			}
			info.Tasks = append(info.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.taskID), Progress: proto.Uint32(value)})
		}
		if len(info.Tasks) > 0 {
			activityProgress.Info = append(activityProgress.Info, info)
		}
	}
	if len(activityProgress.Info) > 0 {
		pushes = append(pushes, activityProgress)
	}
	return pushes, nil
}

type activityTask struct {
	taskID   uint32
	progress uint32
	finished bool
}

type taskActivity struct {
	id    uint32
	tasks []activityTask
}

// activityTaskLists are the open task activities with their tasks and the
// commander's progress on them.
func (game *Game) activityTaskLists(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) ([]taskActivity, error) {
	activities := openTaskActivities(now)
	if err := activityTaskProgress(ctx, queries, commanderID, activities); err != nil {
		return nil, err
	}
	return activities, nil
}

// openTaskActivities are the task activities (activity_template rows of
// taskActivityTypes) running at now with their tasks, without progress.
func openTaskActivities(now time.Time) []taskActivity {
	var activities []taskActivity
	data := activitySnapshot()
	for _, config := range data.taskActivities {
		if !config.Time.Open(now) || (config.ID == blackSunStoryPage && !blackSunStoryPaired(data, now)) {
			continue
		}
		activity := taskActivity{id: config.ID}
		for _, taskID := range activityTaskIDs(config, now) {
			activity.tasks = append(activity.tasks, activityTask{taskID: taskID})
		}
		activities = append(activities, activity)
	}
	return activities
}

// openActivityIDs are the ids of the task activities running at now: the log's
// view of what a submitted act_id could have matched.
func openActivityIDs(now time.Time) []uint32 {
	activities := openTaskActivities(now)
	ids := make([]uint32, 0, len(activities))
	for _, activity := range activities {
		ids = append(ids, activity.id)
	}
	return ids
}

// activityTaskProgress fills in the commander's progress on activities' tasks.
func activityTaskProgress(ctx context.Context, queries *db.Queries, commanderID uint32, activities []taskActivity) error {
	// the daily tasks of a rolled activity (activitydaily.go) start over
	// before their rows are read, whichever way they are reached
	now := time.Now()
	for _, activity := range activities {
		if _, _, err := rollActivityDay(ctx, queries, commanderID, activity.id, now); err != nil {
			return err
		}
	}
	rows, err := queries.ListActivityTasks(ctx, commanderID)
	if err != nil {
		return err
	}
	stored := map[[2]uint32]db.ListActivityTasksRow{}
	for _, row := range rows {
		stored[[2]uint32{row.ActID, row.TaskID}] = row
	}
	activityTable := activitySnapshot().configs
	for _, activity := range activities {
		for i, task := range activity.tasks {
			row := stored[[2]uint32{activity.id, task.taskID}]
			activity.tasks[i].progress, activity.tasks[i].finished = row.Progress, row.Finished
			taskConfig := taskConfigs[task.taskID]
			if row.Finished {
				continue
			}
			if activity.id == blackSunStoryPage {
				paid, err := winterTaskSubmitted(ctx, queries, commanderID, blackSunStoryTask)
				if err != nil {
					return err
				}
				read, err := blackSunStoryRead(ctx, queries, commanderID)
				if err != nil {
					return err
				}
				activity.tasks[i] = activityTask{taskID: blackSunStoryTask, finished: paid}
				if read {
					activity.tasks[i].progress = 1
				}
				continue
			}
			// 补丁 55: the activity tasks "登录游戏" (sub_type 1011, target 1) have
			// no event of their own: 1011 is the commander level, which only
			// moves on a level up. A commander is always level 1 or more, so
			// the task is done once it is on the page (the client's own
			// progress for it is the server's, nothing to count).
			if taskConfig.SubType == TaskSubLevel && taskConfig.TargetNum == 1 && activity.tasks[i].progress < 1 {
				activity.tasks[i].progress = 1
			}
			// 补丁 56: a task asking for material shows what is held (activitymaterial.go)
			if kind, item, _, ok := materialTask(taskConfig); ok {
				held, err := materialHeld(ctx, queries, commanderID, kind, item)
				if err != nil {
					return err
				}
				activity.tasks[i].progress = held
			}
			// 补丁 94: a holiday villa's 1007 task is done while every item it lists is held
			if value, ok, err := materialSetProgress(ctx, queries, commanderID, taskConfig); err != nil {
				return err
			} else if ok {
				activity.tasks[i].progress = value
			}
			// 补丁 98: 客栈等级 / 建筑等级 (9008 / 9009) read the TOWN2 (activitytown2.go)
			if value, ok, err := town2TaskProgress(ctx, queries, commanderID, taskConfig); err != nil {
				return err
			} else if ok {
				activity.tasks[i].progress = value
			}
			// 补丁 97: 小镇等级 / 建筑等级 tasks read the town (activitytown.go)
			if value, ok, err := townTaskProgress(ctx, queries, commanderID, taskConfig); err != nil {
				return err
			} else if ok {
				activity.tasks[i].progress = value
			}
			// 补丁 96: 解锁守护神数量 counts the guardians got, also before the page opened
			if taskConfig.SubType == TaskSubGuardianGot {
				got, err := guardianTaskProgress(ctx, queries, commanderID, now)
				if err != nil {
					return err
				}
				activity.tasks[i].progress = max(activity.tasks[i].progress, got)
			}
			if taskConfig.SubType == taskSubCruiseWeek {
				activity.tasks[i].progress = cruiseWeekTaskProgress(taskConfig, func(id uint32) bool {
					return stored[[2]uint32{activity.id, id}].Finished
				})
			}
			if taskConfig.SubType == taskSubActivityPT && len(taskConfig.target.ids) == 1 {
				linked := activityTable[taskConfig.target.ids[0]]
				if pt, ok := ptMark2Config(linked); ok {
					state, err := activityState(ctx, queries, commanderID, linked)
					if err != nil {
						return err
					}
					total, err := ptMark2Total(ctx, queries, commanderID, state, pt.PT)
					if err != nil {
						return err
					}
					activity.tasks[i].progress = total
				}
			}
		}
	}
	return nil
}

// activityTaskIDs lists an activity's tasks: config_data holds them, except
// for the cruise pass where it holds battlepass_task_group ids, a group
// opening each week (group_mask) since the activity started
// (CrusingTaskLayer, GetServerOverWeek).
//
// 补丁 43 (2026-12-08): the ids with no row in the task table are left out
// (knownTasks): a few task pages (5344, 5406, 5714, 5751, 50603) list a task
// or four that neither the client's nor the server's table has, and handing
// the client an id it has no row for breaks the page.
func activityTaskIDs(config activityConfig, now time.Time) []uint32 {
	if config.Type == activityTypePtHei5 {
		return winterPassTaskIDs(config, now)
	}
	if config.Type != activityTypeCruise {
		return knownTasks(config.tasks)
	}
	elapsed := now.Sub(periodStart(cruiseScheduleStart(config), week)).Truncate(time.Second)
	weeks := uint32(max(0, (elapsed+week-1)/week))
	var tasks []uint32
	for _, groupID := range config.tasks {
		group, ok := battlepassTaskGroups[groupID]
		if !ok || (group.IsOntime == 1 && group.GroupMask > weeks) {
			continue
		}
		tasks = append(tasks, group.tasks...)
	}
	return tasks
}

// awardChoice picks the award_choice option the client chose (CS_20005
// choice_award, for tasks with selectable rewards), nil if it isn't one.
func awardChoice(config taskConfig, chosen []*protobuf.DROPINFO) [][]uint32 {
	var options [][][]uint32
	if len(chosen) == 0 || json.Unmarshal(config.AwardChoice, &options) != nil {
		return nil
	}
	for _, option := range options {
		if len(option) != len(chosen) {
			continue
		}
		same := true
		for i, drop := range option {
			if len(drop) < 3 || drop[0] != chosen[i].GetType() || drop[1] != chosen[i].GetId() || drop[2] != chosen[i].GetNumber() {
				same = false
				break
			}
		}
		if same {
			return option
		}
	}
	return nil
}

// handleSubmitTask claims a finished task's reward (SubmitTaskCommand). The
// progress the rewards cause and the tasks it leads to (next_task) are pushed
// before the reply, as in the capture; the client drops the task itself.
func (game *Game) handleSubmitTask(client *connection.Client, req *protobuf.CS_20005) error {
	ctx := context.Background()
	claim, ok, err := game.taskClaim(ctx, client.CommanderID, req.GetId())
	if err != nil {
		return err
	}
	if ok && len(req.GetChoiceAward()) > 0 {
		claim.drops = awardChoice(claim.config, req.GetChoiceAward())
		ok = claim.drops != nil
	}
	if !ok {
		logger.WithFields("Task", logger.FieldValue("id", req.GetId()), logger.FieldValue("progress", claim.task.Progress), logger.FieldValue("target", claim.config.TargetNum)).Warn("claim refused")
		return client.Send(&protobuf.SC_20006{Result: result(errRefused)})
	}
	// what the commander is paid in: see newServerTaskDrops (taskClaim itself
	// keeps the task table's drops)
	claim.drops = newServerTaskDrops(claim.task.TaskID, claim.drops, time.Now())
	awards, err := game.claimTasks(ctx, client, []taskClaimed{claim}, nil)
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_20006{Result: result(err), AwardList: awards})
}

// handleSubmitTasks claims several finished tasks at once
// (SubmitTaskOneStepCommand, the missions' claim all): the claimed ids and
// their rewards together. The client checked them all, a task that can't be
// claimed is left out.
func (game *Game) handleSubmitTasks(client *connection.Client, req *protobuf.CS_20011) error {
	ctx := context.Background()
	reply := &protobuf.SC_20012{}
	var claims []taskClaimed
	for _, id := range req.GetIdList() {
		claim, ok, err := game.taskClaim(ctx, client.CommanderID, id)
		if err != nil {
			return err
		}
		if ok && !slices.Contains(reply.IdList, id) {
			claim.drops = newServerTaskDrops(claim.task.TaskID, claim.drops, time.Now())
			claims = append(claims, claim)
			reply.IdList = append(reply.IdList, id)
		}
	}
	awards, err := game.claimTasks(ctx, client, claims, nil)
	if refused(err) {
		// a "Gather" task the commander can't pay: nothing claimed
		return client.Send(&protobuf.SC_20012{})
	} else if err != nil {
		return err
	}
	reply.AwardList = awards
	return client.Send(reply)
}

// taskClaimed is a finished, unclaimed task and the drops claiming it gives.
type taskClaimed struct {
	task   db.CommanderTask
	config taskConfig
	drops  [][]uint32
}

// taskClaim is task id if the commander can claim it.
func (game *Game) taskClaim(ctx context.Context, commanderID, id uint32) (taskClaimed, bool, error) {
	if allowed, err := scheduledClaimAllowed(ctx, game.DB.Queries, commanderID, id, time.Now()); err != nil || !allowed {
		return taskClaimed{}, false, err
	}
	if isNewServerTask(id) {
		if _, err := game.syncNewServerTasks(ctx, commanderID, time.Now()); err != nil {
			return taskClaimed{}, false, err
		}
		allowed, err := newServerTaskAllowed(ctx, game.DB.Queries, commanderID, id, time.Now())
		if err != nil || !allowed {
			return taskClaimed{}, false, err
		}
	}
	if held, err := randomDailyTaskAllowed(ctx, game.DB.Queries, commanderID, id, time.Now()); err != nil || !held {
		return taskClaimed{}, false, err
	}
	if held, err := taskPoolTaskAllowed(ctx, game.DB.Queries, commanderID, id, time.Now()); err != nil || !held {
		return taskClaimed{}, false, err
	}
	// a vote stage's ticket task, while the stage runs and isn't full (activityvote.go, 补丁 83)
	if held, err := voteTaskAllowed(ctx, game.DB.Queries, commanderID, id, time.Now()); err != nil || !held {
		return taskClaimed{}, false, err
	}
	config, ok := taskConfigs[id]
	task, err := game.DB.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return taskClaimed{}, false, nil
	}
	if err != nil {
		return taskClaimed{}, false, err
	}
	if ok && manualShipLevelTask(config) && task.SubmitTime == 0 {
		task.Progress, err = manualShipLevelProgress(ctx, game.DB.Queries, commanderID, config)
		if err != nil {
			return taskClaimed{}, false, err
		}
	}
	if ok && researchRewardStateTask(id) && task.SubmitTime == 0 {
		progress, err := researchRewardStateProgress(ctx, game.DB.Queries, commanderID, config)
		if err != nil {
			return taskClaimed{}, false, err
		}
		task.Progress = max(task.Progress, progress)
	}
	// a "Gather" task's progress is what the commander owns, paid on claim
	if ok && manualStateTask(config) && task.SubmitTime == 0 {
		task.Progress, err = manualStateProgress(ctx, game.DB.Queries, commanderID, config)
		if err != nil {
			return taskClaimed{}, false, err
		}
	}
	reached := task.Progress >= config.TargetNum || taskGiveCost(config) != nil
	ok = ok && task.SubmitTime == 0 && reached
	drops := config.awards
	refluxDrops, isReflux, unlocked, err := refluxTaskClaim(ctx, game.DB.Queries, commanderID, id, time.Now())
	if err != nil {
		return taskClaimed{}, false, err
	}
	if isReflux {
		drops, ok = refluxDrops, ok && unlocked
	}
	return taskClaimed{task: task, config: config, drops: drops}, ok, nil
}

// claimTasks submits claims in one unit of work: their drops, the commander
// manual progress they make, then the tasks they lead to (next_task), which
// start from the counters the claims updated and are pushed before the
// reply. pay, when not nil, runs first in the same unit of work (the
// vouchers of a quick finish); its error, a refusal too, is returned as is.
func (game *Game) claimTasks(ctx context.Context, client *connection.Client, claims []taskClaimed, pay func(tx *Tx) error) ([]*protobuf.DROPINFO, error) {
	now := uint32(time.Now().Unix())
	var awards []*protobuf.DROPINFO
	var next *protobuf.SC_20003
	var guildNotices []*guildNotices
	err := game.tx(ctx, client, func(tx *Tx) error {
		if pay != nil {
			if err := pay(tx); err != nil {
				return err
			}
		}
		var nextIDs []uint32
		var updateReturn bool
		for _, claim := range claims {
			// Recheck under the write transaction: another connection may have
			// claimed this task or renewed its daily generation since taskClaim.
			current, err := tx.GetTask(ctx, db.GetTaskParams{CommanderID: client.CommanderID, TaskID: claim.task.TaskID})
			if err != nil {
				return err
			}
			allowed, err := newServerTaskAllowed(ctx, tx.Queries, client.CommanderID, claim.task.TaskID, time.Unix(int64(now), 0))
			if err != nil {
				return err
			}
			dailyHeld, err := randomDailyTaskAllowed(ctx, tx.Queries, client.CommanderID, claim.task.TaskID, time.Unix(int64(now), 0))
			if err != nil {
				return err
			}
			poolHeld, err := taskPoolTaskAllowed(ctx, tx.Queries, client.CommanderID, claim.task.TaskID, time.Unix(int64(now), 0))
			if err != nil {
				return err
			}
			voteHeld, err := voteTaskAllowed(ctx, tx.Queries, client.CommanderID, claim.task.TaskID, time.Unix(int64(now), 0))
			if err != nil {
				return err
			}
			scheduled, err := scheduledClaimAllowed(ctx, tx.Queries, client.CommanderID, claim.task.TaskID, time.Now())
			if err != nil {
				return err
			}
			allowed = allowed && dailyHeld && poolHeld && voteHeld && scheduled
			// a full vote stage's ticket task: claimed without its tickets (补丁 117)
			voteFull, err := voteTaskFull(ctx, tx.Queries, client.CommanderID, claim.task.TaskID, time.Unix(int64(now), 0))
			if err != nil {
				return err
			}
			if !allowed || current.SubmitTime != 0 || current.AcceptTime != claim.task.AcceptTime ||
				((isNewServerTask(claim.task.TaskID) || blackSunTask(claim.task.TaskID) || winterTaskPage(claim.task.TaskID) != 0) && current.Progress < claim.config.TargetNum) {
				return errRefused
			}
			if manualStateTask(claim.config) {
				value, err := manualStateProgress(ctx, tx.Queries, client.CommanderID, claim.config)
				if err != nil {
					return err
				}
				if value < claim.config.TargetNum {
					return errRefused
				}
				if value != current.Progress {
					if err := tx.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: client.CommanderID, TaskID: claim.task.TaskID, Progress: value}); err != nil {
						return err
					}
				}
			}
			if manualShipLevelTask(claim.config) {
				progress, err := manualShipLevelProgress(ctx, tx.Queries, client.CommanderID, claim.config)
				if err != nil {
					return err
				}
				if progress < claim.config.TargetNum {
					return errRefused
				}
				if current.Progress != progress {
					if err := tx.SetTaskProgress(ctx, db.SetTaskProgressParams{
						CommanderID: client.CommanderID, TaskID: claim.task.TaskID, Progress: progress,
					}); err != nil {
						return err
					}
				}
			}
			updated, err := tx.SubmitTask(ctx, db.SubmitTaskParams{SubmitTime: now, CommanderID: client.CommanderID, TaskID: claim.task.TaskID})
			if err != nil {
				return err
			}
			if updated != 1 {
				return errRefused
			}
			if blueprintOfTask[claim.task.TaskID] != 0 {
				tx.event(TaskEvent{SubType: 99, Count: 1})
			}
			if isNewServerTask(claim.task.TaskID) {
				current.SubmitTime = now
				if err := tx.ArchiveNewServerClaim(ctx, current); err != nil {
					return err
				}
			}
			if err := tx.refluxTaskClaimed(claim.task.TaskID); err != nil {
				return err
			}
			if cost := taskGiveCost(claim.config); cost != nil {
				if err := tx.payDrops([][]uint32{cost}); err != nil {
					return err
				}
			}
			drops := configDrops(claim.drops)
			if page := winterTaskPage(claim.task.TaskID); page != 0 || blackSunTask(claim.task.TaskID) {
				drops, err = winterTaskDrops(claim.task.TaskID, claim.drops, time.Now())
				if err != nil {
					return err
				}
				updateReturn = updateReturn || page == winterReturnPage
			}
			if voteFull {
				drops = withoutVoteTickets(drops)
			}
			guildDrops, notices, err := game.guildTaskClaimed(tx, claim.task.TaskID, claim.config)
			if err != nil {
				return err
			}
			drops, guildNotices = append(drops, guildDrops...), append(guildNotices, notices)
			drops, err = tx.grantPackRewards(drops)
			if err != nil {
				return err
			}
			awards = append(awards, drops...)
			handbookEvents, err := handbookTaskClaimed(ctx, tx.Queries, client.CommanderID, claim.task.TaskID)
			if err != nil {
				return err
			}
			tx.event(handbookEvents...)
			nextIDs = append(nextIDs, claim.config.next...)
		}
		if updateReturn {
			changed, err := syncWinterReturn(ctx, tx.Queries, client.CommanderID, time.Now())
			if err != nil {
				return err
			}
			if changed != nil {
				tx.push(changed)
			}
		}
		tx.afterEvents(func() (err error) {
			next, err = acceptTasks(ctx, tx.Queries, client.CommanderID, nextIDs, now)
			return err
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, notices := range guildNotices {
		game.tellGuildNotices(client, notices)
	}
	if next != nil {
		if err := client.Push(next); err != nil {
			return nil, err
		}
	}
	return awards, nil
}

// handleClientTaskEvent takes progress the client counts itself
// (MiniGameTaskProgressUpdateCommand: event_type is the task's sub_type, e.g.
// 2020 "visit the events page"), pushes it and replies.
func (game *Game) handleClientTaskEvent(client *connection.Client, req *protobuf.CS_20016) error {
	if !clientTaskSubType(req.GetEventType()) || req.GetEventCount() == 0 {
		return client.Send(&protobuf.SC_20017{Result: result(errRefused)})
	}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: req.GetEventType(), Target: req.GetEventTarget(), Count: req.GetEventCount()})
		return nil
	})
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_20017{Result: result(nil)})
}

// handleSubmitActivityTasks claims finished activity tasks
// (SubmitActiveTaskCommand, the client also sends it by itself for
// auto_commit ones): the progress the rewards cause, then the claimed tasks'
// removal (SC_20204), then the rewards.
func (game *Game) handleSubmitActivityTasks(client *connection.Client, req *protobuf.CS_20205) error {
	ctx := context.Background()
	// an avatar frame's tasks have local ids (avatarframe.go)
	if handled, err := game.submitAvatarFrameTasks(client, req); handled {
		return err
	}
	if len(req.GetTaskIds()) == 0 {
		return client.Send(&protobuf.SC_20206{Result: result(errRefused)})
	}
	reply := &protobuf.SC_20206{Result: result(nil)}
	var removed *protobuf.ACT_TASK_LIST
	var unmatched bool
	err := game.tx(ctx, client, func(tx *Tx) error {
		activities, err := game.activityTaskLists(ctx, tx.Queries, client.CommanderID, time.Now())
		if err != nil {
			return err
		}
		var claimed []activityTask
		for _, activity := range activities {
			if activity.id != req.GetActId() {
				continue
			}
			for _, task := range activity.tasks {
				if slices.Contains(req.GetTaskIds(), task.taskID) {
					claimed = append(claimed, task)
				}
			}
		}
		if len(claimed) != len(req.GetTaskIds()) {
			unmatched = true
			return errRefused
		}
		for _, task := range claimed {
			if config, ok := taskConfigs[task.taskID]; !ok || task.finished || task.progress < config.TargetNum {
				return errRefused
			}
		}
		reply.AwardList, removed, err = tx.finishActivityTasks(req.GetActId(), claimed)
		return err
	})
	if unmatched {
		logger.WithFields(
			"ActivityTasks",
			logger.FieldValue("act", req.GetActId()),
			logger.FieldValue("tasks", req.GetTaskIds()),
			logger.FieldValue("open", openActivityIDs(time.Now())),
		).Warn("submitted tasks match no open task activity")
		// the island's development season lists its own tasks and the client
		// submits them the same way (island_season.task_list, island_task)
		if handled, err := game.claimIslandSeasonTasks(client, req); handled {
			return err
		}
		return client.Send(&protobuf.SC_20206{Result: result(errRefused)})
	}
	if refused(err) {
		return client.Send(&protobuf.SC_20206{Result: result(err)})
	}
	if err != nil {
		return err
	}
	if err := client.Push(&protobuf.SC_20204{Info: []*protobuf.ACT_TASK_LIST{removed}}); err != nil {
		return err
	}
	return client.Send(reply)
}

// finishActivityTasks claims an activity's tasks: they are stored finished
// and their drops given. It returns the drops and the tasks as SC_20204
// lists them.
func (tx *Tx) finishActivityTasks(actID uint32, tasks []activityTask) ([]*protobuf.DROPINFO, *protobuf.ACT_TASK_LIST, error) {
	var drops []*protobuf.DROPINFO
	removed := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(actID)}
	// The voucher path also uses this function, with its initial lookup
	// outside the transaction. Check the finish records under the write lock.
	finished := map[uint32]bool{}
	rows, err := tx.ListActivityTasks(tx.ctx, tx.commanderID)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if row.ActID == actID && row.Finished {
			finished[row.TaskID] = true
		}
	}
	before := map[uint32]uint32{}
	activity := activitySnapshot().configs[actID]
	// the tasks counting other tasks done (sub_type 90): the cruise pass's weeks,
	// the clue map's chains (补丁 54)
	for _, id := range activityTaskIDs(activity, time.Now()) {
		if config := taskConfigs[id]; config.SubType == taskSubCruiseWeek && !finished[id] {
			before[id] = cruiseWeekTaskProgress(config, func(id uint32) bool { return finished[id] })
		}
	}
	for _, task := range tasks {
		if finished[task.taskID] {
			return nil, nil, errRefused
		}
		if actID == blackSunStoryPage || task.taskID == blackSunStoryTask {
			now := time.Now()
			if actID != blackSunStoryPage || task.taskID != blackSunStoryTask || !blackSunStoryPaired(activitySnapshot(), now) {
				return nil, nil, errRefused
			}
			paid, err := winterTaskSubmitted(tx.ctx, tx.Queries, tx.commanderID, blackSunStoryTask)
			if err != nil {
				return nil, nil, err
			}
			allowed, err := blackSunScheduleAllows(tx.ctx, tx.Queries, tx.commanderID, blackSunStoryTask, now)
			if err != nil {
				return nil, nil, err
			}
			if paid || !allowed {
				return nil, nil, errRefused
			}
		}
		finished[task.taskID] = true
		if err := tx.spendMaterial(taskConfigs[task.taskID]); err != nil {
			return nil, nil, err
		}
		// 补丁 94: a repeatable task (Task:isCircle) goes back to 0 instead of being finished
		if activityTaskCircle(taskConfigs[task.taskID]) {
			if err := tx.SetActivityTaskProgress(tx.ctx, db.SetActivityTaskProgressParams{CommanderID: tx.commanderID, ActID: actID, TaskID: task.taskID, Progress: 0}); err != nil {
				return nil, nil, err
			}
		} else if err := tx.FinishActivityTask(tx.ctx, db.FinishActivityTaskParams{CommanderID: tx.commanderID, ActID: actID, TaskID: task.taskID, Progress: task.progress}); err != nil {
			return nil, nil, err
		}
		awards := configDrops(taskConfigs[task.taskID].awards)
		// 补丁 94: a wharf fleet's task brings its activity_holiday_trans award
		awards = append(awards, configDrops(holidayTransByTask[task.taskID])...)
		if activity.Type == activityTypePtHei5 {
			err = tx.grantWinterTask(activity, awards)
		} else {
			awards, err = tx.grantPackRewards(awards)
		}
		if err != nil {
			return nil, nil, err
		}
		drops = append(drops, awards...)
		removed.Tasks = append(removed.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.taskID), Progress: proto.Uint32(task.progress)})
	}
	progress := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(actID)}
	for _, id := range slices.Sorted(maps.Keys(before)) {
		value := cruiseWeekTaskProgress(taskConfigs[id], func(id uint32) bool { return finished[id] })
		if value != before[id] && !finished[id] {
			progress.Tasks = append(progress.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(id), Progress: proto.Uint32(value)})
		}
	}
	if len(progress.Tasks) != 0 {
		tx.push(&protobuf.SC_20202{Info: []*protobuf.ACT_TASK_LIST{progress}})
	}
	return drops, removed, nil
}

// openActivityTask is one of the commander's tasks of an activity running
// at now, false when the activity isn't running or hasn't the task.
func (game *Game) openActivityTask(ctx context.Context, commanderID, actID, taskID uint32, now time.Time) (activityTask, bool, error) {
	activities, err := game.activityTaskLists(ctx, game.DB.Queries, commanderID, now)
	if err != nil {
		return activityTask{}, false, err
	}
	for _, activity := range activities {
		if activity.id != actID {
			continue
		}
		for _, task := range activity.tasks {
			if task.taskID == taskID {
				return task, true, nil
			}
		}
	}
	return activityTask{}, false, nil
}
