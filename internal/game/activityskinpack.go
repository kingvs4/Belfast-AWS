package game

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 35 (2026-12-07, 下一窗): ACTIVITY_TYPE_SKIN_FAKE_PACKAGE (131), the
// skin bundle of 50242 / 50660 / 50661 ("买齐 3 件指定换装，送永恒礼盒").
//
// Client, static (ChargeActGiftLayer, ChargeActGiftMediator, GiftActCommodity,
// ActivityOperationCommand, ActivityProxy:GetFakeGiftPackActivity,
// NewShopMainMediator:OpenGiftActLayer):
//   config_data[1] the 3 skins; config_client.drop the gift ({type, id, count});
//   the skin shop shows the bundle while the activity runs and data1 is 0;
//   the price is the sum of the skins' skin_shop resource_num (ship_skin_template
//   shop_id) of those the commander does not own for good (hasNonLimitSkin:
//   owned and not time-limited), in gems (the client's own sum is the one it
//   shows and checks against its gems);
//   the request is CS_11202 {activity_id, cmd 1} only: the client's costDrop is
//   not sent, it is taken off the player on result 0 (reducePlayerOwn) and data1
//   becomes 1, the bundle is bought once; award_list is what the client shows
//   and adds (the skins that were not owned, and the gift).
// No probability anywhere: it is a fixed bundle (D047). Gems are spent as the
// skin shop does (free gems first); a bundle that cannot be paid is refused
// and nothing is taken.

const activityTypeSkinFakePackage = 131

// skinPackRule is what a type 131 activity_template row says.
type skinPackRule struct {
	skins []uint32
	gift  [3]uint32
}

// skinPackOf is the bundle of a type 131 activity, false for a row that is not
// what the client reads (a skin that is not in ship_skin_template or has no
// skin shop goods, a price not in gems, no gift).
func skinPackOf(config activityConfig) (skinPackRule, bool) {
	if config.Type != activityTypeSkinFakePackage {
		return skinPackRule{}, false
	}
	var data []json.RawMessage
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) == 0 {
		return skinPackRule{}, false
	}
	var rule skinPackRule
	if json.Unmarshal(data[0], &rule.skins) != nil || len(rule.skins) == 0 || len(rule.skins) > 8 {
		return skinPackRule{}, false
	}
	var client struct {
		Drop []uint32 `json:"drop"`
	}
	if json.Unmarshal(config.ConfigClient, &client) != nil || len(client.Drop) != 3 || client.Drop[0] == 0 || client.Drop[1] == 0 || client.Drop[2] == 0 {
		return skinPackRule{}, false
	}
	copy(rule.gift[:], client.Drop)
	seen := map[uint32]bool{}
	for _, skin := range rule.skins {
		goods, ok := skinPackGoods(skin)
		if !ok || seen[skin] || (goods.ResourceType != ResourceGem && goods.ResourceType != ResourceFreeGem) {
			return skinPackRule{}, false
		}
		seen[skin] = true
	}
	return rule, true
}

// skinPackGoods is the skin shop goods of a skin of a bundle.
func skinPackGoods(skin uint32) (shopGoods, bool) {
	row, ok := shipSkins[skin]
	if !ok || row.shopID == 0 || !row.words {
		return shopGoods{}, false
	}
	goods, ok := shopTemplate[row.shopID]
	if !ok || goods.Genre != genreSkinShop || goods.ResourceNum <= 0 {
		return shopGoods{}, false
	}
	return goods, true
}

// skinPackPurchase is what buying the bundle gives and costs now: the skins
// that are not the commander's for good (the time-limited ones become
// permanent, as AddSkin does) and the gems for them.
func (rule skinPackRule) skinPackPurchase(owned map[uint32]int64) ([]*protobuf.DROPINFO, uint32) {
	var drops []*protobuf.DROPINFO
	price := uint32(0)
	for _, skin := range rule.skins {
		if end, has := owned[skin]; has && end == 0 {
			continue
		}
		goods, _ := skinPackGoods(skin)
		price += uint32(goods.ResourceNum)
		drops = append(drops, dropInfo(dropTypeSkin, skin, 1))
	}
	return drops, price
}

// skinPackOperation answers CS_11202 of a type 131 activity: cmd 1 buys the
// bundle once. Anything else, a bundle bought already or gems that are not
// enough gets result 1 and takes nothing.
func (game *Game) skinPackOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	rule, ok := skinPackOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok && req.GetCmd() == 1 {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if state.Data1 != 0 {
				return errRefused
			}
			owned, err := ownedSkins(tx.ctx, tx.Queries, tx.commanderID, now)
			if err != nil {
				return err
			}
			awards, price := rule.skinPackPurchase(owned)
			if price > 0 {
				if err := tx.SpendShopResource(ResourceGem, price); err != nil {
					return err
				}
			}
			awards = append(awards, dropInfo(rule.gift[0], rule.gift[1], rule.gift[2]))
			if err := tx.grantDrops(awards); err != nil {
				return err
			}
			reply.AwardList = awards
			state.Data1 = 1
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
