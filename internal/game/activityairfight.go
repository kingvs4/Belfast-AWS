package game

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 86 (2026-12-11): ACTIVITY_TYPE_AIRFIGHT_BATTLE (75), 5636 (龙之帝国空军):
// config_data = [max progress, per day, per level, [...]], so levels = max /
// per level (5636: 10 / 2 = 5); config_client.stages are the battles, split
// evenly among the levels; config_client.awards[level] is what a level shows.
//
// Client (static):
//   - the battle (SYSTEM_AIRFIGHT 93) never reaches the server:
//     BattleGateAirFight.Entrance sends BEGIN_STAGE_DONE itself, Exit sends
//     FINISH_STAGE_DONE itself.
//   - BattleGateAirFight.Exit: on a score of B or better, if the fights done
//     (sum of kvp list 1) are under min((DiffDay(data1, now) + 1) * per day,
//     max) and the stage's level is under per level and not claimed (kvp list
//     2), it sends CS_11202 cmd 1 arg1 = the level; ActivityOperationCommand
//     then settles the battle locally and adds 1 to kvp list 1[level].
//   - AirForceOfDragonEmperyUI.CheckActivityUpdate: a level at per level and
//     not claimed sends cmd 2 arg1 = the level; the command sets kvp list
//     2[level] = 1. The level's slot shows config_client.awards[level] and
//     masks it once claimed.
//   - Activity.lua reads date1_key_value_list: key → {key: value}.
//
// The award of cmd 2 is config_client.awards[level] (5636: the furniture
// models 30, 19, 22, 21, 20) — the shown drop given (推断); config_data[4]
// (94058...) has no content anywhere. The page's tasks (5635, type 13) are
// served by the task code already (sub_type 1011, 90).

const activityTypeAirFight = 75

type airFightConfig struct {
	max, perDay, perLevel uint32
	awards                [][]uint32
}

func (af airFightConfig) levels() uint32 { return af.max / af.perLevel }

// airFightOf reads a type 75 activity's config, false when it isn't one or
// the row doesn't have that shape.
func airFightOf(config activityConfig) (airFightConfig, bool) {
	var af airFightConfig
	if config.Type != activityTypeAirFight {
		return af, false
	}
	var data []json.RawMessage
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) < 3 {
		return af, false
	}
	for i, dst := range []*uint32{&af.max, &af.perDay, &af.perLevel} {
		if json.Unmarshal(data[i], dst) != nil {
			return af, false
		}
	}
	if af.max == 0 || af.perLevel == 0 || af.perDay == 0 || af.max%af.perLevel != 0 {
		return af, false
	}
	var client struct {
		Awards [][]uint32 `json:"awards"`
	}
	if len(config.ConfigClient) > 0 {
		_ = json.Unmarshal(config.ConfigClient, &client)
	}
	af.awards = client.Awards
	return af, true
}

// airFightLists is kept in str_data1: Progress[level-1] = kvp list 1,
// Claimed = the levels of kvp list 2.
type airFightLists struct {
	Progress []uint32 `json:"p,omitempty"`
	Claimed  []uint32 `json:"c,omitempty"`
}

func airFightListsOf(state db.CommanderActivity, af airFightConfig) airFightLists {
	var lists airFightLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	for uint32(len(lists.Progress)) < af.levels() {
		lists.Progress = append(lists.Progress, 0)
	}
	return lists
}

func (lists airFightLists) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(lists)
	state.StrData1 = string(raw)
}

func (lists airFightLists) claimed(level uint32) bool {
	for _, l := range lists.Claimed {
		if l == level {
			return true
		}
	}
	return false
}

func (lists airFightLists) fights() uint32 {
	var sum uint32
	for _, n := range lists.Progress {
		sum += n
	}
	return sum
}

// airFightCap is the client's min((DiffDay(data1, now) + 1) * per day, max).
// data1 = 0 makes the client's day count huge, so the cap is max.
func airFightCap(af airFightConfig, data1 uint32, now time.Time) uint32 {
	if data1 == 0 {
		return af.max
	}
	return min(activityDayIndex(time.Unix(int64(data1), 0), now)*af.perDay, af.max)
}

// airFightInfo shows the lists on the wire (date1_key_value_list) instead of
// the str_data1 they are kept in.
func airFightInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	af, ok := airFightOf(config)
	if !ok {
		return
	}
	lists := airFightListsOf(state, af)
	progress := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(1)}
	for i, n := range lists.Progress[:af.levels()] {
		progress.ValueList = append(progress.ValueList, &protobuf.KEYVALUE_P11{Key: proto.Uint32(uint32(i) + 1), Value: proto.Uint32(n)})
	}
	claimed := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(2)}
	for _, level := range lists.Claimed {
		claimed.ValueList = append(claimed.ValueList, &protobuf.KEYVALUE_P11{Key: proto.Uint32(level), Value: proto.Uint32(1)})
	}
	info.StrData1 = nil
	info.Date1KeyValueList = []*protobuf.KEYVALUELIST_P11{progress, claimed}
}

// airFightOperation answers CS_11202 of a type 75 activity: cmd 1 counts a
// won fight of a level, cmd 2 claims a full level; anything else is refused.
func (game *Game) airFightOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	drops, err := game.airFightApply(client, config, req, time.Now())
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil), AwardList: drops})
}

// airFightApply is airFightOperation without the reply: the drops given and
// nil, errRefused or a failure.
func (game *Game) airFightApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	af, ok := airFightOf(config)
	level := req.GetArg1()
	if !ok || level < 1 || level > af.levels() || (req.GetCmd() != 1 && req.GetCmd() != 2) {
		return nil, errRefused
	}
	var drops []*protobuf.DROPINFO
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		lists := airFightListsOf(state, af)
		if lists.claimed(level) {
			return errRefused
		}
		switch req.GetCmd() {
		case 1:
			if lists.Progress[level-1] >= af.perLevel || lists.fights() >= airFightCap(af, state.Data1, now) {
				return errRefused
			}
			lists.Progress[level-1]++
		case 2:
			if lists.Progress[level-1] < af.perLevel {
				return errRefused
			}
			lists.Claimed = append(lists.Claimed, level)
			if int(level) <= len(af.awards) && len(af.awards[level-1]) == 3 {
				drops = configDrops([][]uint32{af.awards[level-1]})
				if err := tx.grantDrops(drops); err != nil {
					return err
				}
			}
		}
		lists.store(&state)
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
	if err != nil {
		return nil, err
	}
	return drops, nil
}
