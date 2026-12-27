package game

import (
	"context"
	"math/rand/v2"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 A2 (2026-12-06): ACTIVITY_TYPE_RANDOM_DAILY_TASK (110), activity
// 1000153 in the Helena rerun package. Static, client-side evidence only (see
// patches/02-*/未验证项.md): the real draw rules are unknown, so every number
// that is not in a client table is registered in notes/自拟数值登记.md.
//
// The client (ActivityRandomDailyTaskCommand, ActivityProxy's day call, the
// zero-hour command) sends CS_11202 cmd 1 whenever activity.data1 is not today
// and only reads the result. The tasks it draws are shown by the activity page
// of 1000156 (its taskConfig group 3, RANDOM_DAILY) from the commander's own
// tasks, so they are plain commander_tasks rows.
const activityTypeRandomDailyTask = 110

// randomDailyPickCount is how many tasks one draw gives. 自拟 (L spec's fixture
// draws one a day; the client page counts whatever it finds).
const randomDailyPickCount = 1

// randomDailyUnprogressable are task sub_types nothing on the server counts yet:
// a draw skips them so nobody gets a task that can never finish. 61 (restock
// food in the dorm; the server only reports 60, food amount, in dorm.go).
var randomDailyUnprogressable = map[uint32]bool{61: true}

// turningRow is an activity_event_turning row: task_table is the groups of
// tasks (here one task each) the activity of that config_id draws from.
type turningRow struct {
	TotalNum  uint32     `json:"total_num"`
	TaskTable [][]uint32 `json:"task_table"`
}

var (
	randomDailyTurning map[uint32]turningRow
	// randomDailyOn is false when the data dir has no activity_event_turning:
	// the activity is then refused instead of the server not starting.
	randomDailyOn bool
	// randomDailyPick chooses which of n candidates is drawn (tests replace it).
	randomDailyPick = func(n int) int { return rand.IntN(n) }
)

func loadRandomDailyData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_event_turning", &randomDailyTurning))
	randomDailyOn = on && err == nil
	return err
}

