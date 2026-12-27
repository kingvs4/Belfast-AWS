package game

import (
	"context"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 39 (2026-12-07, 下一窗): ACTIVITY_TYPE_TIMES_FAKE_PACKAGE (142, 51061,
// "方案舰换装礼盒·I"), the random skin pack of the skin shop.
//
// Client, static (GiftActCommodity, NewShopMainMediator:OpenGiftActLayer,
// ActivityOperationCommand, ActivityProxy:GetFakeGiftPackActivity;
// activity_giftpackage[config_id] = {price, limit_count, skin, special_skin}):
//   the request is CS_11202 {activity_id, cmd 1} (the price is taken by the
//   client on result 0, data1 + 1, the skin of award_list is added);
//   it can be bought while data1 < min(data1 + the skins not owned for good,
//   limit_count): at most limit_count (3) times, and never more than the skins
//   still missing (hasNonLimitSkin: a timed skin is not owned);
//   the text: "若前两次未获得特殊换装，第三次必定获得；若已获得特殊换装，后续将获得其他静态换装".
// Wiki (2026-07-09 港区改建, notes\wiki-补查-20261207.md C): "购买后可随机获得
// 以下一件未获得的角色换装，购买该礼包三次内至少有一次可获得动态立绘换装"; no
// probability per skin. So the draw is one skin the commander does not own for
// good, every such skin as likely (登记在自拟数值登记), the special one when
// it is the last purchase and the commander still lacks it.

const (
	activityTypeTimesFakePackage = 142
	skinBoxMaxSkins              = 32
)

// activity_giftpackage row
type skinBoxRow struct {
	LimitCount  uint32   `json:"limit_count"`
	Price       uint32   `json:"price"`
	Skin        []uint32 `json:"skin"`
	SpecialSkin []uint32 `json:"special_skin"`
}

var (
	skinBoxRows map[uint32]skinBoxRow
	skinBoxOn   bool

	// skinBoxPick draws an index below n (a test replaces it)
	skinBoxPick = func(n int) int { return rand.IntN(n) }
)

func loadSkinBoxData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_giftpackage", &skinBoxRows))
	skinBoxOn = on && err == nil
	return err
}

// skinBoxOf is the pack row of a type 142 activity this implements: a price,
// a purchase limit, skins the server can give, the specials among them.
func skinBoxOf(config activityConfig) (skinBoxRow, bool) {
	if !skinBoxOn || config.Type != activityTypeTimesFakePackage {
		return skinBoxRow{}, false
	}
	row, ok := skinBoxRows[config.ConfigID]
	if !ok || row.Price == 0 || row.LimitCount == 0 || len(row.Skin) == 0 || len(row.Skin) > skinBoxMaxSkins {
		return skinBoxRow{}, false
	}
	for _, skin := range row.Skin {
		if !storableDrop(dropTypeSkin, skin) {
			return skinBoxRow{}, false
		}
	}
	for _, skin := range row.SpecialSkin {
		if !slices.Contains(row.Skin, skin) {
			return skinBoxRow{}, false
		}
	}
	return row, true
}

// missing are the pack's skins the commander does not own for good.
func (row skinBoxRow) missing(owned map[uint32]int64) []uint32 {
	var out []uint32
	for _, skin := range row.Skin {
		if end, has := owned[skin]; !has || end != 0 {
			out = append(out, skin)
		}
	}
	return out
}

// draw is the skin of a purchase (the data1-th, from 0): one of the missing
// ones, the special one when it is the last purchase and still missing, none
// when nothing can be bought (limit reached or nothing missing).
func (row skinBoxRow) draw(bought uint32, missing []uint32) (uint32, bool) {
	if bought >= row.LimitCount || len(missing) == 0 {
		return 0, false
	}
	if bought+1 == row.LimitCount {
		for _, skin := range missing {
			if slices.Contains(row.SpecialSkin, skin) {
				return skin, true
			}
		}
	}
	// otherwise any of the missing ones, the special among them while the
	// commander lacks it; once it is had, only the others are left ("之后将获得其他静态换装")
	return missing[skinBoxPick(len(missing))], true
}

// skinBoxOperation answers CS_11202 of a type 142 activity: cmd 1 buys one
// pack (750 gems), giving one skin. Anything else, no skin left to give, the
// purchases used up or gems not enough gets result 1 and takes nothing.
func (game *Game) skinBoxOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	row, ok := skinBoxOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok && req.GetCmd() == 1 {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			owned, err := ownedSkins(tx.ctx, tx.Queries, tx.commanderID, now)
			if err != nil {
				return err
			}
			skin, ok := row.draw(state.Data1, row.missing(owned))
			if !ok {
				return errRefused
			}
			if err := tx.SpendShopResource(ResourceGem, row.Price); err != nil {
				return err
			}
			reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeSkin, skin, 1)}
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			state.Data1++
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
