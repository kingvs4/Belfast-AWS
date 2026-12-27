package game

import (
	"context"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// handleGuildCancelTech answers GuildCancelTechCommand (CS_62026): an
// administrator stops the group the guild researches, id the template id of
// the level it is at (TechnologyGroup.pid, as CS_62020 takes it). The client
// only lets it through while the group to research wasn't chosen today
// (Guild:CanCancelTech, tech_cancel_cnt 0), and counts nothing for a
// cancellation: the server checks the same (guildTechChangedToday), and a
// group that isn't the one researched is refused. The reply carries nothing
// else: the client shows no change from it (GUILD_CANCEL_TECH_DONE has no
// listener), so the stop reaches the other members at their next login.
// No reference gives this request's field numbers (the client's pb scripts
// lack it); id and result are taken as field 1, as every request / reply of
// this size is.
func (game *Game) handleGuildCancelTech(client *connection.Client, req *protobuf.CS_62026) error {
	ctx := context.Background()
	err := game.tx(ctx, client, func(tx *Tx) error {
		return tx.cancelGuildTech(ctx, req.GetId(), time.Now())
	})
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_62027{Result: result(err)})
}

// cancelGuildTech stops the guild's researched group when it is the one of
// template id and wasn't chosen today.
func (tx *Tx) cancelGuildTech(ctx context.Context, id uint32, now time.Time) error {
	member, err := guildAdministratorTx(tx)
	if err != nil {
		return err
	}
	tech, ok := guildTechs[id]
	if !ok {
		return errRefused
	}
	groups, err := guildTechGroups(ctx, tx.Queries, member.GuildID)
	if err != nil {
		return err
	}
	current, ok := groups[tech.Group]
	if !ok || !current.Active || current.TechID != tech.ID || guildTechChangedToday(groups, now) {
		return errRefused
	}
	return tx.StopGuildTechnologies(ctx, member.GuildID)
}
