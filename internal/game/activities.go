package game

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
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

// ActivityConst.ACTIVITY_TYPE_* belfast operates (CS_11202)
const (
	activityType7DaysLogin = 3
	activityTypeMonthSign  = 6
	activityTypeTaskList   = 18
)

// ActivityConst.ACTIVITY_TYPE_* whose new commander data isn't all zeros
const (
	activityTypePTBuff          = 74  // data2 is the event start
	activityTypeIslandDrawAward = 800 // DrawAwardActivity reads data1KeyValueList[1]
)

// ActivityConst.ACTIVITY_TYPE_MILITARY_EXERCISE: always running, a new
// season every exerciseSeasonLength (its activity_template timer is a 2017
// one); data1 is the season start. Like activityTypeMonthSign, its
// ACTIVITYINFO is computed by the server.
const activityTypeMilitaryExercise = 7

// activityPTItems maps an activity to the virtual item its points are kept in.
// The client reads Activity.data1 as the activity's PT (it shows it on the PT
// page and checks it before an exchange), and nothing on the server ever
// increments that field, so the activity list fills it from the item the
// commander holds instead.
var activityPTItems = map[uint32]uint32{
	1000141: 221017, // 响彻于天穹之音: 理事会PT（积分页）
	1000157: 221017, // 响彻于天穹之音: 理事会PT（兑换页读的是 PT_ACT_UR）
}

// alwaysCountdownTypes are the always-open activities whose client page shows
// a countdown of ACTIVITYINFO.stop_time (NewServerCarnivalScene:updateTime,
// NewServerMainPage:updateTime, view/activity/newservercarnival): ACTIVITY_TYPE_
// NEWSERVER_TASK / SHOP / GIFT / BUILD. Activity:isEnd reads stop_time 0 as
// never ending, but those pages subtract it from the server time without
// looking, so 0 shows "-20793 days". The other always-open activities'
// pages (day7loginpage, levelawardpage, monthsignpage, the PT pages...) read
// no stop_time and keep 0.
var alwaysCountdownTypes = map[uint32]bool{
	activityTypeNewServerTasks: true,
	activityTypeNewServerShop:  true,
	84:                         true, // ACTIVITY_TYPE_NEWSERVER_GIFT
	85:                         true, // ACTIVITY_TYPE_NEWSERVER_BUILD
}

// alwaysCountdownStop is the stop_time to send for config: stop, but for an
// always-open activity of alwaysCountdownTypes that has none, the last second
// of 2037 (server time; a 32-bit client clock still reads it), a countdown
// that never runs out and never goes negative. Activity.isEnd stays false.
func alwaysCountdownStop(config activityConfig, stop uint32) uint32 {
	if stop != 0 || !config.Time.Always || !alwaysCountdownTypes[config.Type] {
		return stop
	}
	return uint32(time.Date(2037, 12, 31, 23, 59, 59, 0, gamedata.Zone()).Unix())
}

// openActivities are the activities running at now: activity_template rows
// whose time is "always" or a timer containing now, and the exercise season.
func openActivities(now time.Time) []activityConfig {
	var open []activityConfig
	for _, config := range activitySnapshot().configs {
		if config.Time.Open(now) || config.Type == activityTypeMilitaryExercise {
			open = append(open, config)
		}
	}
	slices.SortFunc(open, func(a, b activityConfig) int { return cmp.Compare(a.ID, b.ID) })
	return open
}

// openActivity is activity id's config, if it runs at now.
func openActivity(id uint32, now time.Time) (activityConfig, bool) {
	config, ok := activitySnapshot().configs[id]
	return config, ok && (config.Time.Open(now) || config.Type == activityTypeMilitaryExercise)
}

// newActivityState is what a new commander's ACTIVITYINFO of an activity
// holds: Activity.lua reads every missing field as 0, so only the types that
// start elsewhere set anything.
func newActivityState(config activityConfig) db.CommanderActivity {
	return newActivityStateAt(config, config.Time.Start)
}

// newActivityStateAt is newActivityState for an activity that starts at
// startTime rather than at its activity_template time (a replayed
// mini-event, a Capsule Rerun's activities).
func newActivityStateAt(config activityConfig, startTime time.Time) db.CommanderActivity {
	state := db.CommanderActivity{ActivityID: config.ID}
	start := uint32(0)
	if !startTime.IsZero() {
		start = uint32(startTime.Unix())
	}
	switch config.Type {
	case activityTypeTaskList, activityTypeAirFight:
		state.Data1 = start
		if config.Type == activityTypeTaskList && start != 0 && len(taskListDays(config)) > 0 {
			state.Data3 = 1
		}
	case activityTypeCollectionEvent, activityTypeTurntable:
		state.Data1 = start
	case activityTypeShrine:
		state.Data3 = start
	case activityTypePTBuff, activityTypePTBuffMark2:
		state.Data2 = start
	}
	return state
}

// activity_7_day_sign row: front_drops is the drop of each day of the 7-day
// login
type sevenDaySignConfig struct {
	FrontDrops [][]uint32 `json:"front_drops"`
}

var sevenDaySignConfigs map[uint32]sevenDaySignConfig

