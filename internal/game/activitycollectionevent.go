package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 87 (2026-12-11): ACTIVITY_TYPE_COLLECTION_EVENT (76), 50801: an
// activity commission a day. config_data lists collection_template ids (type
// 0, "activity"), config_data[day] being the day's.
//
// Client (static):
//   - CollectionEventActivity: getDayIndex = DiffDay(data1, now) + 1;
//     GetCollectionList keeps the collection_list ones not in data1_list (an
//     earlier day's one only once sent) and, when none is left, offers
//     config_data[day] if it isn't in data1_list. ZeroHourCommand does the
//     same at zero hour. EventInfo gives an unsent activity one over_time =
//     the next zero hour.
//   - EventStartCommand / EventFinishCommand / EventGiveUpCommand send
//     ACT_COLLECTION_EVENT_OP (ActivityCollectionEventCommand, CS_11202):
//     cmd 1 JOIN arg1 = the id, arg_list = the ships; cmd 2 SUBMIT arg1 = the
//     id, the reply's number = [exp, is_cri], award_list the drops, the
//     client adds arg1 to data1_list; cmd 3 GIVE_UP arg1 = the id.
//   - EventProxy: CanJoinEvent checks the ships' number, level and types and
//     the oil, but not the free teams for an activity one
//     (countBusyFleetNums skips them); its ships are "inEvent".
//
// Only a sent one is stored, in commander_commissions / _ships like a
// normal commission (so its ships are busy for everything that asks), with
// finish_time > 0; the normal commission list (SC_13002, CS_13009) leaves
// type 0 rows out, the normal team count skips them and CS_13005 / CS_13007
// refuse them. The drops are the normal commission's (commissionRewards:
// drop_display, special_drop on a great success).

const activityTypeCollectionEvent = 76

const (
	collectionEventJoin   = 1 // ActivityConst.COLLETION_EVENT_OP_JOIN
	collectionEventSubmit = 2 // COLLETION_EVENT_OP_SUBMIT
	collectionEventGiveUp = 3 // COLLETION_EVENT_OP_GIVE_UP
)

// collectionEventsOf is a type 76 activity's commissions, nil when it isn't
// one or one of them isn't an activity commission of collection_template.
func collectionEventsOf(config activityConfig) []uint32 {
	if config.Type != activityTypeCollectionEvent {
		return nil
	}
	var ids []uint32
	if json.Unmarshal(config.ConfigData, &ids) != nil || len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if commission, ok := commissionConfigs[id]; !ok || commission.Type != commissionTypeActivity {
			return nil
		}
	}
	return ids
}

// collectionEventToday is config_data[getDayIndex], false past the list or
// before the start. data1 = 0 reads as a huge day count in the client, so
// nothing is offered.
func collectionEventToday(events []uint32, data1 uint32, now time.Time) (uint32, bool) {
	if data1 == 0 {
		return 0, false
	}
	day := activityDayIndex(time.Unix(int64(data1), 0), now)
	if day < 1 || int(day) > len(events) {
		return 0, false
	}
	return events[day-1], true
}

// collectionEventRunning is the activity's sent commission, if any.
func collectionEventRunning(ctx context.Context, queries *db.Queries, commanderID uint32, events []uint32) (db.CommanderCommission, bool, error) {
	rows, err := queries.ListCommissions(ctx, commanderID)
	if err != nil {
		return db.CommanderCommission{}, false, err
	}
	for _, row := range rows {
		if row.FinishTime != 0 && slices.Contains(events, row.CollectionID) {
			return row, true, nil
		}
	}
	return db.CommanderCommission{}, false, nil
}

