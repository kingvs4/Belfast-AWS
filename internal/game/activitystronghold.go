package game

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 53 (2026-12-09): ACTIVITY_TYPE_STRONGHOLD (127, 50063), the 2025
// 优米雅 联动 "据点" page: furniture made from materials, a reward at each comfort
// level of each of the three strongholds.
//
// Client, static (YoumiyaStrongholdLayer, YoumiyaStrongholdMediator,
// ActivityOperationCommand, activity_ryza_furniture): the page is
// ActivityConst.YUMIA_BASE_ACT_ID (50063). CS_11202 cmd 1 arg1 = an
// activity_ryza_furniture id: its material ({kind, id, count}: kind 1001 is an
// Atelier material, activity_ryza_item 138-141, kind 1 id 6 the dorm coins) are
// taken and the id goes to data1_list. The client sends no consumes, the server
// takes them. cmd 2 arg1 = the stronghold (1-3, the row's type): every reward of
// config_client.rewards[stronghold] whose comfort ({comfort, drop}) the made
// furniture of that type adds up to (com_add) is taken; the client keeps the
// index of the last one taken in data1_key_value_list[1][stronghold]
// (updateKVPList(1, arg1, canGetIndex)) and shows the reply's award_list. The
// totals of com_add per stronghold (70, 155, 130) are exactly the last reward
// thresholds. What is not said: whether the furniture itself (fur_id) is
// given; it is not, the client only shows its picture. Logged in
// notes\\自拟数值登记.md: nothing, every number is the client's.

const (
	activityTypeStronghold = 127
	strongholdCount        = 3
	strongholdBagList      = 1 // data1_key_value_list key the claimed index is kept in
	strongholdRewardKind   = 1001
	strongholdDormCoins    = 6
)

// activity_ryza_furniture row
type strongholdFurniture struct {
	ID       uint32     `json:"id"`
	ComAdd   uint32     `json:"com_add"`
	Type     uint32     `json:"type"`
	Material [][]uint32 `json:"material"`
}

var strongholdFurnitures map[uint32]strongholdFurniture

func loadStrongholdData() error {
	return gamedata.Load("activity_ryza_furniture", &strongholdFurnitures)()
}

// strongholdReward is {comfort, {type, id, count}} of config_client.rewards
type strongholdReward struct {
	Comfort uint32
	Drop    []uint32
}

// strongholdRewards reads config_client.rewards: per stronghold its rewards.
func strongholdRewards(config activityConfig) ([][]strongholdReward, bool) {
	if config.Type != activityTypeStronghold {
		return nil, false
	}
	var client struct {
		Rewards [][]json.RawMessage `json:"rewards"`
	}
	if json.Unmarshal(config.ConfigClient, &client) != nil || len(client.Rewards) != strongholdCount {
		return nil, false
	}
	out := make([][]strongholdReward, len(client.Rewards))
	for i, list := range client.Rewards {
		for _, raw := range list {
			var pair []json.RawMessage
			var reward strongholdReward
			if json.Unmarshal(raw, &pair) != nil || len(pair) != 2 ||
				json.Unmarshal(pair[0], &reward.Comfort) != nil || json.Unmarshal(pair[1], &reward.Drop) != nil || len(reward.Drop) != 3 {
				return nil, false
			}
			out[i] = append(out[i], reward)
		}
		if len(out[i]) == 0 {
			return nil, false
		}
	}
	return out, len(strongholdFurnitures) > 0
}

// strongholdComfort is the comfort the made furniture adds up to in a stronghold
func strongholdComfort(made []uint32, stronghold uint32) uint32 {
	total := uint32(0)
	for _, id := range made {
		if row, ok := strongholdFurnitures[id]; ok && row.Type == stronghold {
			total += row.ComAdd
		}
	}
	return total
}

// strongholdInfo gives a stronghold page the key-value list the client reads
// the claimed rewards from.
func strongholdInfo(info *protobuf.ACTIVITYINFO, config activityConfig) {
	if _, ok := strongholdRewards(config); ok {
		info.Date1KeyValueList = []*protobuf.KEYVALUELIST_P11{{Key: proto.Uint32(strongholdBagList)}}
	}
}

func (game *Game) strongholdOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		awards, err := tx.strongholdOperate(config, req)
		reply.AwardList = awards
		return err
	})
	if refused(err) || errors.Is(err, ErrNotEnough) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

func (tx *Tx) strongholdOperate(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	rewards, ok := strongholdRewards(config)
	if !ok {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	switch req.GetCmd() {
	case 1:
		return nil, tx.strongholdMake(config, req.GetArg1(), state)
	case 2:
		return tx.strongholdClaim(config, req.GetArg1(), rewards, state)
	}
	return nil, errRefused
}

// strongholdMake makes one furniture (cmd 1): once each, the materials taken.
func (tx *Tx) strongholdMake(config activityConfig, id uint32, state db.CommanderActivity) error {
	row, ok := strongholdFurnitures[id]
	if !ok || row.Type < 1 || row.Type > strongholdCount || len(row.Material) == 0 || slices.Contains(state.Data1List, id) {
		return errRefused
	}
	for _, material := range row.Material {
		if len(material) != 3 {
			return errRefused
		}
		kind, itemID, count := material[0], material[1], material[2]
		switch {
		case kind == strongholdRewardKind:
			n, err := tx.SpendAtelierItem(tx.ctx, db.SpendAtelierItemParams{CommanderID: tx.commanderID, ItemID: itemID, Count: count})
			if err != nil {
				return err
			}
			if n == 0 && count > 0 {
				return ErrNotEnough
			}
		case kind == dropTypeResource && itemID == strongholdDormCoins:
			if err := tx.SpendResource(itemID, count); err != nil {
				return err
			}
		default:
			return errRefused
		}
	}
	state.Data1List = append(state.Data1List, id)
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// strongholdClaim takes every reward of a stronghold the comfort reaches and
// that was not taken (cmd 2), and keeps the index of the last one.
func (tx *Tx) strongholdClaim(config activityConfig, stronghold uint32, rewards [][]strongholdReward, state db.CommanderActivity) ([]*protobuf.DROPINFO, error) {
	if stronghold < 1 || stronghold > strongholdCount {
		return nil, errRefused
	}
	lists, err := activityKeyValues(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return nil, err
	}
	taken := uint32(0)
	for _, entry := range lists[config.ID][strongholdBagList] {
		if entry.GetKey() == stronghold {
			taken = entry.GetValue()
		}
	}
	comfort := strongholdComfort(state.Data1List, stronghold)
	var awards []*protobuf.DROPINFO
	last := taken
	for i, reward := range rewards[stronghold-1] {
		index := uint32(i) + 1
		if index <= taken || reward.Comfort > comfort {
			continue
		}
		awards = append(awards, dropInfo(reward.Drop[0], reward.Drop[1], reward.Drop[2]))
		last = index
	}
	if len(awards) == 0 {
		return nil, errRefused
	}
	if err := tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
		CommanderID: tx.commanderID, ActivityID: config.ID, ListKey: strongholdBagList, ItemKey: stronghold, Value: last - taken,
	}); err != nil {
		return nil, err
	}
	return awards, tx.grantDrops(awards)
}