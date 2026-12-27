package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 135: the META Showdown's other bosses from their requests, CS_33503
// (the friend / guild tabs, GetWBOtherBossCommand) and CS_34503, which no
// test sent before, and the lists they answer with (otherWorldBosses,
// visibleWorldBossList). visibleWorldBoss's rules themselves are
// worldboss_assist_test.go's. No change to the game code. The client sends
// only CS_33503, never with an empty list; CS_34503 with none (nil) lists
// every boss the commander may see, as CS_34501's other_boss does. Replies
// can't be read: the tests call the list functions and check that the
// handlers neither fail nor make boss rows.

func wb135Owner(t *testing.T, g *Game, account uint32, name string) uint32 {
	t.Helper()
	owner, err := g.DB.CreateCommander(context.Background(), db.CreateCommanderParams{AccountID: account, Name: name, StarterShip: 101171, RegisteredAt: serverNow().Unix()})
	must(t, err)
	return owner.ID
}

// wb135Up puts a boss of the season up for owner, its support open as given
// (seconds from now, 0 closed).
func wb135Up(t *testing.T, g *Game, owner, template uint32, world, friend int64) {
	t.Helper()
	now := serverNow().Unix()
	wb133Edit(t, g, owner, func(b *worldBoss) {
		b.clearSelfBoss()
		b.BossTemplateID, b.BossLv, b.BossHp = template, 1, worldBossLevel(template, 1).HP
		b.BossLastTime = now + 3600
		if world > 0 {
			b.WorldSupport = now + world
		}
		if friend > 0 {
			b.FriendSupport = now + friend
		}
	})
}

func wb135IDs(t *testing.T, list []*protobuf.WORLDBOSS_INFO_P34, err error) []uint32 {
	t.Helper()
	must(t, err)
	ids := []uint32{}
	for _, info := range list {
		if info.GetRankCount() != 1 {
			t.Fatalf("boss %d: rank_count %d", info.GetId(), info.GetRankCount())
		}
		ids = append(ids, info.GetId())
	}
	return ids
}

func wb135BossRows(t *testing.T, g *Game) int64 {
	t.Helper()
	rows, err := g.DB.HandbookRows(context.Background(), "SELECT count(*) FROM world_bosses")
	must(t, err)
	return rows[0][0]
}

func TestWB135Lists(t *testing.T) {
	g, _, viewer := wb133Client(t)
	ctx := context.Background()
	cur := openWorldBossSeasonForTest(t)
	world := wb135Owner(t, g, 99951, "WB135World")
	friend := wb135Owner(t, g, 99952, "WB135Friend")
	closed := wb135Owner(t, g, 99953, "WB135Closed")
	dossier := wb135Owner(t, g, 99954, "WB135Dossier")
	wb135Up(t, g, world, cur, 1800, 0)
	wb135Up(t, g, friend, cur, 0, 1800)
	wb135Up(t, g, closed, cur, 0, 0)
	wb135Up(t, g, dossier, wb133Archive, 1800, 0) // a Dossier boss: no world support
	wb135Up(t, g, viewer, cur, 1800, 1800)        // the commander's own: never listed
	// friend support open, but not the commander's friend: not seen
	stranger := wb135Owner(t, g, 99955, "WB135Stranger")
	wb135Up(t, g, stranger, cur, 0, 1800)
	manualSQL(t, g, "INSERT INTO friends VALUES(?,?,?)", viewer, friend, serverNow().Unix())
	list := func(requested []uint32) []uint32 {
		t.Helper()
		l, err := visibleWorldBossList(ctx, g.DB.Queries, viewer, requested, serverNow())
		return wb135IDs(t, l, err)
	}
	other := func(owners []uint32) []uint32 {
		t.Helper()
		l, err := g.otherWorldBosses(ctx, viewer, owners)
		return wb135IDs(t, l, err)
	}
	check := func(name string, got, want []uint32) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %v (want %v)", name, got, want)
		}
	}
	// nil: everyone the commander may see, in owner order
	check("all", list(nil), []uint32{world, friend})
	check("requested", list([]uint32{friend, closed, dossier, viewer, 9999999}), []uint32{friend})
	check("empty, not nil", list([]uint32{}), []uint32{})
	// CS_33503's list: none for no owners, only those asked about
	check("other nil", other(nil), []uint32{})
	check("other empty", other([]uint32{}), []uint32{})
	check("other", other([]uint32{world, closed}), []uint32{world})
	check("other all", other([]uint32{world, friend, closed, dossier, viewer, stranger}), []uint32{world, friend})
	// a friend's Dossier boss is seen once friend support is open
	wb133Edit(t, g, dossier, func(b *worldBoss) { b.FriendSupport = serverNow().Unix() + 1800 })
	manualSQL(t, g, "INSERT INTO friends VALUES(?,?,?)", viewer, dossier, serverNow().Unix())
	check("dossier friend", other([]uint32{dossier}), []uint32{dossier})
	// killed or expired: off the list
	wb133Edit(t, g, world, func(b *worldBoss) { b.BossHp = 0 })
	wb133Edit(t, g, friend, func(b *worldBoss) { b.BossLastTime = serverNow().Unix() - 1 })
	check("killed, expired", list(nil), []uint32{dossier})
	// the listed boss is the owner's as stored (wb135IDs checks rank_count 1:
	// the owner, no helpers)
	l, err := visibleWorldBossList(ctx, g.DB.Queries, viewer, []uint32{dossier}, serverNow())
	must(t, err)
	if len(l) != 1 || l[0].GetTemplateId() != wb133Archive || l[0].GetHp() != worldBossLevel(wb133Archive, 1).HP {
		t.Fatalf("dossier info: %v", l)
	}
}

func TestWB135Handlers(t *testing.T) {
	g, c, viewer := wb133Client(t)
	cur := openWorldBossSeasonForTest(t)
	world := wb135Owner(t, g, 99961, "WB135HWorld")
	wb135Up(t, g, world, cur, 1800, 0)
	rows := wb135BossRows(t, g)
	// guessed ids, duplicates, more than 500 owners: answered, no rows made
	many := []uint32{world, world, 9999999, viewer}
	for id := uint32(1); id <= 600; id++ {
		many = append(many, 8000000+id)
	}
	for _, ids := range [][]uint32{nil, {}, {world}, {9999999}, many} {
		must(t, g.handleOtherWorldBosses(c, &protobuf.CS_33503{UserIdList: ids}))
		must(t, g.handleOtherWorldBossList(c, &protobuf.CS_34503{UserIdList: ids}))
	}
	if got := wb135BossRows(t, g); got != rows {
		t.Fatalf("rows %d, was %d", got, rows)
	}
	if b := wb133Boss(t, g, world); b.BossTemplateID != cur || b.BossHp != worldBossLevel(cur, 1).HP {
		t.Fatalf("owner's boss changed: %+v", b.WorldBoss)
	}
}
