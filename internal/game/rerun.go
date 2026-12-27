package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Capsule Reruns (ActivityRemasterProxy, ActivityRemasterScene opened from
// the main screen's rerun button, MainActRemasterBtn): during an
// activity_re_timer period the commander picks one past event (activity_re)
// and its activities (act_id) run for them alone. Once picked it can't be
// changed for the period and can't be picked again in a later one; the
// is_special row can be picked any number of times, the client offers it
// once every other was (ActivityRemasterScene:InitList). The wiki (Capsule
// Rerun): "The Event runs for the duration of the Capsule Rerun period;
// choosing the Event later in the period will not extend its duration".

// activity_re row: act_time lists [activity, hours, banner] for some of
// act_id; the hours move that activity's end from the period's end (the
// shops and PT activities stay a week longer: 168)
type rerunConfig struct {
	Name      string          `json:"name"`
	ActID     []uint32        `json:"act_id"`
	ActTime   json.RawMessage `json:"act_time"`
	IsSpecial uint32          `json:"is_special"`

	hours map[uint32]int // act_time, by activity
}

// activity_re_timer row: a period the reruns can be picked in
type rerunTimer struct {
	Timer gamedata.Window `json:"timer"`
}

var (
	rerunConfigs map[uint32]rerunConfig
	rerunTimers  map[uint32]rerunTimer
	// reruns is whether the region has Capsule Reruns: KR and TW have neither
	// table nor ActivityRemasterProxy, and no CS_11214 / SC_11213 / SC_11215
	// in their protocol, so their clients are never sent SC_11213 and never
	// send CS_11214 (refused: no rerun configs)
	reruns bool
)

func loadRerunData() error {
	var configs map[uint32]rerunConfig
	var timers map[uint32]rerunTimer
	on, err := gamedata.Feature(
		gamedata.Load("activity_re", &configs),
		gamedata.Load("activity_re_timer", &timers),
	)
	if err != nil {
		return err
	}
	if !on {
		publishRerunTable(nil, nil, false)
		return nil
	}
	publishRerunTable(buildRerunConfigs(configs), timers, true)
	return nil
}

// buildRerunConfigs reads the act_time hours of the activity_re rows just
// read (it owns them).
func buildRerunConfigs(configs map[uint32]rerunConfig) map[uint32]rerunConfig {
	for id, config := range configs {
		var times [][]int
		json.Unmarshal(config.ActTime, &times) // "" for the special one
		config.hours = map[uint32]int{}
		for _, entry := range times {
			if len(entry) >= 2 && entry[0] > 0 {
				config.hours[uint32(entry[0])] = entry[1]
			}
		}
		configs[id] = config
	}
	return configs
}

// openRerunTimer is ActivityRemasterProxy:InActTime: the period running at
// now, 0 when none.
func openRerunTimer(now time.Time) uint32 {
	return activitySnapshot().openRerunTimer(now)
}

// rerunActivityStops are rerun id's activities picked in period timerID and
// when each ends: the period's end, moved by its act_time hours.
func rerunActivityStops(id, timerID uint32) map[uint32]time.Time {
	return activitySnapshot().rerunActivityStops(id, timerID)
}

// rerunState is SC_11213: the commander's latest pick and its period, and
// every event picked so far (the client marks them finished, which is what
// keeps them from being picked again).
func rerunState(ctx context.Context, queries *db.Queries, commanderID uint32) (*protobuf.SC_11213, error) {
	rows, err := queries.ListRemasters(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	msg := &protobuf.SC_11213{ActivityReTimerId: proto.Uint32(0), ActivityReId: proto.Uint32(0)}
	for _, row := range rows {
		msg.ActivityReTimerId, msg.ActivityReId = proto.Uint32(row.TimerID), proto.Uint32(row.RemasterID)
		msg.FinishReId = append(msg.FinishReId, row.RemasterID)
	}
	return msg, nil
}

// handleRerunActivate answers ActiveActReamsterCommand (CS_11214) with the
// checks the client makes before sending it: a period is open
// (InActTime), the commander hasn't picked an event in it yet
// (IsActivating) and this one was never picked unless it is the special one
// (CanActiveRemaster, act_remaster_active_erro). The event's activities
// start for the commander, pushed (SC_11201) ahead of the reply: the client
// goes back to the main screen, whose banners and buttons read them.
func (game *Game) handleRerunActivate(client *connection.Client, req *protobuf.CS_11214) error {
	ctx := context.Background()
	now := time.Now()
	id := req.GetActivityReId()
	// one snapshot for the whole pick: the package, its period and the
	// activities it starts come from the same load
	data := activitySnapshot()
	config, ok := data.rerunConfigs[id]
	timerID := data.openRerunTimer(now)
	if !ok || timerID == 0 {
		return client.Send(&protobuf.SC_11215{Result: result(errRefused)})
	}
	err := game.tx(ctx, client, func(tx *Tx) error {
		rows, err := tx.ListRemasters(ctx, client.CommanderID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.TimerID == timerID || (row.RemasterID == id && config.IsSpecial != 1) {
				return errRefused
			}
		}
		if err := tx.ActivateRemaster(ctx, db.ActivateRemasterParams{CommanderID: client.CommanderID, RemasterID: id, TimerID: timerID, ActivatedAt: now.Unix()}); err != nil {
			return err
		}
		fleets, err := activityFleets(ctx, tx.Queries, client.CommanderID)
		if err != nil {
			return err
		}
		start := data.rerunTimers[timerID].Timer.Start
		stops := data.rerunActivityStops(id, timerID)
		for _, act := range config.ActID {
			activity, ok := data.configs[act]
			if !ok || !stops[act].After(now) {
				continue
			}
			// a rerun starts over: Activity:getStartTime is the period's
			// start for these "stop" activities
			state := newActivityStateAt(activity, start)
			state.CommanderID = client.CommanderID
			if activity.Type == activityTypeTaskList {
				// The rerun restarts its clock, but the commander can still
				// hold tasks. Use them to select the day saved and pushed.
				days := taskListDays(activity)
				open := taskListOpenDays(len(days), state.Data1, now)
				if state.Data3, err = taskListDisplayDay(ctx, tx.Queries, client.CommanderID, days, open); err != nil {
					return err
				}
			}
			if pt, ok := ptMark2Config(activity); ok {
				// Selecting a rerun must keep the PT and claims of an
				// activity that is already open for this commander globally.
				if activity.Time.Open(now) {
					state, err = activityState(ctx, tx.Queries, client.CommanderID, activity)
					if err != nil {
						return err
					}
				}
				held, err := tx.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: client.CommanderID, ItemID: pt.PT})
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				state.Data4 = held
				state.Data1 = max(state.Data1, held)
			}
			if err := tx.SaveActivity(ctx, db.SaveActivityParams(state)); err != nil {
				return err
			}
			// a build ticket activity shows the tickets held (activityList, A3)
			pushed := state
			if amount, ok, err := buildTicketBalance(ctx, tx.Queries, client.CommanderID, activity); err != nil {
				return err
			} else if ok {
				pushed.Data1 = amount
			}
			if data1, data2, ok, err := graftingProjection(ctx, tx.Queries, client.CommanderID, activity); err != nil {
				return err
			} else if ok {
				pushed.Data1, pushed.Data2 = data1, data2
			}
			tx.push(&protobuf.SC_11201{ActivityInfo: activityInfo(activity, pushed, uint32(stops[act].Unix()), fleets[act])})
			// an avatar frame's tasks come after the activity itself (avatarframe.go)
			if list, err := avatarFrameNewTasks(ctx, tx.Queries, client.CommanderID, activity); err != nil {
				return err
			} else if list != nil {
				tx.push(&protobuf.SC_20203{Info: []*protobuf.ACT_TASK_LIST{list}})
			}
			// a task pool's tasks come with the activity (taskpool.go)
			if activity.Type == activityTypeTaskPool {
				if added, err := acceptTaskPool(ctx, tx.Queries, client.CommanderID, taskPoolTasks(activity), uint32(now.Unix())); err != nil {
					return err
				} else if added != nil {
					tx.push(added)
				}
			}
		}
		return nil
	})
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_11215{Result: result(err)})
}
