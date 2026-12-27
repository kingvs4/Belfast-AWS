package game

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 64 (2026-12-10): ACTIVITY_TYPE_LOTTERY (22), the Otherworld "祈求神像"
// draws (5264, 50374: pools 17 18 19 of activity_random_award_template).
//
// Client (LotteryMediator / LotteryLayer / ActivityItemPool / Activity.updateData
// and ActivityOperationCommand, static):
//   cmd 1 arg1 draws, arg2 pool: costs resource_num of the pool's resource
//         (resource_category 1 a player_resource, 2 an item) per draw; each draw
//         takes one slip, without replacement, out of the pool's item_list
//         ({activity_random_award_item id, slips}: 120 slips a pool); the reply's
//         number lists the item rows drawn (the client counts them into
//         data1KeyValueList[pool][row]) and award_list the rewards
//   cmd 2 arg1 pool: data1 = pool, the one shown
//   cmd 3 arg_list guardians (补丁 95): data2_list = arg_list, the guardians
//         taken into the boss stages (see guardian below)
// The page reads the draws made so far from date1_key_value_list (key = pool,
// entries = item row -> times drawn). A pool is open once the previous one's
// main_item are all drawn; these pools have none, so all three are open. The
// page indexes activityPools[data1], so data1 is never sent as 0.

const activityTypeLottery = 22

type lotteryPool struct {
	ID               uint32     `json:"id"`
	ResourceCategory uint32     `json:"resource_category"`
	ResourceType     uint32     `json:"resource_type"`
	ResourceNum      uint32     `json:"resource_num"`
	ItemList         [][]uint32 `json:"item_list"`
}

type lotteryItem struct {
	ID               uint32 `json:"id"`
	ResourceCategory uint32 `json:"resource_category"`
	CommodityID      uint32 `json:"commodity_id"`
	Num              uint32 `json:"num"`
}

// 补丁 95 (2026-12-11): the guardians (guardian_template, client values,
// scripts\p95_guardian_json.py). Client (TerminalGuardianPage /
// OtherworldTerminalMediator / ActivityItemPool.getGuardianGot /
// ActivityOperationCommand, static): the terminal page of 50371 picks at most
// GUARDIAN_SELECT_CNT (4) of the lottery's guardians, each only once it is got,
// and sends them as cmd 3 arg_list; the client then sets data2_list to them.
// A guardian is got when its pool has been drawn guardian_gain[2] times
// (type 1: getFetchCount, every draw of the pool) or when all the guardians of
// guardian_gain are (type 2, same pool). The boss stages read the buffs
// themselves (BossSingleActivity.GetBuffIdsByStageId: guardian_template[id].buff
// of data2_list, only on guardian_limit stages); the server only keeps the list.
// The server keeps it in data1_list (the lottery page does not read that) and
// sends it as data2_list. The drop of guardian_template is only shown by the
// temple page (displayTempleCharAward, no request) and is not paid.

const guardianSelectMax = 4 // TerminalGuardianPage.GUARDIAN_SELECT_CNT

const (
	guardianTypeLottery = 1 // ActivityItemPool.guardian_type_lottery
	guardianTypeLock    = 2 // ActivityItemPool.guardian_type_lock
)

type guardianRow struct {
	ID   uint32   `json:"id"`
	Type uint32   `json:"type"`
	Pool uint32   `json:"guardian_gain_pool"`
	Gain []uint32 `json:"guardian_gain"`
	Buff uint32   `json:"buff"`
}

var (
	lotteryPools map[uint32]lotteryPool
	lotteryItems map[uint32]lotteryItem
	lotteryOn    bool
	guardians    map[uint32]guardianRow
	guardianOn   bool
)

func loadLotteryData() error {
	on, err := gamedata.Feature(
		gamedata.Load("activity_random_award_template", &lotteryPools),
		gamedata.Load("activity_random_award_item", &lotteryItems),
	)
	lotteryOn = on && err == nil
	// the guardians are their own switch: without the table the lottery still draws
	gOn, gErr := gamedata.Feature(gamedata.Load("guardian_template", &guardians))
	guardianOn = gOn && gErr == nil
	return errors.Join(err, gErr)
}

