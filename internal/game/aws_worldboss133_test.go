package game

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 133: the META Showdown (worldboss.go) from its requests, none of which
// a test sent before but CS_34511: CS_34521 summoning, CS_34527 the Dossier
// target, CS_34511 the reward, CS_34513 giving a boss up, CS_34509 support,
// and CS_34501 / 34505 / 34515 / 34517 / 34519 that only answer. No change to
// the game code. The data: curr_boss_ticket 100 a summon (200 a day, 200
// stored), past_joint_boss_ticket 100 (200, 1400), a boss lasts 86400s, a
// support request 1800s; templates 1-18 are Dossier bosses ("always"), 19-22
// "stop", the last timed season (24) ended 2026-12-10, so the tests open one
// with openWorldBossSeasonForTest. Replies can't be read (the Client's buffer
// is private): the tests look at world_bosses and meta_pts.

const (
	wb133Archive = 5  // a Dossier boss, META 970401
	wb133Other   = 6  // another Dossier boss
	wb133Stopped = 19 // state "stop"
)

func wb133Client(t *testing.T) (*Game, *connection.Client, uint32) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	manualSQL(t, g, "DELETE FROM world_bosses WHERE commander_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM world_boss_ships WHERE commander_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM world_boss_assist_generations_v1 WHERE owner_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM meta_pts WHERE commander_id = ?", player.ID)
	return g, &connection.Client{CommanderID: player.ID}, player.ID
}

// wb133Boss is the commander's boss state as of now.
func wb133Boss(t *testing.T, g *Game, id uint32) *worldBoss {
	t.Helper()
	boss, err := loadWorldBoss(context.Background(), g.DB.Queries, id, serverNow())
	must(t, err)
	return boss
}

// wb133Edit changes the commander's boss state in the database.
func wb133Edit(t *testing.T, g *Game, id uint32, fn func(boss *worldBoss)) {
	t.Helper()
	boss := wb133Boss(t, g, id)
	fn(boss)
	must(t, boss.save(context.Background(), g.DB.Queries))
}

func wb133Summon(g *Game, c *connection.Client, template uint32) error {
	return g.handleActiveWorldBoss(c, &protobuf.CS_34521{TemplateId: proto.Uint32(template)})
}

func wb133Switch(g *Game, c *connection.Client, template uint32) error {
	return g.handleSwitchWorldBossArchives(c, &protobuf.CS_34527{BossId: proto.Uint32(template)})
}

func wb133Award(g *Game, c *connection.Client, boss uint32) error {
	return g.handleWorldBossAward(c, &protobuf.CS_34511{BossId: proto.Uint32(boss)})
}

func wb133Pt(t *testing.T, g *Game, id, template uint32) uint32 {
	t.Helper()
	pt, _ := mp127Pt(t, g, id, worldBossTemplates[template].MetaID)
	return pt
}

// wb133Rows is how many META ship groups the commander has Sync Points of.
func wb133Rows(t *testing.T, g *Game, id uint32) int {
	t.Helper()
	pts, err := g.DB.ListMetaPts(context.Background(), id)
	must(t, err)
	return len(pts)
}

func TestWB133Data(t *testing.T) {
	fullManualFixture(t)
	if worldBossCurrent != (worldBossTicket{100, 200, 200}) || worldBossPast != (worldBossTicket{100, 200, 1400}) {
		t.Fatalf("tickets: %+v %+v", worldBossCurrent, worldBossPast)
	}
	if worldBossLifetime != 86400 || worldBossSupportTime != 1800 {
		t.Fatalf("times: %d %d", worldBossLifetime, worldBossSupportTime)
	}
	for id, want := range map[uint32]bool{1: true, wb133Archive: true, wb133Other: true, 18: true, wb133Stopped: false, 22: false, 24: false, 99999: false} {
		if got := archivedWorldBoss(id); got != want {
			t.Fatalf("template %d archived: %v, want %v", id, got, want)
		}
	}
	if cfg := worldBossTemplates[wb133Archive]; cfg.MetaID != 970401 || worldBossLevel(wb133Archive, 1).HP != 50000 || worldBossLevel(wb133Archive, 15).HP != 1480000 {
		t.Fatalf("template %d: %+v", wb133Archive, cfg)
	}
	for level, want := range map[uint32]uint32{0: 150, 1: 150, 3: 180, 14: 345, 15: 375, 99: 375} {
		if got := worldBossKillPt(level); got != want {
			t.Fatalf("kill pt %d: %d, want %d", level, got, want)
		}
	}
}

