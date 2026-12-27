package game

import (
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 夜班修复窗口 24 (2026-12-07): the type 74 PT pages whose points are not a
// player_resource's gains (activityptbuff.go) but a count the server keeps.
//
// What activity_event_pt.type says (client, static): the claim of every page is
// the same CS_11202 cmd 1 / 4 on data1 (ActivityNewPtOPCommand), only the points
// differ, and the page's own text says what they are:
//
//	2  "累计消耗" (ConsumeGemSignInPage, the link_act 51062 of the sign-in page
//	   51063): what is spent of the page's resource; PlayerResChangeCommand
//	   counts a gem page (pt 4, ResDiamond) on the free and the bought gems
//	3  "累计击沉" (gametip activity_kill, brs_dmact_tip): enemies sunk
//	4  "舰队出征，累计获得胜利" (activity_victory): battles won
//	5  BlackFridayPage: "每购买一件限时返场换装可解锁一个阶段的奖励"
//	   (blackfriday_help); the skins that count are the pages' config_data, the
//	   shop goods ids of the return skins (ShipSkinProxy:GetEncoreSkins)
//
// Which battles count: all of them. The official pages count every won battle
// on every map (the user's word, 2026-12-07), not one activity's. The server
// settles them in the three PvE finishes that have a won/lost verdict: campaign
// maps (battle.go), the daily stages (dailylevels.go) and the world maps
// (worldbattle.go). The sinkings are the battle result's kill_id_list, the same
// count the "defeat enemies" tasks use; only a won battle settles them.
const (
	ptKindResource = 1
	ptKindSpend    = 2
	ptKindKills    = 3
	ptKindWins     = 4
	ptKindSkins    = 5
)

// ptSkinShops is the shop goods ids a type 5 page counts (its config_data).
func ptSkinShops(config activityConfig) []uint32 {
	return gamedata.IDs(config.ConfigData)
}

// addActivityPoints adds amount to the data1 of each of ids that runs for the
// commander.
func (tx *Tx) addActivityPoints(ids []uint32, amount uint32) error {
	if amount == 0 || len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	now := time.Now()
	for _, id := range ids {
		running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, id, now)
		if err != nil {
			return err
		}
		if !running {
			continue
		}
		config := activitySnapshot().configs[id]
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		if state.Data1 > ^uint32(0)-amount {
			state.Data1 = ^uint32(0)
		} else {
			state.Data1 += amount
		}
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
	}
	return nil
}

// ptSpendCounts is whether spending resourceID counts for a type 2 page whose pt
// is ptRes. A page on the gems (4) counts the free gems (14) too, as the client
// does (PlayerResChangeCommand.UpdateActivies); any other resource counts alone.
func ptSpendCounts(ptRes, resourceID uint32) bool {
	if ptRes == ResourceGem {
		return resourceID == ResourceGem || resourceID == ResourceFreeGem
	}
	return resourceID == ptRes
}

// recordPTSpend is amount of resourceID spent: it goes to the data1 of each
// running type 2 page that counts that resource. Called by Tx.SpendResource, so
// every spending path (the shop's gem payments included) counts.
func (tx *Tx) recordPTSpend(resourceID, amount uint32) error {
	if amount == 0 {
		return nil
	}
	var ids []uint32
	for id, config := range activitySnapshot().configs {
		if pt, ok := ptBuffEligible(config); ok && pt.Type == ptKindSpend && ptSpendCounts(pt.PT, resourceID) {
			ids = append(ids, id)
		}
	}
	return tx.addActivityPoints(ids, amount)
}

// recordPTBattle is a won battle that sank kills enemies: the sinkings go to the
// running type 3 pages, the win to the type 4 pages. Called by the PvE results
// when the battle was won.
func (tx *Tx) recordPTBattle(kills uint32) error {
	var killing, winning []uint32
	for id, config := range activitySnapshot().configs {
		pt, ok := ptBuffEligible(config)
		if !ok {
			continue
		}
		switch pt.Type {
		case ptKindKills:
			killing = append(killing, id)
		case ptKindWins:
			winning = append(winning, id)
		}
	}
	if err := tx.addActivityPoints(killing, kills); err != nil {
		return err
	}
	return tx.addActivityPoints(winning, 1)
}

// recordPTSkin is the purchase of the skin shop goods shopID: one more for each
// running type 5 page that lists it. Called by the shop (shopping.go).
func (tx *Tx) recordPTSkin(shopID uint32) error {
	var ids []uint32
	for id, config := range activitySnapshot().configs {
		if pt, ok := ptBuffEligible(config); ok && pt.Type == ptKindSkins && slices.Contains(ptSkinShops(config), shopID) {
			ids = append(ids, id)
		}
	}
	return tx.addActivityPoints(ids, 1)
}
