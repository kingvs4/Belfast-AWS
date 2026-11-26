package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// visibleWorldBoss reads genuine local-player help requests. It never creates
// or rewrites the owner's boss, and never exposes a private/expired/dead boss.
// Dossier help is friends/guild only; current-season help also has world scope.
func visibleWorldBoss(ctx context.Context, q *db.Queries, viewer, owner uint32, now time.Time) (*worldBoss, error) {
	return visibleWorldBossState(ctx, q, viewer, owner, now, false)
}

// Final HP notifications may include a defeated current boss, while lists
// and new battles must still hide it. Expiry and help permissions still apply.
func visibleWorldBossState(ctx context.Context, q *db.Queries, viewer, owner uint32, now time.Time, includeDefeated bool) (*worldBoss, error) {
	row, err := q.GetWorldBoss(ctx, owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	boss := &worldBoss{row}
	if !boss.summoned() || now.Unix() >= boss.BossLastTime || boss.BossHp == 0 && !includeDefeated {
		return nil, nil
	}
	if !archivedWorldBoss(boss.BossTemplateID) && boss.BossTemplateID != currentWorldBoss(now) {
		return nil, nil
	}
	if viewer == owner {
		return boss, nil
	}
	friend, guild, err := q.WorldBossRelationship(ctx, viewer, owner)
	if err != nil {
		return nil, err
	}
	if friend && boss.FriendSupport > now.Unix() || guild && boss.GuildSupport > now.Unix() ||
		!archivedWorldBoss(boss.BossTemplateID) && boss.BossTemplateID == currentWorldBoss(now) && boss.WorldSupport > now.Unix() {
		return boss, nil
	}
	return nil, nil
}

func worldBossSocialInfo(ctx context.Context, q *db.Queries, boss *worldBoss) (*protobuf.WORLDBOSS_INFO_P34, error) {
	assists, err := q.WorldBossAssists(ctx, boss.CommanderID, boss.BossLastTime)
	if err != nil {
		return nil, err
	}
	info := boss.info()
	info.RankCount = proto.Uint32(uint32(len(assists)) + 1)
	return info, nil
}

func visibleWorldBossList(ctx context.Context, q *db.Queries, viewer uint32, requested []uint32, now time.Time) ([]*protobuf.WORLDBOSS_INFO_P34, error) {
	owners, err := q.WorldBossOwners(ctx)
	if err != nil {
		return nil, err
	}
	var result []*protobuf.WORLDBOSS_INFO_P34
	for _, owner := range owners {
		if owner == viewer || requested != nil && !slices.Contains(requested, owner) {
			continue
		}
		boss, err := visibleWorldBoss(ctx, q, viewer, owner, now)
		if err != nil {
			return nil, err
		}
		if boss != nil {
			info, err := worldBossSocialInfo(ctx, q, boss)
			if err != nil {
				return nil, err
			}
			result = append(result, info)
		}
	}
	return result, nil
}

func (game *Game) handleOtherWorldBossList(client *connection.Client, req *protobuf.CS_34503) error {
	list, err := visibleWorldBossList(context.Background(), game.DB.Queries, client.CommanderID, req.GetUserIdList(), serverNow())
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_34504{BossList: list})
}

func (game *Game) announceWorldBossSupport(client *connection.Client, info *protobuf.WORLDBOSS_INFO_P34, user *protobuf.USERSIMPLEINFO, scope uint32) error {
	now := serverNow()
	for _, viewer := range game.onlineCommanders() {
		if viewer == client.CommanderID {
			continue
		}
		visible, err := visibleWorldBoss(context.Background(), game.DB.Queries, viewer, client.CommanderID, now)
		if err != nil {
			return err
		}
		if visible == nil {
			continue
		}
		friend, guild, err := game.DB.WorldBossRelationship(context.Background(), viewer, client.CommanderID)
		if err != nil {
			return err
		}
		if scope == worldSupportFriend && !friend || scope == worldSupportGuild && !guild {
			continue
		}
		game.deliver(client, viewer, &protobuf.SC_34507{BossInfo: info, UserInfo: user, Type: proto.Uint32(scope)})
	}
	return nil
}

// Only current visible viewers/participants receive updates, not unrelated
// players or old-generation helpers. Missing pushes are recovered by queries.
func (game *Game) announceWorldBossHP(client *connection.Client, owner uint32, generation int64) {
	ctx := context.Background()
	row, err := game.DB.GetWorldBoss(ctx, owner)
	if err != nil {
		return
	}
	g, err := game.DB.WorldBossAssistGeneration(ctx, generation)
	if err != nil || g.Retired || g.ExpiresAt != row.BossLastTime || g.Template != row.BossTemplateID || g.Level != row.BossLv {
		return
	}
	assists, err := game.DB.WorldBossAssists(ctx, owner, row.BossLastTime)
	if err != nil {
		return
	}
	for _, viewer := range game.onlineCommanders() {
		if viewer == client.CommanderID {
			continue
		}
		if viewer != owner && !slices.ContainsFunc(assists, func(a db.WorldBossAssist) bool { return a.Commander == viewer }) {
			boss, err := visibleWorldBossState(ctx, game.DB.Queries, viewer, owner, serverNow(), true)
			if err != nil || boss == nil {
				continue
			}
		}
		// Resolve again when the target queue runs: two finishing clients must
		// not deliver an older HP after a newer finish or a replacement summon.
		target := game.onlineClient(viewer)
		if target == nil {
			continue
		}
		target.Run(func(target *connection.Client) error {
			g, err := game.DB.WorldBossAssistGeneration(ctx, generation)
			if err != nil || g.Retired {
				return nil
			}
			current, err := game.DB.GetWorldBoss(ctx, owner)
			if err != nil {
				return err
			}
			if current.BossLastTime != g.ExpiresAt || current.BossTemplateID != g.Template || current.BossLv != g.Level {
				return nil
			}
			if viewer != owner && !slices.ContainsFunc(assists, func(a db.WorldBossAssist) bool { return a.Commander == viewer }) {
				visible, err := visibleWorldBossState(ctx, game.DB.Queries, viewer, owner, serverNow(), true)
				if err != nil || visible == nil {
					return err
				}
			}
			return target.Push(&protobuf.SC_34508{BossId: proto.Uint32(owner), Hp: proto.Uint32(current.BossHp)})
		})
	}
}
