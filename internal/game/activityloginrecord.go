package game

import (
	"maps"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 40 (2026-12-07, 下一窗): ACTIVITY_TYPE_LOGIN_RECORD (141, 998001), the
// month sign-in page's running count of sign-ins.
//
// Client, static (ActivityOperationCommand, MonthSignPage:UpdateLoginInfo):
//   the activity has no request or page of its own. When a month sign-in
//   succeeds (CS_11202 cmd 1 of a type 8 activity) the client, if a login
//   record is running, does data1 + 1, data2 + 1, data3 = max(data3, data2)
//   on it and shows data1 on the sign-in page ("count/day", the window's
//   dates beside it) and the milestone days (MONTH_SIGN_SP_DAYS) when data1
//   reaches them. The client keeps them in memory; the server stores the same
//   so they come back at the next login (nothing here resets data2: the
//   client does not).

const activityTypeLoginRecord = 141

// recordLoginRecord counts a month sign-in on the running login record
// activities, as the client does.
func (tx *Tx) recordLoginRecord(now time.Time) error {
	own, err := commanderActivities(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return err
	}
	configs := activitySnapshot().configs
	for _, id := range slices.Sorted(maps.Keys(configs)) {
		config := configs[id]
		if config.Type != activityTypeLoginRecord {
			continue
		}
		if _, open := openActivity(id, now); !open {
			if _, mine := own[id]; !mine {
				continue
			}
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		state.Data1++
		state.Data2++
		state.Data3 = max(state.Data3, state.Data2)
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
	}
	return nil
}