// randomDailyTaskIDs are every task of config's turning row.
func randomDailyTaskIDs(config activityConfig) []uint32 {
	var ids []uint32
	for _, group := range randomDailyTurning[config.ConfigID].TaskTable {
		for _, id := range group {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// randomDailyCandidates are the tasks a draw of config can give: its tasks
// that exist and that the server can count.
func randomDailyCandidates(config activityConfig) []uint32 {
	var ids []uint32
	for _, id := range randomDailyTaskIDs(config) {
		if task, ok := taskConfigs[id]; ok && !randomDailyUnprogressable[task.SubType] {
			ids = append(ids, id)
		}
	}
	return ids
}

// randomDailyOwners maps a task to the random daily task activities that draw
// it. Empty when the feature's table is absent.
func randomDailyOwners() map[uint32][]activityConfig {
	owners := map[uint32][]activityConfig{}
	if !randomDailyOn {
		return owners
	}
	for _, config := range activitySnapshot().configs {
		if config.Type != activityTypeRandomDailyTask {
			continue
		}
		for _, id := range randomDailyTaskIDs(config) {
			owners[id] = append(owners[id], config)
		}
	}
	return owners
}

// activityRunning tells whether the commander runs activity id now: at its
// activity_template time or in a rerun package they chose.
func activityRunning(ctx context.Context, queries *db.Queries, commanderID, id uint32, now time.Time) (bool, error) {
	if _, open := openActivity(id, now); open {
		return true, nil
	}
	own, err := commanderActivities(ctx, queries, commanderID, now)
	if err != nil {
		return false, err
	}
	_, running := own[id]
	return running, nil
}

// randomDailyTaskHeld tells whether commander may see, progress or claim task
// taskID as a random daily task: a task no random daily activity draws is not
// this feature's business (true); otherwise an owning activity must be running
// for the commander and have drawn this task today. A task left from an
// earlier day, or after the activity ended, gives nothing.
func randomDailyTaskHeld(ctx context.Context, queries *db.Queries, commanderID, taskID uint32, now time.Time, owners map[uint32][]activityConfig) (bool, error) {
	drawn, ok := owners[taskID]
	if !ok {
		return true, nil
	}
	for _, config := range drawn {
		eligible, err := activityRunning(ctx, queries, commanderID, config.ID, now)
		if err != nil {
			return false, err
		}
		if !eligible {
			continue
		}
		state, err := activityState(ctx, queries, commanderID, config)
		if err != nil {
			return false, err
		}
		if state.Data1 != 0 && sameServerDay(time.Unix(int64(state.Data1), 0), now) && slices.Contains(state.Data1List, taskID) {
			return true, nil
		}
	}
	return false, nil
}

// randomDailyTaskAllowed is randomDailyTaskHeld for one task.
func randomDailyTaskAllowed(ctx context.Context, queries *db.Queries, commanderID, taskID uint32, now time.Time) (bool, error) {
	owners := randomDailyOwners()
	if _, ok := owners[taskID]; !ok {
		return true, nil
	}
	return randomDailyTaskHeld(ctx, queries, commanderID, taskID, now, owners)
}

// staleRandomDailyTasks are the tasks of the list the login must not show: random
// daily tasks of a day that is over or of an activity that is not running.
func staleRandomDailyTasks(ctx context.Context, queries *db.Queries, commanderID uint32, ids []uint32, now time.Time) (map[uint32]bool, error) {
	owners := randomDailyOwners()
	stale := map[uint32]bool{}
	if len(owners) == 0 {
		return stale, nil
	}
	for _, id := range ids {
		if _, ok := owners[id]; !ok {
			continue
		}
		held, err := randomDailyTaskHeld(ctx, queries, commanderID, id, now, owners)
		if err != nil {
			return nil, err
		}
		if !held {
			stale[id] = true
		}
	}
	return stale, nil
}

// randomDailyTaskOperation answers CS_11202 for a random daily task activity:
// cmd 1 draws today's task(s) (once per server day).
func (game *Game) randomDailyTaskOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	err := errRefused
	if req.GetCmd() == 1 {
		now := time.Now()
		err = game.tx(ctx, client, func(tx *Tx) error { return tx.drawRandomDailyTasks(config, now) })
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

// drawRandomDailyTasks gives the commander today's task and takes yesterday's
// back. data1 is the draw's server time (the client's same-day check), data1_list
// the drawn task ids. A second request the same day changes nothing. The pushes
// (SC_20004 for the old task, SC_20003 for the new one) go out ahead of the reply.
func (tx *Tx) drawRandomDailyTasks(config activityConfig, now time.Time) error {
	candidates := randomDailyCandidates(config)
	if !randomDailyOn || len(candidates) == 0 {
		return errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	if state.Data1 != 0 && sameServerDay(time.Unix(int64(state.Data1), 0), now) && len(state.Data1List) > 0 {
		return nil
	}
	if len(state.Data1List) > 0 {
		if err := tx.DeleteTasks(tx.ctx, db.DeleteTasksParams{CommanderID: tx.commanderID, TaskIds: state.Data1List}); err != nil {
			return err
		}
		tx.push(&protobuf.SC_20004{IdList: slices.Clone(state.Data1List)})
	}
	pool := slices.Clone(candidates)
	var drawn []uint32
	for range min(randomDailyPickCount, len(pool)) {
		i := randomDailyPick(len(pool))
		drawn = append(drawn, pool[i])
		pool = slices.Delete(pool, i, i+1)
	}
	// a row left under the same id (a claimed task of an earlier draw this
	// state lost track of) must not make the new draw look claimed
	if err := tx.DeleteTasks(tx.ctx, db.DeleteTasksParams{CommanderID: tx.commanderID, TaskIds: drawn}); err != nil {
		return err
	}
	added := &protobuf.SC_20003{}
	for _, id := range drawn {
		// progress starts at 0: a random daily task counts what the commander
		// does today, not what their counters hold (acceptTasks inherits those)
		created, err := tx.CreateTask(tx.ctx, db.CreateTaskParams{CommanderID: tx.commanderID, TaskID: id, Progress: 0, AcceptTime: uint32(now.Unix())})
		if err != nil {
			return err
		}
		if created == 0 {
			return errRefused
		}
		added.Info = append(added.Info, &protobuf.TASK_ADD{
			Id: proto.Uint32(id), Progress: proto.Uint32(0), AcceptTime: proto.Uint32(uint32(now.Unix())), SubmitTime: proto.Uint32(0),
		})
	}
	tx.push(added)
	state.Data1 = uint32(now.Unix())
	state.Data1List = drawn
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}