// lotteryPoolsOf is the pools of a type 22 activity this implements, in
// config_data order; nil when a pool or a prize is missing.
func lotteryPoolsOf(config activityConfig) []uint32 {
	if !lotteryOn || config.Type != activityTypeLottery {
		return nil
	}
	ids := gamedata.IDs(config.ConfigData)
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		pool, ok := lotteryPools[id]
		if !ok || pool.ResourceNum == 0 || (pool.ResourceCategory != dropTypeResource && pool.ResourceCategory != dropTypeItem) || len(pool.ItemList) == 0 {
			return nil
		}
		for _, entry := range pool.ItemList {
			if len(entry) != 2 || lotteryItems[entry[0]].Num == 0 {
				return nil
			}
		}
	}
	return ids
}

// lotteryInfo lists the pools' draws on the wire (the stored key values fill
// them) and shows the first pool until another is picked.
func lotteryInfo(info *protobuf.ACTIVITYINFO, config activityConfig) {
	pools := lotteryPoolsOf(config)
	if pools == nil {
		return
	}
	for _, id := range pools {
		info.Date1KeyValueList = append(info.Date1KeyValueList, &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(id)})
	}
	if !slices.Contains(pools, info.GetData1()) {
		info.Data1 = proto.Uint32(pools[0])
	}
	// the guardians taken, kept in data1_list (补丁 95)
	info.Data2List, info.Data1List = info.Data1List, nil
}