func TestWB133SummonCurrent(t *testing.T) {
	g, c, id := wb133Client(t)
	cur := openWorldBossSeasonForTest(t)
	// too few META Coordinates
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt = 99 })
	must(t, wb133Summon(g, c, cur))
	if b := wb133Boss(t, g, id); b.summoned() || b.SummonPt != 99 {
		t.Fatalf("short: template %d, pt %d", b.BossTemplateID, b.SummonPt)
	}
	// not the current season's boss, nor the Dossier target
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt, b.SummonPtOld = 150, 150 })
	for _, template := range []uint32{0, wb133Stopped, wb133Archive, 99999} {
		must(t, wb133Summon(g, c, template))
		if b := wb133Boss(t, g, id); b.summoned() || b.SummonPt != 150 || b.SummonPtOld != 150 {
			t.Fatalf("template %d: summoned %d, pt %d %d", template, b.BossTemplateID, b.SummonPt, b.SummonPtOld)
		}
	}
	before := serverNow().Unix()
	must(t, wb133Summon(g, c, cur))
	after := serverNow().Unix()
	b := wb133Boss(t, g, id)
	if b.BossTemplateID != cur || b.BossLv != 1 || b.BossHp != worldBossLevel(cur, 1).HP || b.SummonPt != 50 || b.SummonPtOld != 150 ||
		b.BossLastTime < before+86400 || b.BossLastTime > after+86400 || b.BossDamage != 0 || b.BossFightCount != 0 {
		t.Fatalf("summoned: %+v", b.WorldBoss)
	}
	// one is still up
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt = 100 })
	must(t, wb133Summon(g, c, cur))
	if b2 := wb133Boss(t, g, id); b2.SummonPt != 100 || b2.BossLastTime != b.BossLastTime {
		t.Fatalf("while up: pt %d, last %d (want 100, %d)", b2.SummonPt, b2.BossLastTime, b.BossLastTime)
	}
	// expired: the next one comes at the season's level
	wb133Edit(t, g, id, func(b *worldBoss) {
		b.BossLastTime = serverNow().Unix() - 1
		b.SelfBossLv = 4
	})
	must(t, wb133Summon(g, c, cur))
	if b := wb133Boss(t, g, id); b.BossLv != 4 || b.BossHp != worldBossLevel(cur, 4).HP || b.SummonPt != 0 || b.BossLastTime < before+86400 {
		t.Fatalf("after expiry: %+v", b.WorldBoss)
	}
}

