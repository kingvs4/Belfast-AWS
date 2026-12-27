package game

import (
	"context"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 62 (2026-12-10): ACTIVITY_TYPE_CHARGEAWARD (9), activity 9, the first
// charge reward page (ChargeAwardPage).
//
// Client (ChargeAwardPage, ChargeSuccessCommand, ActivityOperationCommand,
// static): data1 > 0 means "has charged" (the client sets it itself after a
// charge, ChargeSuccessCommand), data2 == 1 means taken. The page shows the
// charge button while data1 == 0 and data2 == 0, the take button once data1 > 0,
// and sends CS_11202 cmd 1; on success the client sets data2 = 1. The activity
// has no config_data / config_id / reward table anywhere: what it gives is the
// server's.
//
// SELF-MADE (自拟, notes/自拟数值登记.md), as the user decided: the commander
// counts as having charged (no money is involved, data1 is always 1), and one
// take gives chargeAwardDrops, once.
//
// 补丁 76 (2026-12-11): what the take gives is no longer self-made. The wiki
// page 「碧蓝海事局萌新下海指南」 says 「首冲奖励，冲个1元就能得到 萨拉托加」:
// the first charge gives Saratoga (ship_data_statistics 107031 萨拉托加).
// Before 76 it was a self-made 100 free gems + 10000 gold.

const activityTypeChargeAward = 9

// chargeAwardDrops is what the one take gives: one Saratoga (wiki, 补丁 76).
var chargeAwardDrops = [][3]uint32{
	{dropTypeShip, 107031, 1},
}

// chargeAwardInfo shows the commander as having charged.
func chargeAwardInfo(info *protobuf.ACTIVITYINFO, config activityConfig) {
	if config.Type != activityTypeChargeAward {
		return
	}
	if info.GetData1() == 0 {
		info.Data1 = proto.Uint32(1)
	}
}

// chargeAwardOperation answers CS_11202 of the charge award: cmd 1 takes the
// reward once (data2 0 -> 1).
func (game *Game) chargeAwardOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if req.GetCmd() == 1 {
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			if state.Data2 != 0 {
				return errRefused
			}
			for _, d := range chargeAwardDrops {
				reply.AwardList = append(reply.AwardList, dropInfo(d[0], d[1], d[2]))
			}
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			state.Data2 = 1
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
