package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 36 (2026-12-07, 下一窗): the skin discount coupon activities,
// ACTIVITY_TYPE_SKIN_COUPON_COUNTING (124, the "return skin" login page) and
// ACTIVITY_TYPE_SKIN_COUPON (68, the coupon itself).
//
// Client, static (SkinCouponActivity, SkinEncoreLoginPage,
// SkinCoupunShoppingCommand, ActivityOperationCommand, Drop; texts
// SkinDiscountHelp_*):
//   68  activity_event_shop_discount[activity id] = {item_id (the coupon, an
//       item_virtual_data_statistics row of virtual_type 13 that links back to
//       this activity), discount_price, shop_list (skin_shop goods the coupon
//       takes discount_price gems off), max_count (0 none)};
//       data1 = the coupons the commander has had, data2 = the ones used, the
//       ones in hand are data1 - data2; a coupon dropped is added to data1 by
//       the client (Drop, only while this activity runs: "coupon_timeout_tip");
//   68  CS_11202 {cmd 1, arg1 = shop id, arg2 = 1}: buys that skin for its
//       price less discount_price; on result 0 the client adds the skin, takes
//       the price off, data2 + 1 (no award_list);
//   124 config_data = {gift boxes, skin_shop goods that count}, config_client =
//       {item_id, sub_act_id}; data1 = coupons to take, data2 = taken;
//       CS_11202 {cmd 1} takes them: the client does data2 += data1, data1 = 0
//       and adds the award_list to the activity the coupon links to.
// The text: a coupon comes from buying, during the activity, one of its skins
// (or a gift box) without a coupon. Gift boxes are real-money goods in the
// charge shop, which this server does not sell, so only the skins count.
//
// The commander's wallet holds the coupons (the virtual item): it is what the
// client's data1 is at login, and what a claim adds to. The server never makes
// a coupon except by that claim.

const (
	activityTypeSkinCoupon         = 68  // ActivityConst.ACTIVITY_TYPE_SKIN_COUPON
	activityTypeSkinCouponCounting = 124 // ActivityConst.ACTIVITY_TYPE_SKIN_COUPON_COUNTING
	virtualTypeSkinCoupon          = 13  // VIRTUAL_DROP_TYPE_SKIN_COUPON
)

// couponRow is an activity_event_shop_discount row.
type couponRow struct {
	ItemID        uint32   `json:"item_id"`
	DiscountPrice uint32   `json:"discount_price"`
	ShopList      []uint32 `json:"shop_list"`
	MaxCount      uint32   `json:"max_count"`
}

var (
	couponRows map[uint32]couponRow
	couponOn   bool
)

func loadCouponData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_event_shop_discount", &couponRows))
	couponOn = on && err == nil
	return err
}

// skinCouponOf is the row of a type 68 activity this implements.
func skinCouponOf(config activityConfig) (couponRow, bool) {
	if !couponOn || config.Type != activityTypeSkinCoupon {
		return couponRow{}, false
	}
	row, ok := couponRows[config.ID]
	if !ok || row.ItemID == 0 || row.DiscountPrice == 0 || len(row.ShopList) == 0 {
		return couponRow{}, false
	}
	return row, true
}

// couponCounting is what a type 124 activity says: the coupon it hands out and
// the skin shop goods whose purchase counts.
type couponCounting struct {
	item  uint32
	shops []uint32
}

func skinCouponCountingOf(config activityConfig) (couponCounting, bool) {
	if config.Type != activityTypeSkinCouponCounting {
		return couponCounting{}, false
	}
	var data []json.RawMessage
	var client struct {
		ItemID uint32 `json:"item_id"`
	}
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) < 2 || json.Unmarshal(config.ConfigClient, &client) != nil || client.ItemID == 0 {
		return couponCounting{}, false
	}
	shops := gamedata.IDs(data[1])
	if len(shops) == 0 {
		return couponCounting{}, false
	}
	return couponCounting{item: client.ItemID, shops: shops}, true
}

// couponHeld is a type 68 activity's data1: the coupons the commander has had
// (the wallet, which a claim only adds to).
func couponHeld(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (uint32, bool, error) {
	row, ok := skinCouponOf(config)
	if !ok {
		return 0, false, nil
	}
	amount, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: row.ItemID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	return amount, true, nil
}

// recordCouponPurchase is the purchase of the skin shop goods shopID by shop
// (not with a coupon): one coupon more to take in each running type 124
// activity that counts it. Called by the shop (shopping.go).
func (tx *Tx) recordCouponPurchase(shopID uint32, now time.Time) error {
	own, err := commanderActivities(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return err
	}
	configs := activitySnapshot().configs
	for _, id := range slices.Sorted(maps.Keys(configs)) {
		config := configs[id]
		counting, ok := skinCouponCountingOf(config)
		if !ok || !slices.Contains(counting.shops, shopID) {
			continue
		}
		if _, open := openActivity(id, now); !open {
			if _, mine := own[id]; !mine {
				continue
			}
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		state.Data1++
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
	}
	return nil
}

// skinCouponCountingOperation answers CS_11202 of a type 124 activity: cmd 1
// takes the coupons counted (data1), which must be usable: the activity the
// coupon links to has to be a running type 68 one (the client drops a coupon
// whose activity is over).
func (game *Game) skinCouponCountingOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	counting, ok := skinCouponCountingOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok && req.GetCmd() == 1 {
		ctx := context.Background()
		now := time.Now()
		err = game.tx(ctx, client, func(tx *Tx) error {
			link, known := activitySnapshot().configs[vitemLinks[counting.item].LinkID]
			if _, usable := skinCouponOf(link); !known || !usable || vitemLinks[counting.item].VirtualType != virtualTypeSkinCoupon {
				return errRefused
			}
			if _, open, err := game.commanderActivity(tx.ctx, tx.commanderID, link.ID, now); err != nil {
				return err
			} else if !open {
				return errRefused
			}
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if state.Data1 == 0 {
				return errRefused
			}
			reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeVItem, counting.item, state.Data1)}
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			state.Data2 += state.Data1
			state.Data1 = 0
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

// skinCouponOperation answers CS_11202 of a type 68 activity: cmd 1 buys the
// skin shop goods arg1 with a coupon in hand (data1 - data2): the price less
// the coupon's discount, as the client takes it off. One skin at a time, a
// skin_shop one, bought for good, from the coupon's list.
func (game *Game) skinCouponOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	row, ok := skinCouponOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok && req.GetCmd() == 1 && req.GetArg2() == 1 && slices.Contains(row.ShopList, req.GetArg1()) {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			goods, known := shopTemplate[req.GetArg1()]
			if !known || goods.Genre != genreSkinShop || !goods.Time.Open(now) || goods.ResourceNum <= 0 {
				return errRefused
			}
			commander, err := tx.GetCommander(tx.ctx, tx.commanderID)
			if err != nil {
				return err
			}
			if commander.Level < goods.level {
				return errRefused
			}
			if err := tx.canBuySkin(goods, 1, now); err != nil {
				return err
			}
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			held, _, err := couponHeld(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if held <= state.Data2 {
				return errRefused
			}
			price := uint32(goods.ResourceNum)
			price -= min(price, row.DiscountPrice)
			if err := tx.SpendShopResource(goods.ResourceType, price); err != nil {
				return err
			}
			if err := tx.buySkin(goods, 1, now); err != nil {
				return err
			}
			tx.event(TaskEvent{SubType: taskSubShopSkin, Target: req.GetArg1(), Count: 1})
			state.Data2++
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
