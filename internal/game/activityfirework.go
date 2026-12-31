package game

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 49 (2026-12-08): ACTIVITY_TYPE_FIREWORK (92, 5186 "飞彩迎新春") and its
// PT page (74, 5185, activity_event_pt type 6).
//
// Client, static (ActivityOperationCommand, drop.lua virtual_type 25,
// FireworkPanel2024Layer, activity.lua): config_data = {?, {resource, cost},
// {the fireworks, virtual items of virtual_type 25 whose link_id is the PT
// page}}. data1 is the fireworks still to unlock (the page's red dot is
// data1 > 0 and the resource held >= cost), data1_list the unlocked ones.
// CS_11202 cmd 1 arg1 = a firework: data1 - 1, the firework joins data1_list,
// the cost (350 of resource 391, "feicaizhixing2024_pt") comes off the
// wallet, and the PT page the firework links to (link_id) gets data1 + 1.
// A firework a reward gives (drop.lua [25]) does the same without the cost.
// The PT page counts the fireworks unlocked: its thresholds (2, 4 ... 14) are
// claimed with the usual CS_11202 cmd 1 / 4 (activityptbuff.go).
// 补丁 78 (2026-12-11): data1 is NOT the fireworks left but the makes left:
// FireworksPtPage:OnUnlockClick refuses a firework still on the page when
// data1 <= 0 with activity_yanhua_tip6 "今日制作次数已用完~", and the page
// counts the fireworks from data1_list, not data1. The wiki (碧蓝海事局2024东煌
// 春节活动专题, 飞彩迎新春): "2月5日为止，每日00:00 将获得2次烟花制作次数，该次数
// 可累计"; config_data[1] is that 2 (perDay), and 14 fireworks / 2 is the 7 days
// to 2月5日. So data1 = min(day x perDay, fireworks) - fireworks held (made or
// given: the client takes one off data1 for either). Resource 391 drops from
// the main line bosses (fireworkDrops) and, since 补丁 82, from a won normal
// stage of the 限时特别演习 (system 8, settled by 补丁 81): 简单 20 / 普通 25 /
// 困难 30, EX none (fireworkActBossDrops).

const (
	activityTypeFirework = 92
	virtualTypeFirework  = 25
	ptKindFireworkCount  = 6
)

type fireworkRule struct {
	resource, cost uint32
	perDay         uint32 // config_data[1]: makes a day; 0 = no daily limit
	all            []uint32
}

func fireworkRuleOf(config activityConfig) (fireworkRule, bool) {
	if config.Type != activityTypeFirework {
		return fireworkRule{}, false
	}
	var data []json.RawMessage
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) < 3 {
		return fireworkRule{}, false
	}
	var cost, all []uint32
	if json.Unmarshal(data[1], &cost) != nil || len(cost) != 2 || cost[0] == 0 || json.Unmarshal(data[2], &all) != nil || len(all) == 0 {
		return fireworkRule{}, false
	}
	var perDay uint32
	_ = json.Unmarshal(data[0], &perDay) // unreadable: 0, no daily limit
	return fireworkRule{resource: cost[0], cost: cost[1], perDay: perDay, all: all}, true
}

// fireworkLinkedPT is the id of the PT page a type 74 row names in
// config_client.fireworkActID (the firework activity it counts), 0 if none.
func fireworkActOfPT(config activityConfig) uint32 {
	var client struct {
		Firework uint32 `json:"fireworkActID"`
	}
	if config.Type != activityTypePTBuff || json.Unmarshal(config.ConfigClient, &client) != nil {
		return 0
	}
	return client.Firework
}

// fireworkProject sets a firework page's data1 to the makes left
// (fireworkTimes), the activity's start being manualSignStart's.
func fireworkProject(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig, state *db.CommanderActivity, now time.Time) error {
	rule, ok := fireworkRuleOf(config)
	if !ok {
		return nil
	}
	start, err := manualSignStart(ctx, queries, commanderID, config, now)
	if err != nil {
		return err
	}
	state.Data1 = fireworkTimes(rule, state.Data1List, start, now)
	return nil
}

// fireworkTimes is the makes left: perDay a day from the activity's first day
// (activityDayIndex, day 1 = perDay), capped at the fireworks, less the
// fireworks held. A rule with no perDay has no daily limit.
func fireworkTimes(rule fireworkRule, held []uint32, start, now time.Time) uint32 {
	used := 0
	for _, id := range rule.all {
		if slices.Contains(held, id) {
			used++
		}
	}
	granted := len(rule.all)
	if rule.perDay > 0 {
		granted = min(int(activityDayIndex(start, now))*int(rule.perDay), len(rule.all))
	}
	if granted <= used {
		return 0
	}
	return uint32(granted - used)
}