func TestWB133Archives(t *testing.T) {
	g, c, id := wb133Client(t)
	for _, template := range []uint32{0, wb133Stopped, 24, 99999} {
		must(t, wb133Switch(g, c, template))
		if b := wb133Boss(t, g, id); b.ArchivesID != 0 {
			t.Fatalf("switch %d: archives %d", template, b.ArchivesID)
		}
	}
	must(t, wb133Switch(g, c, wb133Archive))
	if b := wb133Boss(t, g, id); b.ArchivesID != wb133Archive {
		t.Fatalf("switched: archives %d", b.ArchivesID)
	}
	// too little Dossier Coordinate Data
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPtOld = 99 })
	must(t, wb133Summon(g, c, wb133Archive))
	if b := wb133Boss(t, g, id); b.summoned() || b.SummonPtOld != 99 {
		t.Fatalf("short: template %d, pt %d", b.BossTemplateID, b.SummonPtOld)
	}
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPtOld = 150 })
	// not the Dossier target
	must(t, wb133Summon(g, c, wb133Other))
	if b := wb133Boss(t, g, id); b.summoned() || b.SummonPtOld != 150 {
		t.Fatalf("other: template %d, pt %d", b.BossTemplateID, b.SummonPtOld)
	}
	// a Dossier boss is always level 15
	must(t, wb133Summon(g, c, wb133Archive))
	if b := wb133Boss(t, g, id); b.BossTemplateID != wb133Archive || b.BossLv != 15 || b.BossHp != worldBossLevel(wb133Archive, 15).HP || b.SummonPtOld != 50 || b.SummonPt != 0 {
		t.Fatalf("summoned: %+v", b.WorldBoss)
	}
	// switching leaves the boss up
	must(t, wb133Switch(g, c, wb133Other))
	if b := wb133Boss(t, g, id); b.ArchivesID != wb133Other || b.BossTemplateID != wb133Archive || b.BossHp != worldBossLevel(wb133Archive, 15).HP {
		t.Fatalf("switched with a boss up: %+v", b.WorldBoss)
	}
}

func TestWB133Award(t *testing.T) {
	g, c, id := wb133Client(t)
	cur := openWorldBossSeasonForTest(t)
	// nothing summoned
	must(t, wb133Award(g, c, id))
	if n := wb133Rows(t, g, id); n != 0 {
		t.Fatalf("nothing: %d groups with points", n)
	}
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt, b.SelfBossLv = 100, 3 })
	must(t, wb133Summon(g, c, cur))
	// alive
	must(t, wb133Award(g, c, id))
	if b, pt := wb133Boss(t, g, id), wb133Pt(t, g, id, cur); !b.summoned() || b.BossLv != 3 || pt != 0 {
		t.Fatalf("alive: template %d lv %d, pt %d", b.BossTemplateID, b.BossLv, pt)
	}
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossHp = 0 })
	// someone else's id
	must(t, wb133Award(g, c, id+1))
	if b, pt := wb133Boss(t, g, id), wb133Pt(t, g, id, cur); !b.summoned() || pt != 0 {
		t.Fatalf("other id: template %d, pt %d", b.BossTemplateID, pt)
	}
	must(t, wb133Award(g, c, id))
	if b, pt := wb133Boss(t, g, id), wb133Pt(t, g, id, cur); b.summoned() || b.BossLastTime != 0 || b.BossLv != 0 || b.SelfBossLv != 3 || pt != worldBossKillPt(3) {
		t.Fatalf("claimed: %+v, pt %d (want %d)", b.WorldBoss, pt, worldBossKillPt(3))
	}
	// only once
	must(t, wb133Award(g, c, id))
	if pt, n := wb133Pt(t, g, id, cur), wb133Rows(t, g, id); pt != worldBossKillPt(3) || n != 1 {
		t.Fatalf("twice: pt %d, %d groups", pt, n)
	}
	// a Dossier boss killed, expired as well: level 15's
	must(t, wb133Switch(g, c, wb133Archive))
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPtOld = 100 })
	must(t, wb133Summon(g, c, wb133Archive))
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossHp, b.BossLastTime = 0, serverNow().Unix()-1 })
	must(t, wb133Award(g, c, id))
	if b, pt := wb133Boss(t, g, id), wb133Pt(t, g, id, wb133Archive); b.summoned() || pt != worldBossKillPt(15) || wb133Pt(t, g, id, cur) != worldBossKillPt(3) {
		t.Fatalf("dossier: template %d, pt %d (want %d)", b.BossTemplateID, pt, worldBossKillPt(15))
	}
}

