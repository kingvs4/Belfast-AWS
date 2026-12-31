package game

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 93 (2026-12-11): ACTIVITY_TYPE_REVERSE_PACMAN (137), 51131 (异常的日常进行中).
//
// Client (static):
//   - ReversePacmanActivity (a VirtualBagActivity) reads date1_key_value_list:
//     1 = its own items (OPA招募函 68694, 希望的旋律 68695, 68696-68699 ...),
//     2 = level id -> best use time, 3 = role id -> favorability (a role is
//     hired once it has a key in 3).
//   - Drop.AddItemCase DROP_TYPE_VITEM virtual_type 103: an item whose
//     link_id is a REVERSE_PACMAN activity is added to that activity's list 1
//     (AddVitemNumber), not to the commander's virtual items.
//   - CS_11202 (all answered by SC_11203):
//     cmd 1 arg1 = role: hire. The command adds love_point to list 3[role] and
//     takes need = {item, count} from list 1 (activity_chasing_character).
//     The interview page only offers config_client.chasing_char roles, and a
//     role whose unlock_story_id is not played is locked (IsUnlockRole).
//     cmd 2 arg1 = role, arg2 = item: gift. +1 favorability, -1 giftItemID;
//     the page sends it only under the max (love_level's last threshold) and
//     with a gift in hand.
//     cmd 3 arg1 = level, arg2 = use time (s, durationTime - remainTime,
//     floored), sent on a win only: list 2[level] = time when it had none or
//     time is better; the reply's award_list is shown.
//     cmd 4 arg1 = role: +1 favorability, sent when the story of the level the
//     role's favorability is exactly at (GetUpgradeFavorability) has an
//     optional flag (love_level_show[i][2]) and the player picks it.
//
// Inferred reward rules (patch 93). Command 3 gives
// activity_chasing_level.first_clear_reward on the level's first clear only
// (the table has no other reward) and is refused before the level's
// unlock_date; the use time is not checked against time_limit (the duration
// comes from the map controller, not read statically). cmd 4 is only let
// through at a threshold whose story has a flag, so it can't be repeated
// (with the client's data no role has one: every cmd 4 is refused).
// Tasks 51133: sub 434 counts hires, sub 436 first clears by level id.

const (
	activityTypeReversePacman = 137
	pacmanBagList             = 1
	pacmanStageList           = 2
	pacmanLoveList            = 3

	taskSubPacmanHire  = 434 // 累计招募幽影
	taskSubPacmanStage = 436 // 首次通关关卡, target = level ids
)

type pacmanCharacter struct {
	Type           uint32     `json:"type"`
	Need           []uint32   `json:"need"`
	LovePoint      uint32     `json:"love_point"`
	LoveLevel      [][]uint32 `json:"love_level"`
	UnlockStoryID  uint32     `json:"unlock_story_id"`
	OptionalLevels []uint32   `json:"optional_levels"`
}

// maxLove is ReversePacmanTools.GetMaxFavorabilityValue.
func (c pacmanCharacter) maxLove() uint32 {
	if len(c.LoveLevel) == 0 || len(c.LoveLevel[len(c.LoveLevel)-1]) < 2 {
		return 0
	}
	return c.LoveLevel[len(c.LoveLevel)-1][1]
}

// optionalAt tells whether favorability love is exactly a level's threshold
// whose story has an optional flag (GetUpgradeFavorability + love_level_show).
func (c pacmanCharacter) optionalAt(love uint32) bool {
	for i, level := range c.LoveLevel {
		if len(level) >= 2 && level[1] == love {
			return slices.Contains(c.OptionalLevels, uint32(i)+1)
		}
	}
	return false
}

type pacmanLevel struct {
	TimeLimit        uint32          `json:"time_limit"`
	UnlockDate       json.RawMessage `json:"unlock_date"`
	FirstClearReward [][]uint32      `json:"first_clear_reward"`
}

// unlocked is ReversePacmanActivity.IsUnlockStage: passTime(unlock_date[1]).
// A level without a date is open.
func (l pacmanLevel) unlocked(now time.Time) bool {
	var dates [][2][3]int
	if len(l.UnlockDate) == 0 || json.Unmarshal(l.UnlockDate, &dates) != nil || len(dates) == 0 {
		return true
	}
	d := dates[0]
	at := time.Date(d[0][0], time.Month(d[0][1]), d[0][2], d[1][0], d[1][1], d[1][2], 0, gamedata.Zone())
	return !now.Before(at)
}

var (
	pacmanCharacters map[uint32]pacmanCharacter
	pacmanLevels     map[uint32]pacmanLevel
)

// loadReversePacmanData loads activity_chasing_character / _level (补丁 93,
// from the client's sharecfg); a region without them refuses every cmd.
func loadReversePacmanData() error {
	if _, err := gamedata.Feature(gamedata.Load("activity_chasing_character", &pacmanCharacters)); err != nil {
		return err
	}
	_, err := gamedata.Feature(gamedata.Load("activity_chasing_level", &pacmanLevels))
	return err
}

type pacmanClient struct {
	ChasingChar     []uint32 `json:"chasing_char"`
	InterviewItemID uint32   `json:"interviewItemID"`
	GiftItemID      uint32   `json:"giftItemID"`
}

func pacmanClientOf(config activityConfig) (pacmanClient, bool) {
	var c pacmanClient
	if config.Type != activityTypeReversePacman || len(config.ConfigClient) == 0 || json.Unmarshal(config.ConfigClient, &c) != nil {
		return c, false
	}
	return c, c.GiftItemID != 0
}

