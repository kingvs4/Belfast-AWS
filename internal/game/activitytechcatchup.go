package game

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 42 (2026-12-08, 下一窗): ACTIVITY_TYPE_FRESH_TEC_CATCHUP (71, 632 "新手科研追赶",
// always open), the research catch-up phases shown in the Training Camp.
//
// Client, static (TrainingCampScene.initTecPanel / updateTecPanel /
// updateTechToggleState / setTechPhrase, ActivityOperationCommand,
// TechnologyConst.isTecActOn; gametip tec_catchup_1..7, tec_notice,
// tec_notice_not_open_tip):
//   config_data = {chapter that has to be cleared, (unused here), phases},
//   phases[i] = {{the phase's tasks}, the phase's final task} (7 phases of 19
//   tasks each, normal tasks of type 26 that the task system already counts and
//   pays: the activity only hands them out);
//   data1 = the running phase (0: none picked yet, "ready"), data2 = 1 once
//   phase 1 was started with cmd 3, data1_list = the phases left before the
//   running one (the client also puts the 0 of "ready" in its own copy; the
//   server leaves it out: the "all phases done" check of isTecActOn,
//   #data1_list + data2 + 1 == #phases + 1, only holds without it);
//   the commander picks a phase when none runs or the running one's final task
//   is received ("定向追赶": any of the phases, not only the next);
//   CS_11202 cmd 1 arg1 = n: pick phase n (the old data1 goes to data1_list,
//   data1 = n); the first pick of phase 1 leaves data2 at 0 (the page then
//   shows "phase 0" and its start button);
//   CS_11202 cmd 3: start phase 1 (data1 = 1, data2 = 1);
//   CS_11202 cmd 2: sent by the client whenever every task of the phase it
//   shows is received, so the final task shows (it stays locked while the task
//   is missing from TaskProxy). Always result 0 (the client tips an error on
//   anything else, and it also sends it for a phase that is not the running
//   one): the final task of the running phase is given when its tasks are all
//   received, else nothing happens.
// The client changes the activity itself on result 0 (cmd 1 and 3) and gets the
// tasks as SC_20003 pushes; the server does the same: the phase's tasks, and
// the final one on cmd 2.

const activityTypeFreshTecCatchup = 71

type techPhase struct {
	tasks []uint32
	final uint32
}

// techPhasesOf reads config_data[2] of a type 71 activity.
func techPhasesOf(config activityConfig) ([]techPhase, bool) {
	if config.Type != activityTypeFreshTecCatchup {
		return nil, false
	}
	var data []json.RawMessage
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) < 3 {
		return nil, false
	}
	var raw [][]json.RawMessage
	if json.Unmarshal(data[2], &raw) != nil || len(raw) == 0 {
		return nil, false
	}
	var phases []techPhase
	for _, entry := range raw {
		var final uint32
		if len(entry) != 2 || json.Unmarshal(entry[1], &final) != nil || final == 0 {
			return nil, false
		}
		tasks := gamedata.IDs(entry[0])
		if len(tasks) == 0 {
			return nil, false
		}
		for _, id := range append([]uint32{final}, tasks...) {
			if _, ok := taskConfigs[id]; !ok {
				return nil, false
			}
		}
		phases = append(phases, techPhase{tasks: tasks, final: final})
	}
	return phases, true
}

// techTaskDone is whether the commander has received (submitted) the task.
func (tx *Tx) techTaskDone(id uint32) (bool, error) {
	task, err := tx.GetTask(tx.ctx, db.GetTaskParams{CommanderID: tx.commanderID, TaskID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return task.SubmitTime != 0, err
}

// techCatchupOperation answers CS_11202 of a type 71 activity (cmd 1, 2, 3 as
// above). Anything else, an unknown phase or a phase that can't be picked yet
// gets result 1 and changes nothing.
func (game *Game) techCatchupOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	err := game.techCatchupApply(client, config, req)
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

// techCatchupApply does the operation: a refusal when it can't be done.
func (game *Game) techCatchupApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	phases, ok := techPhasesOf(config)
	if !ok {
		return errRefused
	}
	return game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		now := uint32(time.Now().Unix())
		var hand []uint32 // the tasks to give
		switch req.GetCmd() {
		case 3:
			// start phase 1: from "ready", or from the "phase 0" page of phase 1
			if state.Data1 != 0 && !(state.Data1 == 1 && state.Data2 == 0) {
				return errRefused
			}
			if state.Data1 != 0 && !slices.Contains(state.Data1List, state.Data1) {
				state.Data1List = append(state.Data1List, state.Data1)
			}
			state.Data1, state.Data2 = 1, 1
			hand = phases[0].tasks
		case 1:
			n := req.GetArg1()
			if n < 1 || int(n) > len(phases) || n == state.Data1 || slices.Contains(state.Data1List, n) {
				return errRefused
			}
			if state.Data1 != 0 {
				// the running phase has to be over: its final task received
				if done, err := tx.techTaskDone(phases[state.Data1-1].final); err != nil || !done {
					return cmp.Or(err, errRefused)
				}
				if !slices.Contains(state.Data1List, state.Data1) {
					state.Data1List = append(state.Data1List, state.Data1)
				}
			}
			state.Data1 = n
			hand = phases[n-1].tasks
		case 2:
			// the final task, once every task of the running phase is received
			if state.Data1 < 1 || int(state.Data1) > len(phases) {
				return nil
			}
			phase := phases[state.Data1-1]
			for _, id := range phase.tasks {
				if done, err := tx.techTaskDone(id); err != nil || !done {
					return err
				}
			}
			hand = []uint32{phase.final}
		default:
			return errRefused
		}
		added, err := acceptTasks(tx.ctx, tx.Queries, tx.commanderID, hand, now)
		if err != nil {
			return err
		}
		if added != nil {
			tx.push(added)
		}
		if req.GetCmd() == 2 {
			return nil
		}
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
}