func TestWB133Damage(t *testing.T) {
	fullManualFixture(t)
	cur := openWorldBossSeasonForTest(t)
	b := &worldBoss{}
	b.BossTemplateID, b.SelfBossTemplateID, b.SelfBossLv, b.BossHp = cur, cur, 14, 100
	check := func(name string, hp, damage, lv uint32) {
		t.Helper()
		if b.BossHp != hp || b.BossDamage != damage || b.SelfBossLv != lv {
			t.Fatalf("%s: hp %d, damage %d, lv %d (want %d, %d, %d)", name, b.BossHp, b.BossDamage, b.SelfBossLv, hp, damage, lv)
		}
	}
	b.damage(60)
	check("hit", 40, 60, 14)
	b.damage(1000)
	check("kill", 0, 100, 15)
	b.damage(5)
	check("dead", 0, 100, 15)
	b.BossHp = 10
	b.damage(10)
	check("max level", 0, 110, 15)
	// a Dossier boss doesn't raise the season's level
	b.BossTemplateID, b.SelfBossLv, b.BossHp = wb133Archive, 2, 10
	b.damage(10)
	check("dossier", 0, 120, 2)
	// even when the season template itself is a Dossier one, the archive
	// check alone must keep the level put
	b.BossTemplateID, b.SelfBossTemplateID, b.SelfBossLv, b.BossHp = wb133Archive, wb133Archive, 2, 10
	b.damage(10)
	check("dossier season", 0, 130, 2)
}

func TestWB133Overtime(t *testing.T) {
	g, c, id := wb133Client(t)
	cur := openWorldBossSeasonForTest(t)
	overtime := func() {
		t.Helper()
		must(t, g.handleWorldBossOvertime(c, &protobuf.CS_34513{Type: proto.Uint32(0)}))
	}
	overtime() // nothing summoned
	if b := wb133Boss(t, g, id); b.summoned() {
		t.Fatalf("nothing: %+v", b.WorldBoss)
	}
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt = 100 })
	must(t, wb133Summon(g, c, cur))
	// alive, not expired: kept
	overtime()
	if b := wb133Boss(t, g, id); b.BossTemplateID != cur || b.BossHp == 0 {
		t.Fatalf("alive: %+v", b.WorldBoss)
	}
	// killed and expired: kept, claimed with CS_34511
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossHp, b.BossLastTime = 0, serverNow().Unix()-1 })
	overtime()
	if b := wb133Boss(t, g, id); b.BossTemplateID != cur {
		t.Fatalf("killed: %+v", b.WorldBoss)
	}
	must(t, wb133Award(g, c, id))
	if pt := wb133Pt(t, g, id, cur); pt != worldBossKillPt(1) {
		t.Fatalf("killed: pt %d", pt)
	}
	// alive and expired: given up, no reward
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt = 100 })
	must(t, wb133Summon(g, c, cur))
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossLastTime = serverNow().Unix() - 1 })
	overtime()
	if b, pt := wb133Boss(t, g, id), wb133Pt(t, g, id, cur); b.summoned() || b.BossHp != 0 || pt != worldBossKillPt(1) {
		t.Fatalf("expired: %+v, pt %d", b.WorldBoss, pt)
	}
	// left from an ended season: given up though not expired
	wb133Edit(t, g, id, func(b *worldBoss) {
		b.BossTemplateID, b.BossLv, b.BossHp, b.BossLastTime = wb133Stopped, 1, 1000, serverNow().Unix()+3600
	})
	overtime()
	if b := wb133Boss(t, g, id); b.summoned() {
		t.Fatalf("ended season: %+v", b.WorldBoss)
	}
	// a Dossier boss alive is kept
	must(t, wb133Switch(g, c, wb133Archive))
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPtOld = 100 })
	must(t, wb133Summon(g, c, wb133Archive))
	overtime()
	if b := wb133Boss(t, g, id); b.BossTemplateID != wb133Archive || b.BossHp == 0 {
		t.Fatalf("dossier: %+v", b.WorldBoss)
	}
}

