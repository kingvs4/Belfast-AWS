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

// 补丁 70 (2026-12-10): ACTIVITY_TYPE_ZUMA (105), the 6th anniversary (JP)
// "度假村神秘事件调查" ball-launching minigame (4990; page SixInvitePage, game
// LaunchBall). The prizes are the wiki's (page 碧蓝海事局须臾望月抄活动专题, read
// from its HTML): see zumaGroups.
//
// config_data: [1] the 7 story rounds' drop groups (900599-900605), [2] the PT
// resource (369, 樱花符), [3] 900611 (not read by the client), [4] {the tickets
// (items 59488-59490: the three characters' tokens), the drop group of their
// extra stage (900610)}, [5] the endless mode's {score, drop group}, [6] the
// invitation's drop group (900608).
//
// Client (LaunchBallActivityMgr / ActivityOperationCommand, static): CS_11202
//   cmd 1 arg1 1 (story round) arg2 the round (1..7): needs the round to be the
//         next one (data1 + 1) and the day to have come (the client's
//         getDayIndex must be above data1: one round a day, from the activity's
//         start); data1++. Once all 7 are done a round may be played again,
//         still once a day ("每日会获得1次奖励次数"), and pays 150 PT
//   cmd 1 arg1 2 (extra stage of a character) arg2 the ticket's index in [4]
//         (1..3): the client asks only that the ticket is in the bag (it is not
//         spent); data1_list += arg2, once
//   cmd 1 arg1 3 (endless) arg2 the score: after the 7 rounds; pays each score
//         step above data2 up to the score, once each; data2 = the score
//   cmd 2: the invitation (庆典邀请函, "第7幕" of the wiki): after the 7 rounds,
//         once; data3 = 1
// The game itself runs in the client. Nothing it sends can be checked but the
// order and the day.
//
// Not stated by the page (logged in notes\自拟数值登记.md): how many 外观装备箱
// the extra stage gives (1), how many 温泉青行灯 the 9.20 round gives (the cell
// has no number: 1). Read, not stated: the generic names of the wiki's items:
// 未知教材T3 / 科技箱T4 / 未知改造图纸T3 use IDs 54006 / 54034 / 54051.
// The tech box and blueprint are drawn before the reply. 温泉手牌
// as 59486 (virtual_type 24, link 4981: the 温泉 activity's own item). The
// 庆典邀请函 is the item 60423: item_usage_invitation lists exactly the page's
// eight ships (巴尔的摩 布莱默顿 威尔士亲王 黛朵 可畏 能代 长门 扎拉) for it.
// The page lists 3000 points with 1000-2000 (150 PT), where config_data[5] puts
// it with 4000+ (group 900612, 200 PT): the page is followed.

const (
	activityTypeZuma = 105

	zumaPTResource = 369 // zuma_pt: 樱花符 (item 59487 is its icon)
	zumaBonusPT    = 150 // a round played again after the 7, once a day

	zumaRoundStory   = 1
	zumaRoundExtra   = 2
	zumaRoundEndless = 3

	zumaItemHotSpringCard = 59486  // 温泉手牌 (virtual_type 24)
	zumaItemUnknownBook   = 54006  // 未知教材T3
	zumaItemUnknownTech   = 54034  // 未知科技箱T4 ("科技箱T4")
	zumaItemUnknownDesign = 54051  // 未知改造图纸T3
	zumaItemCurry         = 50004  // 海军咖喱
	zumaItemMeowSSR       = 20013  // 喵箱SSR型
	zumaItemSkinBox       = 30348  // 外观装备箱(常世夜游)
	zumaItemInvitation    = 60423  // 庆典邀请函 (the page's eight ships)
	zumaFurnitureLantern  = 303112 // 温泉青行灯
)

type zumaDrop struct{ kind, id, number uint32 }

// zumaGroups are the drop groups config_data names (900599-900610, the ones of
// the server's own: no table has them, see notes\掉落编号-到底有没有-20261210.md).
var zumaGroups = map[uint32][]zumaDrop{
	900599: {{dropTypeResource, zumaPTResource, 150}, {dropTypeVItem, zumaItemUnknownBook, 1}, {dropTypeVItem, zumaItemHotSpringCard, 1}},      // 9.14
	900600: {{dropTypeResource, zumaPTResource, 150}, {dropTypeItem, zumaItemCurry, 5}},                                                        // 9.15
	900601: {{dropTypeResource, zumaPTResource, 150}, {dropTypeResource, 2, 300}, {dropTypeVItem, zumaItemHotSpringCard, 1}},                   // 9.16
	900602: {{dropTypeResource, zumaPTResource, 150}, {dropTypeVItem, zumaItemUnknownTech, 1}},                                                 // 9.17
	900603: {{dropTypeResource, zumaPTResource, 150}, {dropTypeItem, zumaItemMeowSSR, 1}, {dropTypeVItem, zumaItemHotSpringCard, 1}},           // 9.18
	900604: {{dropTypeResource, zumaPTResource, 150}, {dropTypeVItem, zumaItemUnknownDesign, 1}},                                               // 9.19
	900605: {{dropTypeResource, zumaPTResource, 150}, {dropTypeFurniture, zumaFurnitureLantern, 1}, {dropTypeVItem, zumaItemHotSpringCard, 1}}, // 9.20
	900610: {{dropTypeResource, zumaPTResource, 100}, {dropTypeItem, zumaItemSkinBox, 1}},                                                      // a character's extra stage
	900608: {{dropTypeItem, zumaItemInvitation, 1}},                                                                                            // the invitation
}

