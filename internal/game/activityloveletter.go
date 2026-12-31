package game

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 45 (2026-12-08): the Valentine's Day activities of 2026,
// ACTIVITY_TYPE_LOVE_LETTER_UP (133, 50400 "心动邀约") and
// ACTIVITY_TYPE_LOVE_LETTER_MAIL (134, 6024 "春日同心之礼"). The medals and
// letters themselves are loveletters.go's (CS_12400-12410); these two give
// them their source of exp and the commemorative mail.
//
// Client, static (LoveLetterActivity, ActivityOperationCommand,
// Drop's virtual_type 30 case, LoveLetterActivityScene, PlayerVitaeShipsPage,
// AcceptLoveLetterMailCommand):
//   133: config_data = {limit exp item, daily exp per day, changes}; data1 the
//   invited ship group, data2 the exp the limit item gave so far (capped at
//   config_data[2] x the days since the activity started: no daily reset, the
//   cap grows by a day's worth each day), data3 the invitations changed so
//   far (at most config_data[3]). CS_11202 cmd 1 arg1 = group: data1 = arg1,
//   data3 + 1. A virtual item of virtual_type 30 (link_id the activity: the
//   "sweet memories" 120001, the limit one, and 120002) that a reward gives is
//   not kept in the wallet: the client adds it to the invited group's medal
//   exp (LoveLetterProxy:AddLoveLetterExp, the limit item through
//   FilterExp / AddDailyProgress); the server keeps the same.
//   134: config_id = the commander level asked, data1 1 once the mail was
//   asked for (CS_11202 cmd 1, which the client answers with a tip), after
//   which the mail's attachment, the gift item 44004, is in the mailbox.
//
// What no client table says, the wiki's 情人节礼物 page gives in words: the
// activity opens from the first secretary ship's group by default, main line
// chapters from the third on give "up to 40 points at chapter 16, 38 at 15,
// and so on", sorties with the invited ship give double. The amounts here:
// a chapter n gives 8 + 2n points when its boss is beaten (the wiki's "up to"
// read as every clear), twice with the invited group in the fleet; the
// co-op event maps (easy/normal/hard/EX 2/4/6/8) are not counted (their map
// ids are not known to belfast). The default invitation (补丁 79) is the
// first secretary's lover character (its group, or the character whose
// relate_group_id has it), else Akashi 31201 (the wiki's 茗, for
// collaboration ships); the starter ship stands in for a missing secretary.
// The fallback for a missing secretary is a local choice.

const (
	activityTypeLoveLetterUp   = 133
	activityTypeLoveLetterMail = 134
	virtualTypeLoveLetterExp   = 30
	loveLetterGiftItem         = 44004 // the commemorative gift of type 134's mail
)

// loveInvite is a type 133 row's config_data.
type loveInvite struct {
	limitItem, perDay, changes uint32
}

func loveInviteOf(config activityConfig) (loveInvite, bool) {
	if config.Type != activityTypeLoveLetterUp {
		return loveInvite{}, false
	}
	data := gamedata.IDs(config.ConfigData)
	if len(data) < 3 {
		return loveInvite{}, false
	}
	return loveInvite{limitItem: data[0], perDay: data[1], changes: data[2]}, true
}

// loveAkashiGroup is 明石 (Akashi, written 茗 on the CN server: name_code 98),
// the wiki's invitee when the first secretary has no lover character of its
// own (a collaboration ship). 补丁 79.
const loveAkashiGroup = 31201

// loveCharacterOf is a ship group's lover character, as LoveLetterProxy maps
// a gift record's group: the group itself when it has one, else the first
// character (by group) whose relate_group_id lists it (a retrofit / META
// group); 0 when none.
func loveCharacterOf(group uint32) uint32 {
	if loverCharacters[group].ExpUp != 0 {
		return group
	}
	for _, id := range slices.Sorted(maps.Keys(loverCharacters)) {
		if loverCharacters[id].ExpUp != 0 && slices.Contains(loverCharacters[id].RelateGroupID, group) {
			return id
		}
	}
	return 0
}

