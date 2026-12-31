package game

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 17 (2026-12-07): ACTIVITY_TYPE_MANUAL_SIGN (109), the black
// friday style 3-day sign-in (ManualSignActivity, ActivityManualSignCommand,
// ManualSignDoneCommand; activity_event_sign[activity id].drop_display).
//
// Client, static:
//   data1_list the day indexes signed (Activity:getDayIndex = days since the
//     activity's start + 1; a "stop" activity starts with its Capsule Rerun
//     period, ActivityRemasterProxy), data1 their count;
//   data2_list the drop indexes taken, data2 their count;
//   CS_11202 cmd 1 (OP_SIGN): today's index goes into data1_list;
//   CS_11202 cmd 2 (OP_GET_AWARD): arg_list is GetCanGetAwardIndexList: as many
//     drops as there are signed days not yet taken, counted on from the last
//     one taken, at most the table's length; the reply carries them.
// data2_list is kept in str_data1 (no column for it), as the puzzle's lists.

const activityTypeManualSign = 109

type manualSignRow struct {
	DropDisplay [][]uint32 `json:"drop_display"`
}

var (
	manualSignRows map[uint32]manualSignRow
	manualSignOn   bool
)

func loadManualSignData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_event_sign", &manualSignRows))
	manualSignOn = on && err == nil
	return err
}

// manualSignOf is the sign-in row of an activity this implements.
func manualSignOf(config activityConfig) (manualSignRow, bool) {
	if !manualSignOn || config.Type != activityTypeManualSign {
		return manualSignRow{}, false
	}
	row, ok := manualSignRows[config.ID]
	if !ok || len(row.DropDisplay) == 0 {
		return manualSignRow{}, false
	}
	for _, drop := range row.DropDisplay {
		if len(drop) != 3 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0 {
			return manualSignRow{}, false
		}
	}
	return row, true
}

type manualSignTaken struct {
	Taken []uint32 `json:"c,omitempty"`
}

func manualSignTakenOf(state db.CommanderActivity) manualSignTaken {
	var taken manualSignTaken
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &taken)
	}
	slices.Sort(taken.Taken)
	return taken
}

// manualSignInfo shows the drops taken on the wire (data2_list and data2).
func manualSignInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if _, ok := manualSignOf(config); !ok {
		return
	}
	taken := manualSignTakenOf(state)
	info.StrData1 = nil
	info.Data2List = taken.Taken
	count := uint32(len(taken.Taken))
	info.Data2 = &count
}

// manualSignStart is when the activity started for the commander: its own
// window, or the period of the commander's latest Capsule Rerun.
func manualSignStart(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig, now time.Time) (time.Time, error) {
	if config.Time.Open(now) && !config.Time.Start.IsZero() {
		return config.Time.Start, nil
	}
	reruns, err := queries.ListRemasters(ctx, commanderID)
	if err != nil || len(reruns) == 0 {
		return time.Time{}, err
	}
	return activitySnapshot().rerunTimers[reruns[len(reruns)-1].TimerID].Timer.Start, nil
}

// activityDayIndex is Activity:getDayIndex: the days since the activity's
// start, counting its first day as 1. An activity with no start is read from
// today by the client (getStartTimeTable), so that is day 1.
func activityDayIndex(start, now time.Time) uint32 {
	if start.IsZero() {
		return 1
	}
	days := int(startOfDay(now).Sub(startOfDay(start)).Hours()+0.5) / 24
	if days < 0 {
		return 0
	}
	return uint32(days) + 1
}

// manualSignOperation answers CS_11202 of a manual sign-in activity.
func (game *Game) manualSignOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	row, ok := manualSignOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok {
		ctx := context.Background()
		now := time.Now()
		err = game.tx(ctx, client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			taken := manualSignTakenOf(state)
			switch req.GetCmd() {
			case 1: // sign today
				start, err := manualSignStart(tx.ctx, tx.Queries, tx.commanderID, config, now)
				if err != nil {
					return err
				}
				index := activityDayIndex(start, now)
				if index == 0 || int(index) > len(row.DropDisplay) || slices.Contains(state.Data1List, index) {
					return errRefused
				}
				state.Data1List = append(state.Data1List, index)
				state.Data1 = uint32(len(state.Data1List))
			case 2: // take the drops of the days signed
				pending := len(state.Data1List) - len(taken.Taken)
				if pending <= 0 {
					return errRefused
				}
				last := uint32(0)
				if len(taken.Taken) > 0 {
					last = taken.Taken[len(taken.Taken)-1]
				}
				var want []uint32
				for index := last + 1; index <= last+uint32(pending) && int(index) <= len(row.DropDisplay); index++ {
					want = append(want, index)
				}
				if len(want) == 0 || !slices.Equal(want, req.GetArgList()) {
					return errRefused
				}
				for _, index := range want {
					drop := row.DropDisplay[index-1]
					reply.AwardList = append(reply.AwardList, dropInfo(drop[0], drop[1], drop[2]))
				}
				reply.AwardList, err = tx.grantPackRewards(reply.AwardList)
				if err != nil {
					return err
				}
				taken.Taken = append(taken.Taken, want...)
				raw, _ := json.Marshal(taken)
				state.StrData1 = string(raw)
			default:
				return errRefused
			}
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		})
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