// unlockFirework adds a firework to the running firework activity that lists
// it and counts it on the PT page it links to. paid is whether the cost comes
// off the wallet.
func (tx *Tx) unlockFirework(item uint32, paid bool, now time.Time) error {
	running, err := tx.runningLoveActivities(activityTypeFirework, now)
	if err != nil {
		return err
	}
	for _, config := range running {
		rule, ok := fireworkRuleOf(config)
		if !ok || !slices.Contains(rule.all, item) {
			continue
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		if slices.Contains(state.Data1List, item) {
			if !paid {
				return nil // a reward of one already held
			}
			return errRefused
		}
		if paid {
			start, err := manualSignStart(tx.ctx, tx.Queries, tx.commanderID, config, now)
			if err != nil {
				return err
			}
			if fireworkTimes(rule, state.Data1List, start, now) == 0 {
				return errRefused // 今日制作次数已用完 (activity_yanhua_tip6)
			}
			if err := tx.SpendResource(rule.resource, rule.cost); err != nil {
				return err
			}
		}
		state.Data1List = append(state.Data1List, item)
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
		if link := vitemLinks[item].LinkID; link > 0 {
			ptConfig := activitySnapshot().configs[link]
			if running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, link, now); err != nil {
				return err
			} else if ptConfig.ID != 0 && running {
				ptState, err := activityState(tx.ctx, tx.Queries, tx.commanderID, ptConfig)
				if err != nil {
					return err
				}
				ptState.Data1++
				return tx.SaveActivity(tx.ctx, db.SaveActivityParams(ptState))
			}
		}
		return nil
	}
	return errRefused
}

func (game *Game) fireworkOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	rule, ok := fireworkRuleOf(config)
	if !ok || req.GetCmd() != 1 || !slices.Contains(rule.all, req.GetArg1()) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.unlockFirework(req.GetArg1(), true, time.Now())
	})
	if refused(err) || err == ErrNotEnough {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

// fireworkChapterStars is the wiki's 飞彩之星掉落 of a main line chapter:
// 第三章 70 ... 第十五章 190 (ten more a chapter), none elsewhere. The page says
// "第3章及之后的主线关卡" without specifying a mode. Hard mode uses the same drops by assumption.
// The IDs start at 301 for normal and 10301 for hard (puzzleConnectMainChapter).
func fireworkChapterStars(chapter uint32) uint32 {
	var n uint32
	switch {
	case chapter < 10000:
		n = chapter / 100
	case chapter < 20000:
		n = (chapter % 10000) / 100
	default:
		return 0
	}
	if n < 3 || n > 15 {
		return 0
	}
	return 40 + 10*n // 第三章 70
}

// fireworkDrops adds the 飞彩之星 of a beaten main line chapter boss to the
// settlement's drops, once per running firework activity.
func (tx *Tx) fireworkDrops(drops []*protobuf.DROPINFO, chapter uint32, now time.Time) ([]*protobuf.DROPINFO, error) {
	stars := fireworkChapterStars(chapter)
	if stars == 0 {
		return drops, nil
	}
	running, err := tx.runningLoveActivities(activityTypeFirework, now)
	if err != nil {
		return drops, err
	}
	for _, config := range running {
		if rule, ok := fireworkRuleOf(config); ok {
			drops = mergeDrop(drops, dropTypeResource, rule.resource, stars)
		}
	}
	return drops, nil
}

// fireworkActBossStars is the 飞彩之星 a won boss battle normal stage gives, by
// its place in normal_expedition. 补丁 82, wiki (碧蓝海事局2024东煌春节活动专题,
// 飞彩迎新春): "通关 第3章及之后的主线关卡、限时特别演习 可获得「飞彩之星」",
// 飞彩之星掉落 简单 20、普通 25、困难 30、EX (empty). No table links the
// fireworks (5186) to its 演习 (5178): any running firework activity gives
// them, following the same assumption as fireworkDrops.
var fireworkActBossStars = []uint32{20, 25, 30}

// fireworkActBossDrops adds the 飞彩之星 of a won boss battle normal stage
// (finishActBoss) to the settlement's drops, once per running firework activity.
func (tx *Tx) fireworkActBossDrops(drops []*protobuf.DROPINFO, index int, now time.Time) ([]*protobuf.DROPINFO, error) {
	if index < 0 || index >= len(fireworkActBossStars) {
		return drops, nil
	}
	running, err := tx.runningLoveActivities(activityTypeFirework, now)
	if err != nil {
		return drops, err
	}
	for _, config := range running {
		if rule, ok := fireworkRuleOf(config); ok {
			drops = mergeDrop(drops, dropTypeResource, rule.resource, fireworkActBossStars[index])
		}
	}
	return drops, nil
}