func TestWB133Support(t *testing.T) {
	g, c, id := wb133Client(t)
	cur := openWorldBossSeasonForTest(t)
	support := func(kind uint32) {
		t.Helper()
		must(t, g.handleWorldBossSupport(c, &protobuf.CS_34509{Type: proto.Uint32(kind)}))
	}
	none := func(name string) {
		t.Helper()
		if b := wb133Boss(t, g, id); b.FriendSupport != 0 || b.GuildSupport != 0 || b.WorldSupport != 0 {
			t.Fatalf("%s: support %d %d %d", name, b.FriendSupport, b.GuildSupport, b.WorldSupport)
		}
	}
	support(worldSupportFriend) // no boss
	none("no boss")
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt = 100 })
	must(t, wb133Summon(g, c, cur))
	for _, kind := range []uint32{0, 4} {
		support(kind)
		none("unknown type")
	}
	for kind, get := range map[uint32]func(b *worldBoss) int64{
		worldSupportFriend: func(b *worldBoss) int64 { return b.FriendSupport },
		worldSupportGuild:  func(b *worldBoss) int64 { return b.GuildSupport },
		worldSupportWorld:  func(b *worldBoss) int64 { return b.WorldSupport },
	} {
		before := serverNow().Unix()
		support(kind)
		after := serverNow().Unix()
		if v := get(wb133Boss(t, g, id)); v < before+1800 || v > after+1800 {
			t.Fatalf("type %d: until %d, want %d-%d", kind, v, before+1800, after+1800)
		}
	}
	clear := func(b *worldBoss) { b.FriendSupport, b.GuildSupport, b.WorldSupport = 0, 0, 0 }
	// killed
	wb133Edit(t, g, id, func(b *worldBoss) { clear(b); b.BossHp = 0 })
	support(worldSupportFriend)
	none("killed")
	// expired
	wb133Edit(t, g, id, func(b *worldBoss) { b.BossHp, b.BossLastTime = 1000, serverNow().Unix()-1 })
	support(worldSupportGuild)
	none("expired")
	// a Dossier boss: not everyone
	must(t, wb133Switch(g, c, wb133Archive))
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPtOld = 100 })
	must(t, wb133Summon(g, c, wb133Archive))
	support(worldSupportWorld)
	none("dossier world")
	support(worldSupportFriend)
	if b := wb133Boss(t, g, id); b.FriendSupport == 0 || b.WorldSupport != 0 {
		t.Fatalf("dossier friend: support %d %d", b.FriendSupport, b.WorldSupport)
	}
}

func TestWB133Queries(t *testing.T) {
	g, c, id := wb133Client(t)
	cur := openWorldBossSeasonForTest(t)
	calls := func() {
		t.Helper()
		must(t, g.handleWorldBoss(c, &protobuf.CS_34501{Type: proto.Uint32(0)}))
		for _, boss := range []uint32{id, 99999999} {
			must(t, g.handleWorldBossRank(c, &protobuf.CS_34505{BossId: proto.Uint32(boss)}))
			must(t, g.handleCheckWorldBoss(c, &protobuf.CS_34515{BossId: proto.Uint32(boss)}))
			for _, user := range []uint32{id, id + 1} {
				must(t, g.handleWorldBossFormation(c, &protobuf.CS_34519{BossId: proto.Uint32(boss), UserId: proto.Uint32(user)}))
			}
		}
		must(t, g.handleCacheBossHP(c, &protobuf.CS_34517{BossId: []uint32{id, 99999999}}))
	}
	// CS_34501 makes the row: no boss, level 1
	calls()
	if b := wb133Boss(t, g, id); b.summoned() || b.SelfBossLv != 1 || b.SummonPt != 0 {
		t.Fatalf("first: %+v", b.WorldBoss)
	}
	wb133Edit(t, g, id, func(b *worldBoss) { b.SummonPt = 100 })
	must(t, wb133Summon(g, c, cur))
	snapshot := wb133Boss(t, g, id)
	calls()
	if b := wb133Boss(t, g, id); !reflect.DeepEqual(b.WorldBoss, snapshot.WorldBoss) {
		t.Fatalf("answers changed the boss: %+v, was %+v", b.WorldBoss, snapshot.WorldBoss)
	}
}