// zumaEndlessPT is the wiki's table of the endless mode, by score step.
var zumaEndlessPT = map[uint32]uint32{1000: 150, 1500: 150, 2000: 150, 3000: 150, 4000: 200, 5000: 200, 6000: 200, 7000: 200}

type zumaStep struct{ score, group uint32 }

// zumaSetup is a type 105 activity's config_data, when it is the one this
// implements.
type zumaSetup struct {
	rounds     []uint32
	tickets    []uint32
	extra      uint32
	steps      []zumaStep
	invitation uint32
}

func zumaOf(config activityConfig) (zumaSetup, bool) {
	var setup zumaSetup
	if config.Type != activityTypeZuma {
		return setup, false
	}
	var raw []json.RawMessage
	if json.Unmarshal(config.ConfigData, &raw) != nil || len(raw) < 6 {
		return setup, false
	}
	var pt uint32
	var extra []json.RawMessage
	var steps [][]uint32
	if json.Unmarshal(raw[0], &setup.rounds) != nil || json.Unmarshal(raw[1], &pt) != nil ||
		json.Unmarshal(raw[3], &extra) != nil || len(extra) != 2 ||
		json.Unmarshal(extra[0], &setup.tickets) != nil || json.Unmarshal(extra[1], &setup.extra) != nil ||
		json.Unmarshal(raw[4], &steps) != nil || json.Unmarshal(raw[5], &setup.invitation) != nil {
		return setup, false
	}
	if pt != zumaPTResource || len(setup.rounds) == 0 || len(setup.tickets) == 0 {
		return setup, false
	}
	for _, id := range setup.rounds {
		if zumaGroups[id] == nil {
			return setup, false
		}
	}
	if zumaGroups[setup.extra] == nil || zumaGroups[setup.invitation] == nil {
		return setup, false
	}
	for _, step := range steps {
		if len(step) != 2 || zumaEndlessPT[step[0]] == 0 {
			return setup, false
		}
		setup.steps = append(setup.steps, zumaStep{score: step[0], group: step[1]})
	}
	return setup, true
}

func zumaDrops(group []zumaDrop) []*protobuf.DROPINFO {
	var drops []*protobuf.DROPINFO
	for _, drop := range group {
		drops = mergeDrop(drops, drop.kind, drop.id, drop.number)
	}
	return drops
}

// zumaOperation answers CS_11202 of a type 105 activity.
func (game *Game) zumaOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	setup, ok := zumaOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok {
		ctx, now := context.Background(), time.Now()
		err = game.tx(ctx, client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			rounds := uint32(len(setup.rounds))
			switch {
			case req.GetCmd() == 1 && req.GetArg1() == zumaRoundStory:
				start, err := manualSignStart(tx.ctx, tx.Queries, tx.commanderID, config, now)
				if err != nil {
					return err
				}
				at := req.GetArg2()
				if activityDayIndex(start, now) <= state.Data1 || at == 0 || at > state.Data1+1 {
					return errRefused
				}
				if state.Data1 < rounds {
					if at != state.Data1+1 {
						return errRefused
					}
					reply.AwardList = zumaDrops(zumaGroups[setup.rounds[at-1]])
				} else {
					reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeResource, zumaPTResource, zumaBonusPT)}
				}
				state.Data1++
			case req.GetCmd() == 1 && req.GetArg1() == zumaRoundExtra:
				at := req.GetArg2()
				if at == 0 || int(at) > len(setup.tickets) || slices.Contains(state.Data1List, at) {
					return errRefused
				}
				held, err := tx.Queries.ListItems(tx.ctx, tx.commanderID)
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(held, func(row db.ListItemsRow) bool { return row.ItemID == setup.tickets[at-1] && row.Count > 0 }) {
					return errRefused
				}
				reply.AwardList = zumaDrops(zumaGroups[setup.extra])
				state.Data1List = append(state.Data1List, at)
			case req.GetCmd() == 1 && req.GetArg1() == zumaRoundEndless:
				score := req.GetArg2()
				if state.Data1 < rounds {
					return errRefused
				}
				var pt uint32
				for _, step := range setup.steps {
					if step.score > state.Data2 && step.score <= score {
						pt += zumaEndlessPT[step.score]
					}
				}
				if pt == 0 {
					return errRefused
				}
				reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeResource, zumaPTResource, pt)}
				state.Data2 = score
			case req.GetCmd() == 2:
				if state.Data3 != 0 || state.Data1 < rounds {
					return errRefused
				}
				reply.AwardList = zumaDrops(zumaGroups[setup.invitation])
				state.Data3 = 1
			default:
				return errRefused
			}
			reply.AwardList, err = tx.grantPackRewards(reply.AwardList)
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