// collectionEventList is the activity's collection_list: its sent commission
// with its ships (the unsent one of the day the client makes itself).
func collectionEventList(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) ([]*protobuf.COLLECTIONINFO, error) {
	events := collectionEventsOf(config)
	if events == nil {
		return nil, nil
	}
	row, ok, err := collectionEventRunning(ctx, queries, commanderID, events)
	if err != nil || !ok {
		return nil, err
	}
	sent, err := queries.ListCommissionShips(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	var ships []uint32
	for _, ship := range sent {
		if ship.CollectionID == row.CollectionID {
			ships = append(ships, ship.ShipID)
		}
	}
	return []*protobuf.COLLECTIONINFO{commissionInfo(row, ships)}, nil
}

// checkCommissionShips is handleStartCommission's ship check: at least
// ship_num ships (at most the dock's 6), the commander's, none twice nor on
// another commission, all of its ship_type, one at ship_lv.
func (tx *Tx) checkCommissionShips(config commissionConfig, ids []uint32) error {
	if uint32(len(ids)) < config.ShipNum || len(ids) > commissionMaxShips {
		return errRefused
	}
	busy, err := tx.ListCommissionShips(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	leveled := false
	for i, id := range ids {
		if slices.Contains(ids[:i], id) || slices.ContainsFunc(busy, func(ship db.ListCommissionShipsRow) bool { return ship.ShipID == id }) {
			return errRefused
		}
		ship, err := tx.GetShip(tx.ctx, db.GetShipParams{ID: id, CommanderID: tx.commanderID})
		if errors.Is(err, sql.ErrNoRows) {
			return errRefused
		} else if err != nil {
			return err
		}
		template, ok := ownableShip(ship.TemplateID)
		if !ok || !slices.Contains(config.ShipType, template.Type) {
			return errRefused
		}
		leveled = leveled || ship.Level >= config.ShipLv
	}
	if !leveled {
		return errRefused
	}
	return nil
}

// collectionEventOperation answers ActivityCollectionEventCommand's CS_11202.
func (game *Game) collectionEventOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply, err := game.collectionEventApply(client, config, req, time.Now())
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// collectionEventApply is collectionEventOperation without sending: the
// reply and nil, errRefused or a failure.
func (game *Game) collectionEventApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) (*protobuf.SC_11203, error) {
	events := collectionEventsOf(config)
	id := req.GetArg1()
	commission, ok := commissionConfigs[id]
	if events == nil || !ok || !slices.Contains(events, id) {
		return nil, errRefused
	}
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		running, sent, err := collectionEventRunning(tx.ctx, tx.Queries, tx.commanderID, events)
		if err != nil {
			return err
		}
		unix := uint32(now.Unix())
		switch req.GetCmd() {
		case collectionEventJoin:
			today, ok := collectionEventToday(events, state.Data1, now)
			if !ok || today != id || sent || slices.Contains(state.Data1List, id) {
				return errRefused
			}
			if err := tx.checkCommissionShips(commission, req.GetArgList()); err != nil {
				return err
			}
			if err := tx.SpendResource(ResourceOil, commission.Oil); err != nil {
				return err
			}
			if err := tx.AddCommission(tx.ctx, db.AddCommissionParams{CommanderID: tx.commanderID, CollectionID: id}); err != nil {
				return err
			}
			if err := tx.SetCommissionFinishTime(tx.ctx, db.SetCommissionFinishTimeParams{FinishTime: unix + commission.CollectTime, CommanderID: tx.commanderID, CollectionID: id}); err != nil {
				return err
			}
			for pos, ship := range req.GetArgList() {
				if err := tx.AddCommissionShip(tx.ctx, db.AddCommissionShipParams{CommanderID: tx.commanderID, CollectionID: id, Pos: uint32(pos), ShipID: ship}); err != nil {
					return err
				}
			}
			return nil
		case collectionEventSubmit:
			if !sent || running.CollectionID != id || running.FinishTime > unix {
				return errRefused
			}
			ships, err := tx.ListCommissionShips(tx.ctx, tx.commanderID)
			if err != nil {
				return err
			}
			great := rand.Uint32N(100) < commissionGreatSuccessPercent
			drops := commissionRewards[id].roll(great)
			if err := tx.grantDrops(drops); err != nil {
				return err
			}
			for _, on := range ships {
				if on.CollectionID != id {
					continue
				}
				ship, err := tx.GetShip(tx.ctx, db.GetShipParams{ID: on.ShipID, CommanderID: tx.commanderID})
				if errors.Is(err, sql.ErrNoRows) {
					continue
				} else if err != nil {
					return err
				}
				if trainShip(&ship, commission.Exp) {
					tx.techPointsChanged()
				}
				if err := tx.saveDormShip(ship); err != nil {
					return err
				}
			}
			if err := tx.countCommission(); err != nil {
				return err
			}
			if err := tx.DeleteCommission(tx.ctx, db.DeleteCommissionParams{CommanderID: tx.commanderID, CollectionID: id}); err != nil {
				return err
			}
			if err := tx.DeleteCommissionShips(tx.ctx, db.DeleteCommissionShipsParams{CommanderID: tx.commanderID, CollectionID: id}); err != nil {
				return err
			}
			state.Data1List = append(state.Data1List, id)
			isCri := uint32(0)
			if great {
				isCri = 1
			}
			reply.Number = []uint32{commission.Exp, isCri}
			reply.AwardList = drops
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		case collectionEventGiveUp:
			if !sent || running.CollectionID != id || running.FinishTime <= unix {
				return errRefused
			}
			if err := tx.DeleteCommission(tx.ctx, db.DeleteCommissionParams{CommanderID: tx.commanderID, CollectionID: id}); err != nil {
				return err
			}
			return tx.DeleteCommissionShips(tx.ctx, db.DeleteCommissionShipsParams{CommanderID: tx.commanderID, CollectionID: id})
		}
		return errRefused
	})
	if err != nil {
		return nil, err
	}
	return reply, nil
}
