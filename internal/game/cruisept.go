package game

import (
	"context"
	"math"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 7032 is the existing CN pass with balances saved before data1 was written.
// New pass ids have their own balance in commander_activities.data1.
const legacyCruiseActivityID = 7032

const taskSubCruiseWeek = 90 // complete the tasks listed in target_id

func cruiseWeekTaskProgress(task taskConfig, finished func(uint32) bool) uint32 {
	var progress uint32
	for _, id := range task.target.ids {
		if finished(id) {
			progress++
		}
	}
	return progress
}

func cruiseScheduleStart(config activityConfig) time.Time {
	if config.Time.Start.IsZero() && config.ID == legacyCruiseActivityID {
		// The CN server config forces 7032 open. Keep the client's Dec 1
		// start for its weekly task unlocks (activity_template[7032].time).
		return time.Date(2026, time.December, 1, 0, 0, 0, 0, gamedata.Zone())
	}
	return config.Time.Start
}

func currentCruiseID(now time.Time) uint32 {
	var id uint32
	for _, config := range activitySnapshot().taskActivities {
		if config.Type == activityTypeCruise && config.Time.Open(now) {
			id = max(id, config.ID)
		}
	}
	return id
}

func cruiseActivityPT(ctx context.Context, q *db.Queries, commanderID uint32, state db.CommanderActivity) (uint32, error) {
	if state.ActivityID == legacyCruiseActivityID {
		return taskCounter(ctx, q, commanderID, TaskSubCruisePt, 0)
	}
	return state.Data1, nil
}

func (tx *Tx) addCruisePT(count uint32) error {
	id := currentCruiseID(time.Now())
	if id == 0 {
		return nil // virtual_type 26 expires with its active pass
	}
	config, ok := activitySnapshot().configs[id]
	if !ok {
		return nil // reloaded without it between the two reads
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	total, err := tx.cruisePt()
	if err != nil {
		return err
	}
	if total > math.MaxUint32-count {
		return errRefused
	}
	state.Data1 = total + count
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return err
	}
	tx.event(TaskEvent{SubType: TaskSubCruisePt, Count: state.Data1})
	return nil
}