// loveDefaultGroup is the group invited when none was picked (补丁 79, the
// wiki's 情人节礼物: "the first secretary ship by default"): the lover
// character of the first secretary's group (the starter ship's when the
// commander has no secretary, or its ship is gone), else Akashi, else the
// first lover character.
func loveDefaultGroup(ctx context.Context, queries *db.Queries, commander db.Commander) (uint32, error) {
	template := commander.StarterShip
	secretaries, err := queries.ListSecretaries(ctx, commander.ID)
	if err != nil {
		return 0, err
	}
	// the first position holding a ship (a cleared one is stored as ship 0)
	for _, secretary := range secretaries {
		if secretary.ShipID == 0 {
			continue
		}
		ship, err := queries.GetShip(ctx, db.GetShipParams{ID: secretary.ShipID, CommanderID: commander.ID})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		template = ship.TemplateID
		break
	}
	if group := loveCharacterOf(shipGroup(template)); group != 0 {
		return group, nil
	}
	if loverCharacters[loveAkashiGroup].ExpUp != 0 {
		return loveAkashiGroup, nil
	}
	for _, group := range slices.Sorted(maps.Keys(loverCharacters)) {
		return group, nil
	}
	return 0, nil
}

// loveInviteState is a type 133 activity's stored state, with the default
// invitation in data1 when none was picked.
func loveInviteState(ctx context.Context, queries *db.Queries, commander db.Commander, config activityConfig) (db.CommanderActivity, error) {
	state, err := activityState(ctx, queries, commander.ID, config)
	if err != nil {
		return state, err
	}
	if state.Data1 == 0 {
		if state.Data1, err = loveDefaultGroup(ctx, queries, commander); err != nil {
			return state, err
		}
	}
	return state, nil
}

// loveDays is Activity:getNDay: the days since the activity started, the
// first one 1.
func loveDays(config activityConfig, now time.Time) uint32 {
	if config.Time.Start.IsZero() {
		return 1
	}
	days := int(startOfDay(now).Sub(startOfDay(config.Time.Start)).Hours()/24 + 0.5)
	return uint32(max(days, 0) + 1)
}

// runningLoveActivities are the commander's running activities of a type,
// by id.
func (tx *Tx) runningLoveActivities(activityType uint32, now time.Time) ([]activityConfig, error) {
	own, err := commanderActivities(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return nil, err
	}
	configs := activitySnapshot().configs
	var running []activityConfig
	for _, id := range slices.Sorted(maps.Keys(configs)) {
		config := configs[id]
		if config.Type != activityType {
			continue
		}
		if _, open := openActivity(id, now); !open {
			if _, mine := own[id]; !mine {
				continue
			}
		}
		running = append(running, config)
	}
	return running, nil
}

// addLoveLetterExp is the client's AddLoveLetterExp for a reward of a
// virtual_type 30 item: the exp goes to the invited group's medal (the limit
// item only up to the activity's cap), nothing when no activity of the item
// runs (the client keeps nothing then either).
func (tx *Tx) addLoveLetterExp(item, count uint32) error {
	now := time.Now()
	running, err := tx.runningLoveActivities(activityTypeLoveLetterUp, now)
	if err != nil {
		return err
	}
	for _, config := range running {
		invite, ok := loveInviteOf(config)
		if !ok || vitemLinks[item].LinkID != config.ID {
			continue
		}
		commander, err := tx.GetCommander(tx.ctx, tx.commanderID)
		if err != nil {
			return err
		}
		state, err := loveInviteState(tx.ctx, tx.Queries, commander, config)
		if err != nil {
			return err
		}
		give := count
		if item == invite.limitItem {
			give = uint32(min(int64(give), max(int64(invite.perDay)*int64(loveDays(config, now))-int64(state.Data2), 0)))
		}
		character, known := loverCharacters[state.Data1]
		if give == 0 || !known || character.ExpUp == 0 {
			return nil
		}
		medals, err := tx.ListLoveLetterMedals(tx.ctx, tx.commanderID)
		if err != nil {
			return err
		}
		exp, level := uint32(0), uint32(0)
		for _, medal := range medals {
			if medal.GroupID == state.Data1 {
				exp, level = medal.Exp, medal.Level
			}
		}
		if level >= character.maxLevel() {
			return nil // LoveLetter:AddExp stops at the top level
		}
		added := min(exp+give, character.ExpUpperLimit) - exp
		if item == invite.limitItem {
			state.Data2 += added
		}
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
		return tx.SetLoveLetterMedal(tx.ctx, db.SetLoveLetterMedalParams{CommanderID: tx.commanderID, GroupID: state.Data1, Exp: exp + added, Level: level})
	}
	return nil
}