// activityState is the stored state of an activity, or the one a new
// commander starts with.
func activityState(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (db.CommanderActivity, error) {
	row, err := queries.GetActivity(ctx, db.GetActivityParams{CommanderID: commanderID, ActivityID: config.ID})
	if errors.Is(err, sql.ErrNoRows) {
		row, err = newActivityState(config), nil
		row.CommanderID = commanderID
	}
	return row, err
}

// monthSignState resets the monthly sign-in when the month changed: data1
// and data2 are the year and month signed in, data3 the re-signs, data1_list
// the days signed.
func monthSignState(state db.CommanderActivity, now time.Time) db.CommanderActivity {
	local := now.In(gamedata.Zone())
	if state.Data1 != uint32(local.Year()) || state.Data2 != uint32(local.Month()) {
		state.Data1, state.Data2, state.Data3, state.Data1List = uint32(local.Year()), uint32(local.Month()), 0, nil
	}
	return state
}

// activityList is SC_11200, ActivityProxy's activities: the ones running at
// their activity_template time, then the ones the commander runs at their
// own (commanderActivities).
func (game *Game) activityList(ctx context.Context, commander db.Commander) (*protobuf.SC_11200, error) {
	rows, err := game.DB.ListActivities(ctx, commander.ID)
	if err != nil {
		return nil, err
	}
	stored := make(map[uint32]db.CommanderActivity, len(rows))
	for _, row := range rows {
		stored[row.ActivityID] = row
	}
	fleets, err := activityFleets(ctx, game.DB.Queries, commander.ID)
	if err != nil {
		return nil, err
	}
	keyValues, err := activityKeyValues(ctx, game.DB.Queries, commander.ID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	own, err := commanderActivities(ctx, game.DB.Queries, commander.ID, now)
	if err != nil {
		return nil, err
	}
	configs := openActivities(now)
	listed := make(map[uint32]bool, len(configs))
	for _, config := range configs {
		listed[config.ID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(own)) {
		if config, ok := activitySnapshot().configs[id]; ok && !listed[id] {
			configs = append(configs, config)
		}
	}
	reply := &protobuf.SC_11200{}
	for _, config := range configs {
		state, ok := stored[config.ID]
		if !ok {
			state = newActivityState(config)
		}
		stopTime := uint32(0)
		if !config.Time.End.IsZero() {
			stopTime = uint32(config.Time.End.Unix())
		}
		if stop, ok := own[config.ID]; ok && !listed[config.ID] {
			stopTime = stop
		}
		// an always-open activity has no end: 0 is what the client reads as
		// never-ending, but a countdown page subtracts it blindly (D P7)
		stopTime = alwaysCountdownStop(config, stopTime)
		switch config.Type {
		case activityTypeMilitaryExercise:
			start := periodStart(now, exerciseSeasonLength)
			stopTime, state.Data1 = uint32(start.Add(exerciseSeasonLength).Unix()-1), uint32(start.Unix())
		case activityTypeMonthSign:
			state = monthSignState(state, now)
		case activityTypeTaskList:
			days := taskListDays(config)
			open := taskListOpenDays(len(days), state.Data1, now)
			if state.Data3, err = taskListDisplayDay(ctx, game.DB.Queries, commander.ID, days, open); err != nil {
				return nil, err
			}
		}
		// 活动积分活动（如 1000141 理事会PT）没有单独的累加入口：客户端读的是活动
		// 的 data1 来显示积分、判断兑换够不够。这里把玩家持有的对应虚拟道具数量
		// 填进 data1，积分页和兑换页才拿得到真实进度。
		if ptItem, ok := activityPTItems[config.ID]; ok {
			if amount, err := game.DB.Queries.GetVirtualItem(ctx, db.GetVirtualItemParams{
				CommanderID: commander.ID, ItemID: ptItem,
			}); err == nil {
				state.Data1 = amount
			}
		}
		if amount, ok := game.activityPTData4(ctx, commander.ID, config); ok {
			state.Data4 = amount
		}
		if pt, ok := ptMark2Config(config); ok {
			if state.Data1, err = ptMark2Total(ctx, game.DB.Queries, commander.ID, stored[config.ID], pt.PT); err != nil {
				return nil, err
			}
		}
		// a build ticket activity's data1 is the tickets held (BuildShipPoolsPage
		// reads it), the wallet being the one source of truth (A3)
		if amount, ok, err := buildTicketBalance(ctx, game.DB.Queries, commander.ID, config); err != nil {
			return nil, err
		} else if ok {
			state.Data1 = amount
		}
		// a grafting activity shows its construction's draws and exchanges (A12)
		if data1, data2, ok, err := graftingProjection(ctx, game.DB.Queries, commander.ID, config); err != nil {
			return nil, err
		} else if ok {
			state.Data1, state.Data2 = data1, data2
		}
		// a hot spring page's data2 is the coin held (activityspring.go)
		if coin, ok, err := springCoinBalance(ctx, game.DB.Queries, commander.ID, config); err != nil {
			return nil, err
		} else if ok {
			state.Data2 = coin
		}
		// a skin coupon activity's data1 is the coupons the commander has had (activitycoupon.go)
		if held, ok, err := couponHeld(ctx, game.DB.Queries, commander.ID, config); err != nil {
			return nil, err
		} else if ok {
			state.Data1 = held
		}
		// a castle page's data2 is the dice held (activitycastle.go)
		if dice, ok, err := castleDiceHeld(ctx, game.DB.Queries, commander.ID, config); err != nil {
			return nil, err
		} else if ok {
			state.Data2 = dice
		}
		// a vote stage's data1 is the vote tickets held (activityvote.go, 补丁 83)
		if held, ok, err := voteTicketsHeld(ctx, game.DB.Queries, commander.ID, config); err != nil {
			return nil, err
		} else if ok {
			state.Data1 = held
		}
		// a firework page's data1 is the fireworks it can still make (activityfirework.go, 补丁 78)
		if err := fireworkProject(ctx, game.DB.Queries, commander.ID, config, &state, now); err != nil {
			return nil, err
		}
		// a ninja training page's PT, attribute levels and phases taken (activityninjatrain.go)
		ninjaPhases, ninjaOn, err := ninjaProject(ctx, game.DB.Queries, commander.ID, config, &state)
		if err != nil {
			return nil, err
		}
		// a Valentine invitation shows the default invitee until one is picked (activityloveletter.go)
		if config.Type == activityTypeLoveLetterUp && state.Data1 == 0 {
			if state.Data1, err = loveDefaultGroup(ctx, game.DB.Queries, commander); err != nil {
				return nil, err
			}
		}
		if config.Type == activityTypeCruise {
			if state.Data1, err = cruiseActivityPT(ctx, game.DB.Queries, commander.ID, state); err != nil {
				return nil, err
			}
		}
		// the avatar frame page reads its progress from the activity's own
		// data1 (CoreNewFrameTemplatePage.OnUpdateFlush); the server keeps it
		// as the held pt_id counter, see avatarFrameProgress (D P2)
		if frame, ok := avatarFrameEvents[config.ConfigID]; ok && config.Type == activityTypePTOther {
			if state.Data1, err = avatarFrameProgress(ctx, game.DB.Queries, commander.ID, config, frame, state); err != nil {
				return nil, err
			}
		}
		info := activityInfo(config, state, stopTime, fleets[config.ID])
		// an activity commission's sent one (activitycollectionevent.go, 补丁 87)
		if config.Type == activityTypeCollectionEvent {
			if info.CollectionList, err = collectionEventList(ctx, game.DB.Queries, commander.ID, config); err != nil {
				return nil, err
			}
		}
		if ninjaOn {
			info.Data2List = ninjaPhases
		}
		// an activity shop's purchases: ActivityShop.Ctor reads the bought
		// goods from data1_list and how many of each from data2_list (D P1)
		if config.Type == activityTypeShop || config.Type == activityTypeShopSelectable {
			if info.Data1List, info.Data2List, err = activityShopPurchases(ctx, game.DB.Queries, commander.ID, config.ID); err != nil {
				return nil, err
			}
		}
		if config.Type == activityTypeCityRebuild {
			if info.Date1KeyValueList, err = cityRebuildBag(ctx, game.DB.Queries, commander.ID, config.ID); err != nil {
				return nil, err
			}
		}
		for _, list := range info.Date1KeyValueList {
			if values, ok := keyValues[config.ID][list.GetKey()]; ok {
				list.ValueList = values
			}
		}
		if config.Type == activityTypeIslandDrawAward {
			info.Data2List = islandDrawClaims(keyValues[config.ID])
		}
		// a town's exp, level, workplaces, slots and settled gold (activitytown.go, 补丁 97)
		townInfo(info, config, state, keyValues[config.ID], now)
		// a TOWN2's workplaces, slots, gold, 元宝 and gold ever got (activitytown2.go, 补丁 98)
		town2Info(info, config, state, keyValues[config.ID], now)
		if config.Type == activityTypeCruise || config.Type == activityTypePtHei5 {
			info.Data2List = cruisePayClaims(keyValues[config.ID])
		}
		reply.ActivityList = append(reply.ActivityList, info)
	}
	// ActivityProxy.addVitemById needs a virtual bag for virtual_type=0.
	// 4966 holds the default bag when no global or commander activity does.
	if !slices.ContainsFunc(configs, func(config activityConfig) bool { return config.Type == activityTypeVirtualBag }) {
		bag := activityConfig{ID: 4966, Type: activityTypeVirtualBag}
		reply.ActivityList = append(reply.ActivityList, activityInfo(bag, db.CommanderActivity{}, 0, nil))
	}
	return reply, nil
}

// activityInfo is an activity as ActivityProxy takes it (Activity.Create):
// its stored state, when it ends (0 never) and its fleets.
func activityInfo(config activityConfig, state db.CommanderActivity, stopTime uint32, fleets []*protobuf.GROUPINFO_P11) *protobuf.ACTIVITYINFO {
	info := &protobuf.ACTIVITYINFO{
		Id:        proto.Uint32(config.ID),
		StopTime:  proto.Uint32(stopTime),
		Data1:     proto.Uint32(state.Data1),
		Data2:     proto.Uint32(state.Data2),
		Data3:     proto.Uint32(state.Data3),
		Data4:     proto.Uint32(state.Data4),
		Data1List: state.Data1List,
		GroupList: fleets,
	}
	if state.StrData1 != "" {
		info.StrData1 = proto.String(state.StrData1)
	}
	if config.Type == activityTypeIslandDrawAward || config.Type == activityTypeVirtualBag || config.Type == activityTypeHolidayVilla { // 125: 补丁 94
		info.Date1KeyValueList = []*protobuf.KEYVALUELIST_P11{{Key: proto.Uint32(1)}}
	}
	// a boss battle's lists 1 and 2 (ActivityProxy:InitActivityBossData
	// indexes them unchecked) are filled by actBossInfo below
	strongholdInfo(info, config)                     // a stronghold page's claimed rewards (activitystronghold.go)
	puzzleInfo(info, config, state)                  // a puzzle's activated / hinted pieces (activitypuzzle.go)
	manualSignInfo(info, config, state)              // a manual sign-in's drops taken (activitysign.go)
	bossRushInfo(info, config, state)                // a boss rush's cleared series (bossrush.go)
	clueInfo(info, config, state)                    // a clue map's won stages (activityclue.go)
	puzzleConnectInfo(info, config, state)           // a connect puzzle's solved / done orders (activitypuzzleconnect.go)
	cardPuzzleInfo(info, config, state)              // a card puzzle's won stages (activitycardpuzzle.go)
	airFightInfo(info, config, state)                // an air fight's level progress / claimed levels (activityairfight.go)
	reversePacmanInfo(info, config, state)           // a reverse pacman's items / best times / favorability (activityreversepacman.go, 补丁 93)
	ptBuffInfo(info, config, state)                  // a PT page's trained levels / current buffs (activityptbuff.go, 补丁 88)
	turntableInfo(info, config, state)               // a turntable's data1_list with every position (activityturntable.go, 补丁 89)
	chargeAwardInfo(info, config)                    // the first charge page counts as charged (activitychargeaward.go)
	lotteryInfo(info, config)                        // a lottery's pools and the one shown (activitylottery.go)
	singleEventInfo(info, config, state, time.Now()) // the Otherworld map's commissions (activitysingleevent.go)
	monopolyInfo(info, config, state, time.Now())    // a racing board's throws, laps and ship (activitymonopoly.go)
	actBossInfo(info, config, state, time.Now())     // a boss battle's daily / bought bonus by stage (activityboss52.go)
	bossSingleInfo(info, config, state, time.Now())  // a single boss page's day wins / won stages (activitybosssingle.go)
	return info
}

// commanderActivity is activity id's config, and whether it runs at now for
// the commander: at its activity_template time or at the commander's own
// (commanderActivities).
func (game *Game) commanderActivity(ctx context.Context, commanderID, id uint32, now time.Time) (activityConfig, bool, error) {
	if config, open := openActivity(id, now); open {
		return config, true, nil
	}
	own, err := commanderActivities(ctx, game.DB.Queries, commanderID, now)
	if err != nil {
		return activityConfig{}, false, err
	}
	config, ok := activitySnapshot().configs[id]
	_, running := own[id]
	return config, ok && running, nil
}

// handleActivityOperation answers ActivityOperationCommand (CS_11202). The
// client updates the activity's data itself on success (updateActivityData),
// the server only stores it and hands out the awards: there is no SC_11201.
//   - 7-day login (cmd 1): the next day's activity_7_day_sign drop, once per
//     server day.
//   - monthly sign-in (cmd 1): activity_month_sign[month].dayN for the Nth
//     sign-in of the month, once per day.
//   - task list (cmd 1): accepts the activity's tasks.
//   - feast: FeastOpCommand's cmds, see feastOperation.
//   - island outfit draw: islandDrawOperation; the sixth anniversary
//     island and its flower field: islandOperation, flowerFieldOperation.
//
// Anything else, or a refused operation, gets result 1 (activity_op_error).
func (game *Game) handleActivityOperation(client *connection.Client, req *protobuf.CS_11202) error {
	ctx := context.Background()
	now := time.Now()
	reply := &protobuf.SC_11203{Result: result(nil)}
	config, open, err := game.commanderActivity(ctx, client.CommanderID, req.GetActivityId(), now)
	if err != nil {
		return err
	}
	if open {
		switch config.Type {
		case activityTypeRandomDailyTask:
			return game.randomDailyTaskOperation(client, config, req)
		case activityTypeBossRush:
			return game.bossRushOperation(client, config, req)
		case activityTypeBossBattleMark2:
			return game.actBossOperation(client, config, req)
		case activityTypeVote:
			return game.voteOperation(client, config, req)
		case activityTypeHotspring, activityTypeHotspring2:
			return game.springOperation(client, config, req)
		case activityTypeSkinFakePackage:
			return game.skinPackOperation(client, config, req)
		case activityTypeTimesFakePackage:
			return game.skinBoxOperation(client, config, req)
		case activityTypeFreshTecCatchup:
			return game.techCatchupOperation(client, config, req)
		case activityTypeSkinCoupon:
			return game.skinCouponOperation(client, config, req)
		case activityTypeSkinCouponCounting:
			return game.skinCouponCountingOperation(client, config, req)
		case activityTypeLoveLetterUp, activityTypeLoveLetterMail:
			return game.loveLetterOperation(client, config, req)
		case activityTypeCastle:
			return game.castleOperation(client, config, req)
		case activityTypeFirework:
			return game.fireworkOperation(client, config, req)
		case activityTypeTrain:
			return game.ninjaTrainOperation(client, config, req)
		case activityTypeStronghold:
			return game.strongholdOperation(client, config, req)
		case activityTypeBuildShip, activityTypeNewServerBuild:
			if activityBuildEnabled(config.ID) {
				return game.activityBuildOperation(client, config, req)
			}
		case activityTypeGrafting:
			return game.graftingOperation(client, config, req)
		case activityTypeFeast:
			return game.feastOperation(client, config, req)
		case activityTypeIslandDrawAward:
			return game.islandDrawOperation(client, config, req)
		case activityTypeIsland:
			return game.islandOperation(client, config, req)
		case activityTypeFlowerField:
			return game.flowerFieldOperation(client, config, req)
		case activityTypePTOther:
			return game.ptOtherOperation(client, config, req)
		case activityTypeShop, activityTypeShopSelectable:
			return game.activityShopOperation(client, config, req)
		case activityTypePTBuffMark2:
			return game.activityPTOperation(ctx, client, config, req, now)
		case activityTypePTBuff:
			return game.ptBuffOperation(ctx, client, config, req, now)
		case activityTypePuzzle:
			return game.puzzleOperation(client, config, req)
		case activityTypePuzzleConnect:
			return game.puzzleConnectOperation(client, config, req)
		case activityTypeCardPuzzle:
			return game.cardPuzzleOperation(client, config, req)
		case activityTypeAirFight:
			return game.airFightOperation(client, config, req)
		case activityTypeReversePacman: // 补丁 93 (activityreversepacman.go)
			return game.reversePacmanOperation(client, config, req)
		case activityTypeHolidayVilla: // 补丁 94 (activityholidayvilla.go)
			return game.holidayVillaOperation(client, config, req)
		case activityTypeTown: // 补丁 97 (activitytown.go)
			return game.townOperation(client, config, req, now)
		case activityTypeTown2: // 补丁 98 (activitytown2.go)
			return game.town2Operation(client, config, req, now)
		case activityTypeCollectionEvent:
			return game.collectionEventOperation(client, config, req)
		case activityTypeTurntable: // 补丁 89 (activityturntable.go)
			return game.turntableOperation(client, config, req)
		case activityTypeShrine: // 补丁 90 (activityshrine.go)
			return game.shrineOperation(client, config, req)
		case activityTypeMonopoly:
			return game.monopolyOperation(client, config, req)
		case activityTypeZuma:
			return game.zumaOperation(client, config, req)
		case activityTypeChargeAward:
			return game.chargeAwardOperation(client, config, req)
		case activityTypeLottery:
			return game.lotteryOperation(client, config, req)
		case activityTypeNPCCollection:
			return game.npcCollectionOperation(client, config, req)
		case activityTypeEventSingle:
			return game.singleEventOperation(client, config, req)
		case activityTypeManualSign:
			return game.manualSignOperation(client, config, req)
		case activityTypeBuildPray:
			if _, ok := prayPoolOf(config, 1); ok {
				return game.prayOperation(client, config, req)
			}
		case activityTypeCruise:
			if config.ID != currentCruiseID(now) {
				return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
			}
			return game.activityAwardOperation(client, config, req)
		case activityTypeLevelAward, activityTypeStoryAward, activityTypePtHei5:
			return game.activityAwardOperation(client, config, req)
		}
	}
	activityType := config.Type
	if !open || req.GetCmd() != 1 {
		activityType = 0
	}
	switch activityType {
	case activityType7DaysLogin:
		days := sevenDaySignConfigs[config.ConfigID].FrontDrops
		err = game.tx(ctx, client, func(tx *Tx) error {
			queries := tx.Queries
			state, err := activityState(ctx, queries, client.CommanderID, config)
			if err != nil {
				return err
			}
			if int(state.Data1) >= len(days) || (state.Data2 != 0 && sameServerDay(time.Unix(int64(state.Data2), 0), now)) {
				return errRefused
			}
			reply.AwardList = configDrops(days[state.Data1 : state.Data1+1])
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			state.Data1++
			state.Data2 = uint32(now.Unix())
			return queries.SaveActivity(ctx, db.SaveActivityParams(state))
		})
	case activityTypeMonthSign:
		err = game.tx(ctx, client, func(tx *Tx) error {
			queries := tx.Queries
			state, err := activityState(ctx, queries, client.CommanderID, config)
			if err != nil {
				return err
			}
			state = monthSignState(state, now)
			days := state.Data1List
			today := uint32(now.In(gamedata.Zone()).Day())
			if slices.Contains(days, today) || len(days) >= len(monthSignDrops[0]) {
				return errRefused
			}
			reply.AwardList = configDrops([][]uint32{monthSignDrops[state.Data2-1][len(days)]})
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			state.Data1List = append(days, today)
			if err := queries.SaveActivity(ctx, db.SaveActivityParams(state)); err != nil {
				return err
			}
			// the login record page counts each sign-in (activityloginrecord.go)
			return tx.recordLoginRecord(now)
		})
	case activityTypeTaskList:
		// the tasks are pushed (SC_20003) before SC_11203
		err = game.tx(ctx, client, func(tx *Tx) error {
			return tx.openTaskListDays(config, now)
		})
	default:
		err = errRefused
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// ActivityConst.ACTIVITY_TYPE_SHOP and ACTIVITY_TYPE_PT_OTHER
const (
	activityTypeShop = 14
	// ActivityConst.ACTIVITY_TYPE_SHOP_SELECTABLE: the meta shop (7104), the same
	// activity_shop_template goods and purchases as a type 14 shop; the one goods
	// where a ship is chosen (commodity_id 0) isn't served
	activityTypeShopSelectable = 119
	activityTypePTOther        = 87
)

// avatarFrameEvent is an activity_event_avatarframe row: the frame given once
// link_event's data1 reaches target.
type avatarFrameEvent struct {
	Target    uint32 `json:"target"`
	IconFrame uint32 `json:"icon_frame"`
	PtID      uint32 `json:"pt_id"`
	LinkEvent uint32 `json:"link_event"`

	// the frame's own tasks (avatarframe.go), kept raw: a row without them,
	// or with a malformed entry, simply has no tasks
	TaskLevel json.RawMessage `json:"task_level"`
	TaskShip  json.RawMessage `json:"task_ship"`
}

var (
	avatarFrameEvents map[uint32]avatarFrameEvent
	activityShopOwner map[uint32]uint32 // activity_shop_template id -> activity
)

func loadHelenaData() error {
	var shop map[uint32]struct {
		Activity uint32 `json:"activity"`
	}
	err := gamedata.LoadAll(
		gamedata.Load("activity_event_avatarframe", &avatarFrameEvents),
		gamedata.Load("activity_shop_template", &shop),
	)
	if err != nil {
		return err
	}
	activityShopOwner = make(map[uint32]uint32, len(shop))
	for id, row := range shop {
		activityShopOwner[id] = row.Activity
	}
	return nil
}

// avatarFrameProgress is the progress an avatar frame activity has: what the
// client's page shows as activity.data1 (CoreNewFrameTemplatePage.OnUpdateFlush,
// Activity.readyToAchieve) and what the claim is checked against, so both agree.
//
// In the client the frame's points are the activity's own data1, raised by
// the avatar tasks it submits itself (SubmitActiveTaskCommand adds the task's
// award_num to data1; the points are shown as the drop [8, pt_id, n]). The
// server keeps the same total as the commander's pt_id counter (any grant of
// pt_id, a GM grant included, counts), and a stored data1 or the linked
// activity's data1 still counts when it is higher.
func avatarFrameProgress(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig, frame avatarFrameEvent, state db.CommanderActivity) (uint32, error) {
	progress := state.Data1
	if link, ok := activitySnapshot().configs[frame.LinkEvent]; ok && link.ID != config.ID {
		linked, err := activityState(ctx, queries, commanderID, link)
		if err != nil {
			return 0, err
		}
		progress = linked.Data1
	}
	if frame.PtID == 0 {
		return progress, nil
	}
	held, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: frame.PtID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return max(progress, held), nil
}

// ptOtherClaim is PT_OTHER cmd 1 in a transaction: the frame and pt item once
// the frame's progress (avatarFrameProgress) reaches target, data2 marking it
// claimed.
func (tx *Tx) ptOtherClaim(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	ctx := tx.ctx
	frame, ok := avatarFrameEvents[config.ConfigID]
	if req.GetCmd() != 1 || !ok {
		return nil, errRefused
	}
	state, err := activityState(ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	if state.Data2 != 0 {
		return nil, errRefused
	}
	progress, err := avatarFrameProgress(ctx, tx.Queries, tx.commanderID, config, frame, state)
	if err != nil {
		return nil, err
	}
	if progress < frame.Target {
		return nil, errRefused
	}
	awards := []*protobuf.DROPINFO{
		dropInfo(dropTypeIconFrame, frame.IconFrame, 1),
		dropInfo(dropTypeVItem, frame.PtID, 1),
	}
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	state.Data2 = 1
	return awards, tx.SaveActivity(ctx, db.SaveActivityParams(state))
}

// ptOtherOperation answers PT_OTHER cmd 1 (ptOtherClaim).
func (game *Game) ptOtherOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) (err error) {
		reply.AwardList, err = tx.ptOtherClaim(config, req)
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

// activityShopPurchases is an activity shop's purchases as the client keeps
// them (ActivityShop.Ctor, model/vo/shop/activityshop.lua): data1_list the
// ids of the goods bought and data2_list, at the same index, how many of each
// (the SHOP branch of ActivityOperationCommand adds to both, and a shop page
// shows a goods whose num_limit is reached as bought).
//
// The purchases are the commander_month_shop_purchases rows of month 0 that
// buyActivityShopGoods writes in the transaction of the purchase, so the list
// can't disagree with what the server limits, and it covers purchases made
// before this was served. CommanderActivity has no data2_list column to keep
// them in; activity_shop_template says which activity a goods belongs to.
func activityShopPurchases(ctx context.Context, queries *db.Queries, commanderID, activity uint32) (ids, counts []uint32, err error) {
	rows, err := queries.ListMonthShopPurchases(ctx, db.ListMonthShopPurchasesParams{CommanderID: commanderID, Month: 0})
	if err != nil {
		return nil, nil, err
	}
	bought := map[uint32]uint32{}
	for _, row := range rows {
		if row.Count > 0 && activityShopOwner[row.GoodsID] == activity {
			bought[row.GoodsID] += row.Count
		}
	}
	ids = slices.Sorted(maps.Keys(bought))
	counts = make([]uint32, len(ids))
	for i, id := range ids {
		counts[i] = bought[id]
	}
	return ids, counts, nil
}

// buyActivityShopGoods is SHOP cmd 1 in a transaction: arg2 of the activity's
// activity_shop_template goods arg1, within num_limit (counted for good,
// month 0), paid and given by the server, the purchase counted in the same
// transaction (activityShopPurchases serves it back at the next login).
func (tx *Tx) buyActivityShopGoods(config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	id, count := req.GetArg1(), req.GetArg2()
	goods, ok := activityShop[id]
	if req.GetCmd() != 1 || !ok || count == 0 || count > 999 || activityShopOwner[id] != config.ID ||
		(config.Type == activityTypeShopSelectable && goods.CommodityID == 0) {
		return nil, errRefused
	}
	allowed, err := tx.activityShopLimitAllows(goods)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errRefused
	}
	left, err := tx.monthShopGoodsLeft(0, id, goods, 0, now)
	if err != nil {
		return nil, err
	}
	if count > left {
		return nil, errRefused
	}
	price := goods.ResourceNum * count
	switch goods.ResourceCategory {
	case dropTypeResource:
		err = tx.SpendShopResource(goods.ResourceType, price)
	case dropTypeItem:
		err = tx.SpendItem(goods.ResourceType, price)
	case dropTypeVItem:
		err = tx.SpendVirtualCounter(goods.ResourceType, price)
	default:
		err = errRefused
	}
	if err != nil {
		return nil, err
	}
	awards, err := tx.activityShopAwardDrops(goods, count)
	if err != nil {
		return nil, err
	}
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	if link := vitemLinks[goods.CommodityID]; goods.CommodityType == dropTypeVItem && link.VirtualType == virtualTypeNPCShip {
		if err := tx.keepLentShip(link.LinkID, now); err != nil {
			return nil, err
		}
	}
	return awards, tx.AddMonthShopPurchase(tx.ctx, db.AddMonthShopPurchaseParams{CommanderID: tx.commanderID, GoodsID: id, Month: 0, Count: count})
}

// activityShopLimitAllows enforces the client eligibility rules used by the
// 174 NPC loan exchange and META ship exchange goods.
func (tx *Tx) activityShopLimitAllows(goods activityGoods) (bool, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(goods.LimitArgs, &list); err != nil || len(list) == 0 {
		return true, nil
	}
	var first string
	if json.Unmarshal(list[0], &first) == nil {
		list = []json.RawMessage{goods.LimitArgs}
	}
	for _, raw := range list {
		var entry []json.RawMessage
		if json.Unmarshal(raw, &entry) != nil || len(entry) == 0 {
			continue
		}
		var name string
		if json.Unmarshal(entry[0], &name) == nil && name == "npc" {
			if len(entry) < 3 {
				return false, nil
			}
			var activityID, required uint32
			if json.Unmarshal(entry[1], &activityID) != nil || json.Unmarshal(entry[2], &required) != nil || required > 1 {
				return false, nil
			}
			config, ok := activitySnapshot().configs[activityID]
			if !ok || config.Type != activityTypeNPCCollection {
				return false, nil
			}
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return false, err
			}
			hasBorrowed := state.Data1 == 1 && state.Data2 != 0
			if hasBorrowed != (required == 1) {
				return false, nil
			}
			continue
		}
		var kind uint32
		if json.Unmarshal(entry[0], &kind) == nil && kind == 3 {
			if len(entry) < 3 {
				return false, nil
			}
			var metaGroup, required uint32
			if json.Unmarshal(entry[1], &metaGroup) != nil || json.Unmarshal(entry[2], &required) != nil || required > 1 {
				return false, nil
			}
			ships, err := tx.ListShipsByCommander(tx.ctx, tx.commanderID)
			if err != nil {
				return false, err
			}
			hasMeta := false
			for _, ship := range ships {
				if ship.TemplateID/10 == metaGroup {
					hasMeta = true
					break
				}
			}
			if hasMeta != (required == 1) {
				return false, nil
			}
		}
	}
	return true, nil
}

// activityShopAwardDrops applies LIMIT_ARGS_TRAN_ITEM_WHEN_FULL: pay the
// normal META material up to the ship's remaining breakout need, then return
// the configured substitute drop for excess purchases.
func (tx *Tx) activityShopAwardDrops(goods activityGoods, count uint32) ([]*protobuf.DROPINFO, error) {
	total := uint64(goods.Num) * uint64(count)
	if total > uint64(^uint32(0)) {
		return nil, errRefused
	}
	primary := uint32(total)
	var list []json.RawMessage
	if json.Unmarshal(goods.LimitArgs, &list) != nil || len(list) == 0 {
		return []*protobuf.DROPINFO{dropInfo(goods.CommodityType, goods.CommodityID, primary)}, nil
	}
	var first string
	if json.Unmarshal(list[0], &first) == nil {
		list = []json.RawMessage{goods.LimitArgs}
	}
	for _, raw := range list {
		var entry []json.RawMessage
		if json.Unmarshal(raw, &entry) != nil || len(entry) < 4 {
			continue
		}
		var kind uint32
		if json.Unmarshal(entry[0], &kind) != nil || kind != 3 {
			continue
		}
		var metaGroup uint32
		var substitute []uint32
		if json.Unmarshal(entry[1], &metaGroup) != nil || json.Unmarshal(entry[3], &substitute) != nil || len(substitute) < 3 {
			return nil, errRefused
		}
		ships, err := tx.ListShipsByCommander(tx.ctx, tx.commanderID)
		if err != nil {
			return nil, err
		}
		var ship *db.Ship
		for i := range ships {
			if ships[i].TemplateID/10 == metaGroup {
				ship = &ships[i]
				break
			}
		}
		if ship == nil {
			return nil, errRefused
		}
		remaining := uint64(0)
		seen := map[uint32]struct{}{}
		current := ship.TemplateID
		for current != 0 {
			if _, duplicate := seen[current]; duplicate {
				return nil, errRefused
			}
			seen[current] = struct{}{}
			row, ok := metaBreakouts[current]
			if !ok {
				return nil, errRefused
			}
			if row.Item1 == goods.CommodityID {
				remaining += uint64(row.Item1Num)
			}
			current = row.BreakoutID
		}
		items, err := tx.ListItems(tx.ctx, tx.commanderID)
		if err != nil {
			return nil, err
		}
		held := uint64(0)
		for _, item := range items {
			if item.ItemID == goods.CommodityID {
				held = uint64(item.Count)
				break
			}
		}
		if remaining > held {
			remaining -= held
		} else {
			remaining = 0
		}
		if total > remaining {
			primary = uint32(remaining)
			overflow := total - remaining
			if overflow*uint64(substitute[2]) > uint64(^uint32(0)) {
				return nil, errRefused
			}
			result := make([]*protobuf.DROPINFO, 0, 2)
			if primary > 0 {
				result = append(result, dropInfo(goods.CommodityType, goods.CommodityID, primary))
			}
			if overflow > 0 {
				result = append(result, dropInfo(substitute[0], substitute[1], uint32(overflow*uint64(substitute[2]))))
			}
			return result, nil
		}
	}
	return []*protobuf.DROPINFO{dropInfo(goods.CommodityType, goods.CommodityID, primary)}, nil
}

// activityShopOperation answers SHOP cmd 1 (buyActivityShopGoods).
func (game *Game) activityShopOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) (err error) {
		reply.AwardList, err = tx.buyActivityShopGoods(config, req, time.Now())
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

// taskListDays are a task list activity's config_data: the tasks of each
// day, a day being one id or a list of them.
func taskListDays(config activityConfig) [][]uint32 {
	var raw []json.RawMessage
	if json.Unmarshal(config.ConfigData, &raw) != nil {
		return nil
	}
	days := make([][]uint32, len(raw))
	for i, day := range raw {
		days[i] = gamedata.IDs(day)
	}
	return days
}

// taskListOpenDays counts from the activity's start day (data1) in server
// time. A missing start retains the always-open behavior: all days are due.
func taskListOpenDays(total int, startedAt uint32, now time.Time) int {
	if startedAt == 0 {
		return total
	}
	start := startOfDay(time.Unix(int64(startedAt), 0))
	return min(total, max(0, int(startOfDay(now).Sub(start)/day)+1))
}

// taskListDisplayDay picks the first open day with an accepted, unclaimed
// task. The page otherwise displays the last open day, or day one before
// opening. Only an activity configured with no days can display zero.
func taskListDisplayDay(ctx context.Context, queries *db.Queries, commanderID uint32, days [][]uint32, open int) (uint32, error) {
	for i, tasks := range days[:open] {
		for _, id := range tasks {
			task, err := queries.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: id})
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return 0, err
			}
			if task.SubmitTime == 0 {
				return uint32(i + 1), nil
			}
		}
	}
	return uint32(min(len(days), max(1, open))), nil
}

// openTaskListDays answers a task list's CS_11202 cmd 1: it hands out the
// open days' tasks and stores the same display day sent at login.
func (tx *Tx) openTaskListDays(config activityConfig, now time.Time) error {
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	days := taskListDays(config)
	open := taskListOpenDays(len(days), state.Data1, now)
	if open == 0 {
		return errRefused
	}
	if (config.ID == winterReturnPage || config.ID == winterLoginPage) && len(winterTaskSchedule(config)) == 0 {
		return errRefused
	}
	var due []uint32
	for _, day := range days[:open] {
		due = append(due, day...)
	}
	if config.ID == blackSunActivity {
		if len(blackSunSchedule(config)) == 0 || blackSunTaskClosed(blackSunStoryTask) {
			return errRefused
		}
		due = append(due, blackSunStoryTask)
	}
	added, err := acceptTasks(tx.ctx, tx.Queries, tx.commanderID, due, uint32(now.Unix()))
	if err != nil {
		return err
	}
	if added != nil {
		tx.push(added)
	}
	if config.ID == winterReturnPage {
		changed, err := syncWinterReturn(tx.ctx, tx.Queries, tx.commanderID, now)
		if err != nil {
			return err
		}
		if changed != nil {
			tx.push(changed)
		}
	}
	if config.ID == blackSunActivity {
		changed, err := syncBlackSunProgress(tx.ctx, tx.Queries, tx.commanderID)
		if err != nil {
			return err
		}
		if changed != nil {
			tx.push(changed)
		}
	}
	state.Data3, err = taskListDisplayDay(tx.ctx, tx.Queries, tx.commanderID, days, open)
	if err != nil {
		return err
	}
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}