// pacmanItemActivity is the REVERSE_PACMAN activity whose list 1 keeps
// virtual item id (virtual_type 103 linked to one), 0 for any other item.
func pacmanItemActivity(id uint32) uint32 {
	link := vitemLinks[id]
	if link.VirtualType != virtualTypeActivityPT || link.LinkID == 0 {
		return 0
	}
	if activitySnapshot().configs[link.LinkID].Type != activityTypeReversePacman {
		return 0
	}
	return link.LinkID
}

// pacmanStages is list 2, kept in str_data1 (level id -> best use time).
func pacmanStages(state db.CommanderActivity) map[uint32]uint32 {
	stages := map[uint32]uint32{}
	if state.StrData1 != "" {
		var raw map[string]uint32
		if json.Unmarshal([]byte(state.StrData1), &raw) == nil {
			for k, v := range raw {
				if id, err := strconv.ParseUint(k, 10, 32); err == nil {
					stages[uint32(id)] = v
				}
			}
		}
	}
	return stages
}

func storePacmanStages(state *db.CommanderActivity, stages map[uint32]uint32) {
	raw, _ := json.Marshal(stages)
	state.StrData1 = string(raw)
}

// reversePacmanInfo sends the three lists; 1 and 3 are filled from the stored
// key values by the caller, 2 here from str_data1.
func reversePacmanInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if config.Type != activityTypeReversePacman {
		return
	}
	stages := pacmanStages(state)
	list := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(pacmanStageList)}
	for _, id := range slices.Sorted(maps.Keys(stages)) {
		list.ValueList = append(list.ValueList, &protobuf.KEYVALUE_P11{Key: proto.Uint32(id), Value: proto.Uint32(stages[id])})
	}
	info.StrData1 = nil
	info.Date1KeyValueList = []*protobuf.KEYVALUELIST_P11{
		{Key: proto.Uint32(pacmanBagList)}, list, {Key: proto.Uint32(pacmanLoveList)},
	}
}

// reversePacmanOperation answers CS_11202 of a type 137 activity.
func (game *Game) reversePacmanOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	drops, err := game.reversePacmanApply(client, config, req, time.Now())
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil), AwardList: drops})
}

// reversePacmanApply is reversePacmanOperation without the reply.
func (game *Game) reversePacmanApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	pc, ok := pacmanClientOf(config)
	if !ok {
		return nil, errRefused
	}
	var drops []*protobuf.DROPINFO
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		love := func(role uint32) (uint32, bool, error) {
			lists, err := activityKeyValues(tx.ctx, tx.Queries, tx.commanderID)
			if err != nil {
				return 0, false, err
			}
			for _, kv := range lists[config.ID][pacmanLoveList] {
				if kv.GetKey() == role {
					return kv.GetValue(), true, nil
				}
			}
			return 0, false, nil
		}
		addLove := func(role, n uint32) error {
			return tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
				CommanderID: tx.commanderID, ActivityID: config.ID, ListKey: pacmanLoveList, ItemKey: role, Value: n,
			})
		}
		role := req.GetArg1()
		switch req.GetCmd() {
		case 1: // hire
			c, known := pacmanCharacters[role]
			if !known || !slices.Contains(pc.ChasingChar, role) || len(c.Need) != 2 {
				return errRefused
			}
			if _, hired, err := love(role); err != nil || hired {
				return pacmanOrRefused(err)
			}
			if c.UnlockStoryID != 0 {
				stories, err := tx.ListStories(tx.ctx, tx.commanderID)
				if err != nil {
					return err
				}
				if !slices.Contains(stories, c.UnlockStoryID) {
					return errRefused
				}
			}
			if err := tx.spendActivityItem(config.ID, c.Need[0], c.Need[1]); err != nil {
				return err
			}
			if err := addLove(role, c.LovePoint); err != nil {
				return err
			}
			tx.event(TaskEvent{SubType: taskSubPacmanHire, Count: 1})
			return nil
		case 2: // gift
			c, known := pacmanCharacters[role]
			if !known || req.GetArg2() != pc.GiftItemID {
				return errRefused
			}
			current, hired, err := love(role)
			if err != nil {
				return err
			}
			if !hired || current >= c.maxLove() {
				return errRefused
			}
			if err := tx.spendActivityItem(config.ID, pc.GiftItemID, 1); err != nil {
				return err
			}
			return addLove(role, 1)
		case 4: // a story's optional pick
			c, known := pacmanCharacters[role]
			if !known {
				return errRefused
			}
			current, hired, err := love(role)
			if err != nil {
				return err
			}
			if !hired || !c.optionalAt(current) {
				return errRefused
			}
			return addLove(role, 1)
		case 3: // a won level
			levelID, useTime := req.GetArg1(), req.GetArg2()
			level, known := pacmanLevels[levelID]
			if !known || !level.unlocked(now) {
				return errRefused
			}
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			stages := pacmanStages(state)
			best, cleared := stages[levelID]
			if cleared && best != 0 && useTime >= best {
				return nil // no better: nothing to store, nothing given
			}
			stages[levelID] = useTime
			storePacmanStages(&state, stages)
			if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
				return err
			}
			if cleared {
				return nil
			}
			tx.event(TaskEvent{SubType: taskSubPacmanStage, Target: levelID, Count: 1})
			drops = configDrops(level.FirstClearReward)
			return tx.grantDrops(drops)
		}
		return errRefused
	})
	if err != nil {
		return nil, err
	}
	return drops, nil
}

// pacmanOrRefused is err when it is set, else errRefused.
func pacmanOrRefused(err error) error {
	if err != nil {
		return err
	}
	return errRefused
}
