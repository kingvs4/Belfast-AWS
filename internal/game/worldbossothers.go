package game

import (
	"context"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// otherWorldBossOwners is how many owners one CS_33503 may ask about: the
// client sends its whole friend list or guild roster.
const otherWorldBossOwners = 500

// handleOtherWorldBosses answers GetWBOtherBossCommand (CS_33503, the META
// Showdown page's friend / guild tabs): of the commanders in user_id_list
// (friends or guild members), the bosses the commander may see and help with
// (visibleWorldBossList, the rules CS_34501's lists follow: summoned, alive,
// not expired, the owner's friend / guild / world support open to the
// asker). WorldBossProxy:UpdateOtheroBosses replaces its list with the reply.
// No reference gives this request's field numbers (the client's pb scripts
// lack it); user_id_list and boss_list are taken as field 1.
func (game *Game) handleOtherWorldBosses(client *connection.Client, req *protobuf.CS_33503) error {
	ids := slices.Clone(req.GetUserIdList())
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > otherWorldBossOwners {
		ids = ids[:otherWorldBossOwners]
	}
	bosses, err := game.otherWorldBosses(context.Background(), client.CommanderID, ids)
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_33504{BossList: bosses})
}

// otherWorldBosses are the bosses of owners the commander can see; none for
// an empty list (visibleWorldBossList treats nil as everyone).
func (game *Game) otherWorldBosses(ctx context.Context, commanderID uint32, owners []uint32) ([]*protobuf.WORLDBOSS_INFO_P34, error) {
	if len(owners) == 0 {
		return nil, nil
	}
	return visibleWorldBossList(ctx, game.DB.Queries, commanderID, owners, serverNow())
}