// loveLetterBattleDrops adds the sweet memories a beaten chapter boss gives
// to the settlement's drops: 8 + 2n for main line chapter n (3 to 16), twice
// with the invited group's ship in the fleet.
func (tx *Tx) loveLetterBattleDrops(drops []*protobuf.DROPINFO, chapter uint32, fleet []db.Ship, now time.Time) ([]*protobuf.DROPINFO, error) {
	if chapter == 0 || chapter >= 2000 || chapter/100 < 3 || chapter/100 > 16 {
		return drops, nil
	}
	running, err := tx.runningLoveActivities(activityTypeLoveLetterUp, now)
	if err != nil || len(running) == 0 {
		return drops, err
	}
	commander, err := tx.GetCommander(tx.ctx, tx.commanderID)
	if err != nil {
		return drops, err
	}
	for _, config := range running {
		invite, ok := loveInviteOf(config)
		if !ok {
			continue
		}
		state, err := loveInviteState(tx.ctx, tx.Queries, commander, config)
		if err != nil {
			return drops, err
		}
		points := 8 + 2*(chapter/100)
		if slices.ContainsFunc(fleet, func(ship db.Ship) bool { return shipGroup(ship.TemplateID) == state.Data1 }) {
			points *= 2
		}
		drops = mergeDrop(drops, dropTypeVItem, invite.limitItem, points)
	}
	return drops, nil
}

func (game *Game) loveLetterOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	err := game.loveLetterApply(client, config, req)
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

// loveLetterApply does the operation, a refusal when it can't be done.
func (game *Game) loveLetterApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	if req.GetCmd() != 1 {
		return errRefused
	}
	return game.tx(context.Background(), client, func(tx *Tx) error {
		commander, err := tx.GetCommander(tx.ctx, tx.commanderID)
		if err != nil {
			return err
		}
		switch config.Type {
		case activityTypeLoveLetterUp:
			invite, ok := loveInviteOf(config)
			state, err := loveInviteState(tx.ctx, tx.Queries, commander, config)
			if err != nil {
				return err
			}
			if !ok || loverCharacters[req.GetArg1()].ExpUp == 0 || state.Data3 >= invite.changes {
				return errRefused
			}
			state.Data1, state.Data3 = req.GetArg1(), state.Data3+1
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		case activityTypeLoveLetterMail:
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if state.Data1 != 0 || commander.Level < config.ConfigID {
				return errRefused
			}
			state.Data1 = 1
			if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
				return err
			}
			return tx.SendMail(Mail{
				Title:       "春日同心纪念礼",
				Sender:      "秘书舰",
				Content:     "新的一年也请指挥官多多指教，想一直在您身边，与您共度岁岁年年。",
				Attachments: []*protobuf.DROPINFO{{Type: proto.Uint32(dropTypeItem), Id: proto.Uint32(loveLetterGiftItem), Number: proto.Uint32(1)}},
			})
		}
		return errRefused
	})
}
