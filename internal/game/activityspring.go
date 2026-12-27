package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 34 (2026-12-07, 接手窗之后的窗口): the hot spring activities,
// ACTIVITY_TYPE_HOTSPRING (91, SpringActivity) and ACTIVITY_TYPE_HOTSPRING_2
// (100, Spring2Activity, the fireworks + hot spring pages).
//
// Client, static (model/vo/activityvos/springactivity.lua, spring2activity.lua,
// ActivityOperationCommand, NewYearHotSpringMediator, FireworkAndSpringMediator):
//   the mood bonus is the client's own: BayProxy:recoverAllShipEnergy adds the
//   activity's GetEnergyRecoverAddition to every ship in data1_list. The
//   server never touches a ship's mood; it only keeps who bathes where.
//   data1_list  the ship id of each position, by position (1..slots), 0 empty;
//               the client pads it with 0 up to the slot count;
//   type 91     data1 = positions bought, data2 = the coin held;
//               config_data[1] = {coin item, price, positions that can be
//               bought, mood bonus, positions at the start};
//   CS_11202 type 91 cmd 1 (OPERATION_UNLOCK): buy a position, the client
//               checks its coins first and on success data1 + 1,
//               data2 - price, the new position empty;
//   CS_11202 type 91 cmd 2 / type 100 cmd 1 (OPERATION_SETSHIP): kvargs1 =
//               {key = position, value = ship id (0 takes the ship off)}, only
//               the positions that changed (the client first clears the ships
//               that left, so a ship that moved comes as one 0 and one id).
//   type 100    config_data = {mood bonus, positions, tasks by day}; the
//               positions a commander may use are raised by the page's PT in
//               the client (config_client.initialCount / unlockPt), which the
//               server does not know: it lets every position of the table in.
//
// The coin (item_virtual_data_statistics virtual_type 24, link_id = the
// activity) is the commander's virtual item: it is what the server keeps of
// data2 (the client adds a dropped coin to data2 itself, and the server's
// wallet is what comes back at the next login). Buying a position spends it;
// the server never makes one. The two coins in the table (59486 "温泉手牌",
// 59593 "小星星奖励券") are dropped by stages / tasks that this server's data
// may not carry: with none in the wallet buying is simply refused.

const activityTypeHotspring = 91 // ActivityConst.ACTIVITY_TYPE_HOTSPRING; 100 is activityTypeHotspring2 (tasks.go)

// item_virtual_data_statistics virtual_type of a hot spring coin (Drop adds it to its link_id activity's data2)
const virtualTypeHotspringCoin = 24

const (
	springOpUnlock  = 1 // SpringActivity.OPERATION_UNLOCK (type 91 only)
	springOpSetShip = 2 // SpringActivity.OPERATION_SETSHIP (type 91); type 100's is 1
	springMaxSlots  = 64
)

// springRule is what an activity_template row of the two types says.
type springRule struct {
	Slots uint32 // positions at the start (type 91) / in all (type 100)
	Extra uint32 // positions that can be bought (type 91)
	Coin  uint32 // the virtual item the purchase costs (type 91)
	Cost  uint32 // how many of it for one position
}

// springRuleOf is the rule of a hot spring activity, false for another
// activity or a row that is not what the client reads.
func springRuleOf(config activityConfig) (springRule, bool) {
	switch config.Type {
	case activityTypeHotspring:
		var rows [][]uint32
		if json.Unmarshal(config.ConfigData, &rows) != nil || len(rows) == 0 || len(rows[0]) < 5 {
			return springRule{}, false
		}
		row := rows[0]
		rule := springRule{Slots: row[4], Extra: row[2], Coin: springCoinItem(config, row[0]), Cost: row[1]}
		if rule.Coin == 0 || rule.Cost == 0 {
			rule.Extra, rule.Coin, rule.Cost = 0, 0, 0
		}
		if rule.Slots == 0 || rule.Slots+rule.Extra > springMaxSlots {
			return springRule{}, false
		}
		return rule, true
	case activityTypeHotspring2:
		var row []json.RawMessage
		if json.Unmarshal(config.ConfigData, &row) != nil || len(row) < 2 {
			return springRule{}, false
		}
		var slots uint32
		if json.Unmarshal(row[1], &slots) != nil || slots == 0 || slots > springMaxSlots {
			return springRule{}, false
		}
		return springRule{Slots: slots}, true
	}
	return springRule{}, false
}

