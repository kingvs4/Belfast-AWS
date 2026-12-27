package game

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 89 (2026-12-11, D142 队列第 2 项): ACTIVITY_TYPE_TURNTABLE (61), 5096
// (SenrankaguraTaskPage). Its row is activity_event_turning[config_id]:
// total_num draws, task_table[index] the tasks of each index.
//
// Client (static, SenrankaguraTaskPage / ActivityOperationCommand):
//   - data1 is the start (getCurDayCount = DiffDay(data1, now) + 1), data2 > 0
//     the final award taken, data3 the draws done (getStep), data4 the index
//     drawn whose tasks are on (0: none), data1_list[position] the index drawn
//     at that position (the page compares every slot with 0, so it must hold
//     total_num entries).
//   - a position is clicked when data3 < the day count and < total_num and
//     data4 = 0: CS_11202 cmd 1 arg1 = the position; the reply's number[1] is
//     the index: the client sets data3 + 1, data4 = it, data1_list[arg1] = it.
//   - once every task of data4's list is submitted: cmd 2, the client sets
//     data4 = 0.
//   - data3 = total_num and no list on: cmd 1 without arg1, the client sets
//     data2 = 1, data3 + 1 (the final award).
//
// Server choices (推断, notes\自拟数值登记.md): the index is drawn among those
// not drawn yet, each as likely; the final award gives nothing, as no table
// says what it is (the page only shows a lock / got image): 待用户查 (D142).

const activityTypeTurntable = 61

type turningConfig struct {
	TotalNum  uint32     `json:"total_num"`
	TaskTable [][]uint32 `json:"task_table"`
}

var (
	turningOnce    sync.Once
	turningConfigs map[uint32]turningConfig
	turningErr     error
	// turntablePick draws one of n indexes left; tests replace it
	turntablePick = func(n int) int { return rand.IntN(n) }
)

// turningOf is a type 61 activity's activity_event_turning row, false when it
// isn't one or the row can't be served.
func turningOf(config activityConfig) (turningConfig, bool) {
	if config.Type != activityTypeTurntable {
		return turningConfig{}, false
	}
	turningOnce.Do(func() { turningErr = gamedata.Load("activity_event_turning", &turningConfigs)() })
	if turningErr != nil {
		return turningConfig{}, false
	}
	tc, ok := turningConfigs[config.ConfigID]
	if !ok || tc.TotalNum == 0 || uint32(len(tc.TaskTable)) < tc.TotalNum {
		return turningConfig{}, false
	}
	for _, tasks := range tc.TaskTable[:tc.TotalNum] {
		if len(tasks) == 0 {
			return turningConfig{}, false
		}
	}
	return tc, true
}

// turntableList is data1_list with one entry per position.
func turntableList(state db.CommanderActivity, tc turningConfig) []uint32 {
	list := make([]uint32, tc.TotalNum)
	copy(list, state.Data1List)
	return list
}

// turntableDays is the client's day count (DiffDay(data1, now) + 1); data1 = 0
// makes it huge on the client, so every draw is open.
func turntableDays(tc turningConfig, data1 uint32, now time.Time) uint32 {
	if data1 == 0 {
		return tc.TotalNum
	}
	return activityDayIndex(time.Unix(int64(data1), 0), now)
}

// turntableInfo sends data1_list with all its positions.
func turntableInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if tc, ok := turningOf(config); ok {
		info.Data1List = turntableList(state, tc)
	}
}

// turntableOperation answers CS_11202 of a type 61 activity.
func (game *Game) turntableOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	index, err := game.turntableApply(client, config, req, time.Now())
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	reply := &protobuf.SC_11203{Result: result(nil)}
	if index != 0 {
		reply.Number = []uint32{index}
	}
	return client.Send(reply)
}

// turntableApply is turntableOperation without the reply: the index drawn (0
// for cmd 2 and the final award) and nil, errRefused or a failure.
func (game *Game) turntableApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) (uint32, error) {
	tc, ok := turningOf(config)
	if !ok || (req.GetCmd() != 1 && req.GetCmd() != 2) {
		return 0, errRefused
	}
	var index uint32
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		if state.Data2 != 0 {
			return errRefused
		}
		list := turntableList(state, tc)
		switch {
		case req.GetCmd() == 2: // the drawn index's tasks are all submitted
			if state.Data4 == 0 || state.Data4 > tc.TotalNum {
				return errRefused
			}
			for _, id := range tc.TaskTable[state.Data4-1] {
				task, err := tx.GetTask(tx.ctx, db.GetTaskParams{CommanderID: tx.commanderID, TaskID: id})
				if errors.Is(err, sql.ErrNoRows) {
					return errRefused
				}
				if err != nil {
					return err
				}
				if task.SubmitTime == 0 {
					return errRefused
				}
			}
			state.Data4 = 0
		case req.GetArg1() == 0: // the final award: nothing is known to give
			if state.Data3 != tc.TotalNum || state.Data4 != 0 {
				return errRefused
			}
			state.Data2 = 1
			state.Data3++
		default: // a position is drawn
			pos := req.GetArg1()
			if pos > tc.TotalNum || list[pos-1] != 0 || state.Data4 != 0 ||
				state.Data3 >= tc.TotalNum || state.Data3 >= turntableDays(tc, state.Data1, now) {
				return errRefused
			}
			var left []uint32
			for i := uint32(1); i <= tc.TotalNum; i++ {
				if !slices.Contains(list, i) {
					left = append(left, i)
				}
			}
			if len(left) == 0 {
				return errRefused
			}
			index = left[turntablePick(len(left))]
			list[pos-1] = index
			state.Data3++
			state.Data4 = index
			added, err := acceptTasks(tx.ctx, tx.Queries, tx.commanderID, tc.TaskTable[index-1], uint32(now.Unix()))
			if err != nil {
				return err
			}
			if added != nil {
				tx.push(added)
			}
		}
		state.Data1List = list
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
	if err != nil {
		return 0, err
	}
	return index, nil
}
