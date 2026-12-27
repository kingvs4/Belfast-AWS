package game

import (
	"context"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 65 (2026-12-10): ACTIVITY_TYPE_NPC_COLLECTION (15), the events that lend
// the commander a ship for their run (6027 雫, 50254 时崎狂三, 50501 小腓特烈,
// 50832 小武藏, 51012 小云仙, 51022 小信浓): config_id is the ship template.
//
// Client (MainRequestNPCShipSequence, FetchNpcShipActivityCommand, BayProxy,
// ActivityProxy, Ship.activityNpc; static): at login, for each such activity
// whose data1 is 0, the client sends CS_11202 cmd 1 (arg1 0, arg2 0); on
// result 0 it sets data1 = 1 and data2 = the ship of BayProxy whose
// SHIPINFO.activity_npc is this activity's id (nil if none: the ship has to
// come flagged), and shows the reply's award_list. When the activity ends it
// kicks the ship out itself (a "kick" console command; this server has none,
// the server answers it: expireLentShips).
//
// The server keeps no flag on the ship row (it would take a schema change):
// data2 of the activity is the ship's id, which is what flags it in the ship
// list (npcShipFlags) and in the SC_12042 of the loan.

const activityTypeNPCCollection = 15

// npcShipOf is the ship template a type 15 activity lends, false when it
// isn't one this implements.
func npcShipOf(config activityConfig) (uint32, bool) {
	if config.Type != activityTypeNPCCollection || config.ConfigID == 0 {
		return 0, false
	}
	_, ok := ownableShip(config.ConfigID)
	return config.ConfigID, ok
}

// npcShipFlags sets SHIPINFO.activity_npc of the commander's lent ships: the
// ship held in data2 of a type 15 activity that was taken (data1 1).
func npcShipFlags(ctx context.Context, queries *db.Queries, commanderID uint32, ships []*protobuf.SHIPINFO) error {
	rows, err := queries.ListActivities(ctx, commanderID)
	if err != nil {
		return err
	}
	flags := map[uint32]uint32{}
	for _, row := range rows {
		if config, ok := activitySnapshot().configs[row.ActivityID]; ok && config.Type == activityTypeNPCCollection && row.Data1 == 1 && row.Data2 != 0 {
			flags[row.Data2] = row.ActivityID
		}
	}
	for _, ship := range ships {
		if act, ok := flags[ship.GetId()]; ok {
			ship.ActivityNpc = proto.Uint32(act)
		}
	}
	return nil
}

// npcCollectionOperation answers CS_11202 of a type 15 activity: cmd 1 lends
// the ship, once.
func (game *Game) npcCollectionOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	template, ok := npcShipOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok && req.GetCmd() == 1 {
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if state.Data1 != 0 {
				return errRefused
			}
			ship, err := tx.AddShip(template)
			if err != nil {
				return err
			}
			ship.ActivityNpc = proto.Uint32(config.ID)
			tx.newShips = append(tx.newShips, ship)
			reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeShip, template, 1)}
			state.Data1, state.Data2 = 1, ship.GetId()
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

const virtualTypeNPCShip = 17

// keepLentShip applies the shop's loan conversion. drop.lua turns the
// virtual drop into operation 3 on data2 and sets data1 to 2. Keep the
// existing hull, including its equipment, level and instance ID.
func (tx *Tx) keepLentShip(activityID uint32, now time.Time) error {
	config := activitySnapshot().configs[activityID]
	template, ok := npcShipOf(config)
	if !ok {
		return errRefused
	}
	if !config.Time.Open(now) {
		own, err := commanderActivities(tx.ctx, tx.Queries, tx.commanderID, now)
		if err != nil {
			return err
		}
		if _, running := own[activityID]; !running {
			return errRefused
		}
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	if state.Data1 != 1 || state.Data2 == 0 {
		return errRefused
	}
	ships, err := shipsByID(tx.ctx, tx.Queries, tx.commanderID, []uint32{state.Data2})
	if err != nil {
		return err
	}
	if ship, found := ships[state.Data2]; !found || shipGroup(ship.TemplateID) != shipGroup(template) {
		return errRefused
	}
	state.Data1 = 2
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// expireLentShips takes back the ships of the NPC collection events that
// ended (补丁 66): the client asks for it itself with the "kick" console
// command when an event ends while it is online (gm.go), and the server does
// it at every login. A ship the commander is using (fleet 1's last of its
// kind, a commission, a chapter being played, the flagship...) is left for
// the next time: removeShip refuses it, and the whole removal of that one
// ship is rolled back. A ship the commander no longer has is just forgotten.
// data1 stays 1, so the event never lends it twice. Returns how many went.
func (game *Game) expireLentShips(ctx context.Context, commanderID uint32, now time.Time) (int, error) {
	rows, err := game.DB.Queries.ListActivities(ctx, commanderID)
	if err != nil {
		return 0, err
	}
	returned := 0
	for _, row := range rows {
		config, ok := activitySnapshot().configs[row.ActivityID]
		if !ok || config.Type != activityTypeNPCCollection || row.Data1 != 1 || row.Data2 == 0 {
			continue
		}
		if _, open, err := game.commanderActivity(ctx, commanderID, row.ActivityID, now); err != nil {
			return returned, err
		} else if open {
			continue
		}
		ship := row.Data2
		_, _, err := game.commit(ctx, commanderID, func(tx *Tx) error {
			// A shop transaction may have converted the loan since ListActivities.
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if state.Data1 != 1 || state.Data2 != ship {
				return errRefused
			}
			if err := tx.removeShip(ship); err != nil {
				var denied AdminError
				if !errors.As(err, &denied) || !denied.Missing {
					return err
				}
			}
			state.Data2 = 0
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		})
		var denied AdminError
		if errors.Is(err, errRefused) || errors.As(err, &denied) {
			continue
		}
		if err != nil {
			return returned, err
		}
		returned++
	}
	return returned, nil
}
