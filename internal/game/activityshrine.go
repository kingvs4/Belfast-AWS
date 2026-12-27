package game

import (
	"context"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 90 (2026-12-11, D142 队列第 3 项): ACTIVITY_TYPE_SHRINE (63), the New
// Year shrine pages 5142 (NewYearShrinePage2024), 5720 (NewYearShrinePage2025)
// and 50298 (WinterFestival2025ShrinePage).
//
// Client (static):
//   - data1 > 0 is the award taken, data2 the wishes made, data3 the start
//     (dayFromStart = DiffDay(data3, now) + 1); both pages need 7 days and 7
//     wishes (NewYearShrinePage.MAX_COUNT 7; the 2025 page's maxDay is its
//     config_id, 7 for 50298) and then send CS_11202 cmd 1;
//     ActivityOperationCommand sets data1 = 1.
//   - a wish is the shipgirls' wish mini game (type 5, Shrine2022View /
//     WinterFestival2025ShrineView): its op 2 (save) done, the view adds 1 to
//     data2 of the running type 63 activity (Shrine2022View.OnSendMiniGameOPDone).
//     So miniGameSpecialOp counts it here.
//
// The award (wiki, item_data_statistics): 7 wishes give the 7-choose-1
// invitation of the year, one: 5142 (2023-12-21, 星海逐光) 60457 年贺状
// (usage 2301-2307), 5720 (2024-12-19, 星光下的余晖) 60519 年贺状(2025)
// (2801-2807), 50298 (2025-12-25, 响彻于天穹之音) 60565 心愿卡(2026)
// (3031-3037); the wiki's 7 choosable ships match each invitation's.

const (
	activityTypeShrine = 63
	shrineDays         = 7
)

var shrineAwards = map[uint32]uint32{5142: 60457, 5720: 60519, 50298: 60565}

// shrineAward is the invitation a shrine page gives, false when the activity
// isn't one this serves.
func shrineAward(config activityConfig) (uint32, bool) {
	if config.Type != activityTypeShrine {
		return 0, false
	}
	item, ok := shrineAwards[config.ID]
	return item, ok
}

// recordShrineWish adds a wish (data2 + 1) to the running shrine pages, as the
// client does after a shipgirls' wish.
func (tx *Tx) recordShrineWish(now time.Time) error {
	configs := activitySnapshot().configs
	var ids []uint32
	for id, config := range configs {
		if _, ok := shrineAward(config); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, id, now)
		if err != nil {
			return err
		}
		if !running {
			continue
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, configs[id])
		if err != nil {
			return err
		}
		if state.Data2 < ^uint32(0) {
			state.Data2++
		}
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
	}
	return nil
}

// shrineOperation answers CS_11202 of a shrine page.
func (game *Game) shrineOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	drops, err := game.shrineApply(client, config, req, time.Now())
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil), AwardList: drops})
}

// shrineApply is shrineOperation without the reply: cmd 1 takes the award once
// 7 days and 7 wishes are reached.
func (game *Game) shrineApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	item, ok := shrineAward(config)
	if !ok || req.GetCmd() != 1 {
		return nil, errRefused
	}
	var drops []*protobuf.DROPINFO
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		days := uint32(shrineDays) // data3 = 0: the client's day count is huge
		if state.Data3 != 0 {
			days = activityDayIndex(time.Unix(int64(state.Data3), 0), now)
		}
		if state.Data1 != 0 || days < shrineDays || state.Data2 < shrineDays {
			return errRefused
		}
		state.Data1 = 1
		drops = configDrops([][]uint32{{dropTypeItem, item, 1}})
		if err := tx.grantDrops(drops); err != nil {
			return err
		}
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
	if err != nil {
		return nil, err
	}
	return drops, nil
}