// springCoinItem is the coin a type 91 activity's purchases spend: the virtual
// item of virtual_type 24 whose link_id is the activity (what the client adds a
// dropped coin to data2 of, Drop), else the one config_data names. A later
// activity copies the earlier one's config_data (6030 names 59486, the coin of
// 4981, while its own coin is 65749).
func springCoinItem(config activityConfig, named uint32) uint32 {
	found := uint32(0)
	for id, item := range vitemLinks {
		if item.VirtualType == virtualTypeHotspringCoin && item.LinkID == config.ID {
			if found != 0 {
				return named // several: not told apart
			}
			found = id
		}
	}
	if found == 0 {
		return named
	}
	return found
}

// springTaskIDs are the tasks of a type 100 row: config_data[3] (by day). The
// first two entries are the mood bonus and the position count, which the
// generic task reading took for task ids 1 and 10.
func springTaskIDs(config activityConfig) []uint32 {
	var row []json.RawMessage
	if json.Unmarshal(config.ConfigData, &row) != nil || len(row) < 3 {
		return nil
	}
	return gamedata.IDs(row[2])
}

// slotCount is the positions the commander has: what Activity:GetSlotCount
// says (type 91: the start ones + the ones bought).
func (rule springRule) slotCount(config activityConfig, state db.CommanderActivity) uint32 {
	if config.Type == activityTypeHotspring {
		return rule.Slots + min(state.Data1, rule.Extra)
	}
	return rule.Slots
}

// springCoinBalance is a type 91 activity's data2: the coin the commander
// holds (the client shows it and checks a purchase against it).
func springCoinBalance(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (uint32, bool, error) {
	rule, ok := springRuleOf(config)
	if !ok || config.Type != activityTypeHotspring || rule.Coin == 0 {
		return 0, false, nil
	}
	amount, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: rule.Coin})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	return amount, true, nil
}

// springSetShips applies a CS_11202 set-ship request to state: all of it or
// none. A position is 1..slots, a ship goes to one position at most, and a
// ship that is put somewhere has to be the commander's own. (A ship that is
// already there and is not touched by the request is not looked at again.)
func springSetShips(tx *Tx, config activityConfig, rule springRule, state *db.CommanderActivity, pairs []*protobuf.KVDATA) error {
	slots := rule.slotCount(config, *state)
	if len(pairs) == 0 || len(pairs) > int(slots) {
		return errRefused
	}
	list := make([]uint32, max(slots, uint32(len(state.Data1List))))
	copy(list, state.Data1List)
	seen := make(map[uint32]bool, len(pairs))
	var put []uint32
	for _, pair := range pairs {
		key, ship := pair.GetKey(), pair.GetValue()
		if key == 0 || key > slots || seen[key] {
			return errRefused
		}
		seen[key] = true
		list[key-1] = ship
		if ship != 0 {
			put = append(put, ship)
		}
	}
	placed := make(map[uint32]bool, len(list))
	for _, ship := range list {
		if ship == 0 {
			continue
		}
		if placed[ship] {
			return errRefused
		}
		placed[ship] = true
	}
	if len(put) > 0 {
		owned, err := shipsByID(tx.ctx, tx.Queries, tx.commanderID, put)
		if err != nil {
			return err
		}
		for _, ship := range put {
			if _, ok := owned[ship]; !ok {
				return errRefused
			}
		}
	}
	for len(list) > 0 && list[len(list)-1] == 0 {
		list = list[:len(list)-1]
	}
	state.Data1List = list
	return nil
}

// springUnlock buys one more position (type 91 cmd 1) with the coin the
// commander holds; it refuses when there is none or all are bought.
func springUnlock(tx *Tx, rule springRule, state *db.CommanderActivity) error {
	if rule.Extra == 0 || rule.Coin == 0 || rule.Cost == 0 || state.Data1 >= rule.Extra {
		return errRefused
	}
	if err := tx.SpendVirtualCounter(rule.Coin, rule.Cost); err != nil {
		return err
	}
	state.Data1++
	return nil
}

// springOperation answers CS_11202 of a hot spring activity. Anything it does
// not know, or a refused request, gets result 1.
func (game *Game) springOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	rule, ok := springRuleOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok {
		setShip := uint32(springOpSetShip)
		if config.Type == activityTypeHotspring2 {
			setShip = 1
		}
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			switch {
			case req.GetCmd() == setShip:
				err = springSetShips(tx, config, rule, &state, req.GetKvargs1())
			case req.GetCmd() == springOpUnlock && config.Type == activityTypeHotspring:
				err = springUnlock(tx, rule, &state)
			default:
				err = errRefused
			}
			if err != nil {
				return err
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