// lotteryOperation answers CS_11202 of a lottery.
func (game *Game) lotteryOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	pools := lotteryPoolsOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	pool := req.GetArg1()
	if req.GetCmd() == 1 {
		pool = req.GetArg2()
	}
	ok := pools != nil && slices.Contains(pools, pool)
	if req.GetCmd() == 3 {
		ok = pools != nil && guardianOn
	}
	if ok {
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			switch req.GetCmd() {
			case 1:
				return tx.lotteryDraw(config, lotteryPools[pool], req.GetArg1(), reply)
			case 2:
				state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
				if err != nil {
					return err
				}
				state.Data1 = pool
				return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
			case 3:
				return tx.lotteryGuardians(config, pools, req.GetArgList())
			}
			return errRefused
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

// lotteryGuardians keeps the guardians picked (cmd 3): at most 4, none twice,
// each of a pool of this lottery and got. An empty list takes them all off.
func (tx *Tx) lotteryGuardians(config activityConfig, pools []uint32, ids []uint32) error {
	if len(ids) > guardianSelectMax {
		return errRefused
	}
	rows, err := tx.ListActivityKeyValues(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	fetched := lotteryFetched(rows, config, pools)
	for i, id := range ids {
		if slices.Contains(ids[:i], id) || !guardianGot(id, pools, fetched, 0) {
			return errRefused
		}
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	state.Data1List = slices.Clone(ids)
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// lotteryFetched is getFetchCount of each pool: every draw of the pool, the
// sum of its drawn rows.
func lotteryFetched(rows []db.CommanderActivityKeyValue, config activityConfig, pools []uint32) map[uint32]uint32 {
	fetched := map[uint32]uint32{}
	for _, row := range rows {
		if row.ActivityID == config.ID && slices.Contains(pools, row.ListKey) {
			fetched[row.ListKey] += row.Value
		}
	}
	return fetched
}

// guardiansGot counts the lottery's guardians got: 解锁守护神数量, task
// sub_type 419 (19887 / 25187, absolute; 补丁 96).
func guardiansGot(pools []uint32, fetched map[uint32]uint32) uint32 {
	var n uint32
	for id, row := range guardians {
		if slices.Contains(pools, row.Pool) && guardianGot(id, pools, fetched, 0) {
			n++
		}
	}
	return n
}

// guardianTaskProgress is a 419 task's progress on the task page (补丁 96):
// the guardians got in the lotteries running at now, the most of them
// (target_id 0 names no lottery). Counted from the draws rather than from
// the events, so guardians got before the task page opened count too.
func guardianTaskProgress(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) (uint32, error) {
	if !guardianOn {
		return 0, nil
	}
	var rows []db.CommanderActivityKeyValue
	var best uint32
	loaded := false
	for _, config := range activitySnapshot().configs {
		pools := lotteryPoolsOf(config)
		if pools == nil || !config.Time.Open(now) {
			continue
		}
		if !loaded {
			var err error
			if rows, err = queries.ListActivityKeyValues(ctx, commanderID); err != nil {
				return 0, err
			}
			loaded = true
		}
		best = max(best, guardiansGot(pools, lotteryFetched(rows, config, pools)))
	}
	return best, nil
}

// guardianGot is ActivityItemPool.getGuardianGot: a type 1 guardian once its
// pool is drawn guardian_gain[2] times, a type 2 once all of guardian_gain
// (guardians of the same pool) are got.
func guardianGot(id uint32, pools []uint32, fetched map[uint32]uint32, depth int) bool {
	row, ok := guardians[id]
	if !ok || depth > 2 || !slices.Contains(pools, row.Pool) {
		return false
	}
	switch row.Type {
	case guardianTypeLottery:
		return len(row.Gain) == 2 && row.Gain[1] <= fetched[row.Pool]
	case guardianTypeLock:
		if len(row.Gain) == 0 {
			return false
		}
		for _, sub := range row.Gain {
			if guardians[sub].Pool != row.Pool || !guardianGot(sub, pools, fetched, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}

// lotteryDraw takes n slips out of the pool, one after the other, each of the
// slips left being as likely as another.
func (tx *Tx) lotteryDraw(config activityConfig, pool lotteryPool, n uint32, reply *protobuf.SC_11203) error {
	rows, err := tx.ListActivityKeyValues(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	left := map[uint32]uint32{}
	var total uint32
	for _, entry := range pool.ItemList {
		left[entry[0]] = entry[1]
		total += entry[1]
	}
	for _, row := range rows {
		if row.ActivityID == config.ID && row.ListKey == pool.ID {
			if _, ok := left[row.ItemKey]; ok {
				taken := min(row.Value, left[row.ItemKey])
				left[row.ItemKey] -= taken
				total -= taken
			}
		}
	}
	if n == 0 || n > total {
		return errRefused
	}
	cost := pool.ResourceNum * n
	if pool.ResourceCategory == dropTypeResource {
		err = tx.SpendResource(pool.ResourceType, cost)
	} else {
		err = tx.SpendItem(pool.ResourceType, cost)
	}
	if err != nil {
		return err
	}
	drawn := map[uint32]uint32{}
	for range n {
		pick := rand.Uint32N(total)
		for _, entry := range pool.ItemList {
			if pick < left[entry[0]] {
				left[entry[0]]--
				drawn[entry[0]]++
				reply.Number = append(reply.Number, entry[0])
				item := lotteryItems[entry[0]]
				reply.AwardList = append(reply.AwardList, dropInfo(item.ResourceCategory, item.CommodityID, item.Num))
				break
			}
			pick -= left[entry[0]]
		}
		total--
	}
	for _, entry := range pool.ItemList {
		if count := drawn[entry[0]]; count != 0 {
			if err := tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
				CommanderID: tx.commanderID, ActivityID: config.ID, ListKey: pool.ID, ItemKey: entry[0], Value: count,
			}); err != nil {
				return err
			}
		}
	}
	// the guardians got with these draws (task sub_type 419; 补丁 96)
	if guardianOn {
		pools := lotteryPoolsOf(config)
		fetched := lotteryFetched(rows, config, pools)
		fetched[pool.ID] += n
		tx.event(TaskEvent{SubType: TaskSubGuardianGot, Count: guardiansGot(pools, fetched)})
	}
	return tx.grantDrops(reply.AwardList)
}

// 补丁 64 gave lotteryCoinsPerBoss (100, self-made) coins per boss of any
// chapter while a lottery ran. 补丁 71 (2026-12-10) takes that out: the wiki
// (碧蓝海事局从零开始的魔王讨伐之旅活动专题) gives the coins (player_resource 625)
// only from the 魔王城 stage of the 作战模式 (once a day, 300 coins with 450
// 冒险经验值; that stage is the type 111 page 5260 / 50371, which the server does
// not serve yet) and from the tasks (taskdata.go now pays their [2, 65816]
// as the resource; the commissions: activitysingleevent.go).
