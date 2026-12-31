package game

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 67 (2026-12-10): ACTIVITY_TYPE_EVENT_SINGLE (112), the Otherworld map's
// story / battle / commission events (5265 50094 50375 1000112).
//
// Client (SingleEventActivity, SingleEvent, SingleEventTrigger/RefreshCommand,
// OtherworldMapScene, ZeroHourCommand; static): config_data lists the events
// (activity_single_event: type 1 main, type 2 daily commission, pre_event the
// one to finish first). CS_11202
//   cmd 1 arg1 event: the client played the story (or won the battle) itself and
//         now triggers the event: a main one is added to data1_list, a daily one
//         leaves the unfinished list; award_list is shown
//   cmd 2: the day's commissions: the reply's number is their ids; the client
//         makes data2_list (today's) and data3_list (still to do) of it. The
//         client asks when data2_list is empty and at zero hour.
// 补丁 71 (2026-12-10): what an event gives. A commission's story ends with
// "可以获取委托奖励了！" (gamecfg/story/yishijieweituo1-14), and each commission
// has its task: sub_type 418 (finish the event target_id), type 36 (daily),
// target_num 1, in no activity's list (25168-25181 "完成日常委托-修缮城墙"...,
// 王国金币 200 + 冒险经验值 50 each, as resources 625 / 626: taskdata.go). Read,
// not stated: a commission pays its task's awards in award_list (the page shows
// them: OtherworldMapMediator ON_ACHIEVE). A main event pays nothing of its
// own (the page shows nothing when award_list is empty); its rewards are the
// tasks: every event counts for sub_type 418 with its id (25167 "完成「剧情模式」"
// is event 1025, 25164-25166 / 25185 count the commissions), as the type 89 page
// 50372 lists them. 补丁 67's self-made coins (main 100, battle 200,
// commission 150) are gone. The wiki (2024 page) gives the day's commissions
// as 冒险经验值 150 + 王国金币 300: three of 50 exp and 100 coins then; the 2026
// rerun's rows pay 200 coins each, and they are followed.
// The server offers three commissions per day. The wiki milestones of 9, 15
// and 21 tasks over seven days are consistent with this schedule.

const (
	activityTypeEventSingle = 112

	singleEventDaily = 3   // commissions shown a day (自拟)
	singleEventCoin  = 625 // player_resource: the lottery's coins (王国金币)
	singleEventExp   = 626 // player_resource: 冒险经验值

	taskSubSingleEvent = 418 // finish the single event target_id
	taskTypeDaily      = 36
)

type singleEventRow struct {
	ID        uint32 `json:"id"`
	Type      uint32 `json:"type"`
	PreEvent  uint32 `json:"pre_event"`
	StoryType uint32 `json:"story_type"`
}

var (
	singleEvents  map[uint32]singleEventRow
	singleEventOn bool
)

func loadSingleEventData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_single_event", &singleEvents))
	singleEventOn = on && err == nil
	return err
}

// singleEventsOf is the events of a type 112 activity this implements.
func singleEventsOf(config activityConfig) []uint32 {
	if !singleEventOn || config.Type != activityTypeEventSingle {
		return nil
	}
	ids := gamedata.IDs(config.ConfigData)
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		row, ok := singleEvents[id]
		if !ok || (row.Type != 1 && row.Type != 2) || (row.PreEvent != 0 && !slices.Contains(ids, row.PreEvent)) {
			return nil
		}
	}
	return ids
}

// singleEventLists are the day's commissions and the ones done (kept in
// str_data1, which the page doesn't read).
type singleEventLists struct {
	Day   int64    `json:"y,omitempty"` // the server day the commissions are of (its start)
	Daily []uint32 `json:"a,omitempty"`
	Done  []uint32 `json:"d,omitempty"`
}

func singleEventListsOf(state db.CommanderActivity) singleEventLists {
	var lists singleEventLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	return lists
}

func (lists singleEventLists) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(lists)
	state.StrData1 = string(raw)
}

// todays: the commissions of today, none before the first refresh of the day.
func (lists singleEventLists) today(now time.Time) singleEventLists {
	if lists.Day != startOfDay(now).Unix() {
		return singleEventLists{}
	}
	return lists
}

func (lists singleEventLists) unfinished() []uint32 {
	return slices.DeleteFunc(slices.Clone(lists.Daily), func(id uint32) bool { return slices.Contains(lists.Done, id) })
}

// singleEventInfo shows the lists on the wire.
func singleEventInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity, now time.Time) {
	if singleEventsOf(config) == nil {
		return
	}
	lists := singleEventListsOf(state).today(now)
	info.StrData1 = nil
	info.Data2List, info.Data3List = lists.Daily, lists.unfinished()
}

// singleEventReward is what an event gives itself: a commission its task's
// awards (see the note on the file), a main event nothing.
func singleEventReward(row singleEventRow) []*protobuf.DROPINFO {
	if row.Type != 2 {
		return nil
	}
	for _, id := range slices.Sorted(slices.Values(taskIDsBySubType[taskSubSingleEvent])) {
		config := taskConfigs[id]
		if config.Type == taskTypeDaily && config.TargetNum == 1 && slices.Equal(config.target.ids, []uint32{row.ID}) {
			return configDrops(config.awards)
		}
	}
	return nil
}

// singleEventOperation answers CS_11202 of a type 112 activity.
func (game *Game) singleEventOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	events := singleEventsOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if events != nil && (req.GetCmd() == 1 || req.GetCmd() == 2) {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			lists := singleEventListsOf(state)
			if req.GetCmd() == 2 {
				// the day's commissions: drawn once a day, the same ones after
				if today := lists.today(now); today.Day != 0 {
					lists = today
				} else {
					var daily []uint32
					for _, id := range events {
						if singleEvents[id].Type == 2 {
							daily = append(daily, id)
						}
					}
					rand.Shuffle(len(daily), func(i, j int) { daily[i], daily[j] = daily[j], daily[i] })
					daily = daily[:min(len(daily), singleEventDaily)]
					slices.Sort(daily)
					lists = singleEventLists{Day: startOfDay(now).Unix(), Daily: daily}
				}
				reply.Number = lists.unfinished()
				lists.store(&state)
				return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
			}
			event := req.GetArg1()
			row, ok := singleEvents[event]
			if !ok || !slices.Contains(events, event) {
				return errRefused
			}
			if row.Type == 1 {
				if slices.Contains(state.Data1List, event) || (row.PreEvent != 0 && !slices.Contains(state.Data1List, row.PreEvent)) {
					return errRefused
				}
				state.Data1List = append(state.Data1List, event)
			} else {
				today := lists.today(now)
				if !slices.Contains(today.Daily, event) || slices.Contains(today.Done, event) {
					return errRefused
				}
				lists = today
				lists.Done = append(lists.Done, event)
			}
			reply.AwardList = singleEventReward(row)
			tx.event(TaskEvent{SubType: taskSubSingleEvent, Target: event, Count: 1})
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			lists.store(&state)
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
