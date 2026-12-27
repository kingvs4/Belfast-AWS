package game

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// item_virtual_data_statistics virtual_type 103: a PT the client keeps in its
// link_id activity (Drop:getOwnedCount, DROP_TYPE_VITEM case 103).
const virtualTypeActivityPT = 103

// vitemLinks are the item_virtual_data_statistics rows by item id.
var vitemLinks map[uint32]struct {
	VirtualType uint32 `json:"virtual_type"`
	LinkID      uint32 `json:"link_id"`
}

// ptMark2Items maps a PT_BUFF_MARK2 (174) activity to the one virtual item
// that is its PT. The client counts what the commander owns of such an item as
// that activity's data4 (drop.lua: virtual_type 103, ACTIVITY_TYPE_PT_BUFF_MARK2
// returns data4), not data1: the Core UR exchange page (CoreURExchangeTemplatePage,
// ptCount = uptDrop:getOwnedCount()) shows data4 of PT_ACT_UR's activity, and
// a good bought with such a PT (the new server event's 66132, 8142) is
// checked against it. A link with several items is left out.
var ptMark2Items map[uint32]uint32

func loadActivityPTData() error {
	if err := gamedata.Load("item_virtual_data_statistics", &vitemLinks)(); err != nil {
		return err
	}
	linked := map[uint32][]uint32{}
	for id, item := range vitemLinks {
		if item.VirtualType == virtualTypeActivityPT && item.LinkID != 0 {
			linked[item.LinkID] = append(linked[item.LinkID], id)
		}
	}
	ptMark2Items = map[uint32]uint32{}
	for link, ids := range linked {
		if len(ids) == 1 {
			ptMark2Items[link] = ids[0]
		}
	}
	return nil
}

// activityPTData4 is what the commander owns of the PT of a PT_BUFF_MARK2
// activity, the data4 the client reads it from.
func (game *Game) activityPTData4(ctx context.Context, commanderID uint32, config activityConfig) (uint32, bool) {
	item, ok := ptMark2Items[config.ID]
	if !ok || config.Type != activityTypePTBuffMark2 {
		return 0, false
	}
	amount, err := game.DB.Queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: item})
	return amount, err == nil
}

const taskSubActivityPT = 1032 // Task.TASK_SUB_TYPE_PT_PLUS, target is the activity id

// ptMark2Config ties the cumulative total to the same currency the client adds
// to data1 and data4. Type 9 currencies only change data4 on the client.
func ptMark2Config(config activityConfig) (eventPtConfig, bool) {
	pt, ok := eventPtConfigs[config.ConfigID]
	return pt, ok && config.Type == activityTypePTBuffMark2 && pt.Type == dropTypeVItem &&
		pt.PT != 0 && ptMark2Items[config.ID] == pt.PT
}

func ptMark2Total(ctx context.Context, q *db.Queries, commanderID uint32, state db.CommanderActivity, item uint32) (uint32, error) {
	held, err := q.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: item})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	// Older saves only kept the wallet. Its balance is the recoverable minimum.
	return max(state.Data1, held), nil
}

// recordActivityPT runs before a wallet change, so the first purchase using
// a legacy wallet keeps the balance it started with as cumulative progress.
func (tx *Tx) recordActivityPT(item, earned uint32) error {
	link := vitemLinks[item]
	if link.VirtualType != virtualTypeActivityPT {
		return nil
	}
	config := activitySnapshot().configs[link.LinkID]
	pt, ok := ptMark2Config(config)
	if !ok {
		return nil
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	total, err := ptMark2Total(tx.ctx, tx.Queries, tx.commanderID, state, pt.PT)
	if err != nil {
		return err
	}
	if total > math.MaxUint32-earned {
		return errRefused
	}
	if state.Data1 == total+earned {
		return nil
	}
	state.Data1 = total + earned
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return err
	}
	if earned != 0 {
		tx.event(TaskEvent{SubType: taskSubActivityPT, Target: config.ID, Count: state.Data1})
	}
	return nil
}

// activityPTClaim handles ActivityNewPtOPCommand. Arg1 is a threshold for
// both operations. The client marks all thresholds <= arg1 taken on cmd 4,
// so any locked threshold in that range must make the whole request fail.
func (tx *Tx) activityPTClaim(config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	pt, ok := ptMark2Config(config)
	cmd, limit := req.GetCmd(), req.GetArg1()
	if !ok || pt.LinkID != 0 || (cmd != 1 && cmd != 4) || limit == 0 ||
		len(pt.Target) != len(pt.DropClient) || !slices.Contains(pt.Target, limit) {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	total, err := ptMark2Total(tx.ctx, tx.Queries, tx.commanderID, state, pt.PT)
	if err != nil {
		return nil, err
	}
	if total < limit {
		return nil, errRefused
	}
	var awards []*protobuf.DROPINFO
	for i, target := range pt.Target {
		if target > limit || (cmd == 1 && target != limit) || slices.Contains(state.Data1List, target) {
			continue
		}
		if i < len(pt.DayUnlock) && pt.DayUnlock[i] > 1 {
			start := time.Unix(int64(state.Data2), 0).In(gamedata.Zone())
			day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
			if state.Data2 == 0 || day.AddDate(0, 0, int(pt.DayUnlock[i])-1).After(now) {
				return nil, errRefused
			}
		}
		drop := pt.DropClient[i]
		if len(drop) != 3 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0 {
			return nil, errRefused
		}
		awards = append(awards, dropInfo(drop[0], drop[1], drop[2]))
		state.Data1List = append(state.Data1List, target)
	}
	if len(awards) == 0 {
		return nil, errRefused
	}
	slices.Sort(state.Data1List)
	state.Data1 = total
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return nil, err
	}
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	return awards, nil
}

func (game *Game) activityPTOperation(ctx context.Context, client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) (err error) {
		reply.AwardList, err = tx.activityPTClaim(config, req, now)
		return err
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
