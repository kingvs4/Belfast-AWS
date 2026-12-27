package game

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func assistFixture(t *testing.T) (*Game, db.Commander, db.Commander, db.Ship, *worldBoss) {
	t.Helper()
	g, viewer, _ := fullManualFixture(t)
	ctx := context.Background()
	owner, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 99991, Name: "GenuineLocalOwner", StarterShip: 101171, RegisteredAt: serverNow().Unix()})
	if err != nil {
		t.Fatal(err)
	}
	ship := addManualFixtureShip(t, g, viewer.ID, 30)
	addAssistMainShip(t, g, viewer.ID)
	openWorldBossSeasonForTest(t) // 补丁 77: the tests need a current season whatever the date
	boss, err := loadWorldBoss(ctx, g.DB.Queries, owner.ID, serverNow())
	if err != nil {
		t.Fatal(err)
	}
	current := currentWorldBoss(serverNow())
	if current == 0 {
		t.Fatal("no active season in fixture data")
	}
	boss.BossTemplateID, boss.BossLv = current, 1
	boss.BossHp = worldBossLevel(current, 1).HP
	boss.BossLastTime = serverNow().Unix() + 3600
	boss.WorldSupport = serverNow().Unix() + 1800
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	if _, err := acceptTasks(ctx, g.DB.Queries, viewer.ID, []uint32{23105, 23106}, uint32(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	return g, viewer, owner, ship, boss
}

func addAssistMainShip(t *testing.T, g *Game, commander uint32) db.Ship {
	t.Helper()
	var template uint32
	for id := range ownableShips {
		if shipTeam(db.Ship{TemplateID: id}) == teamMain && (template == 0 || id < template) {
			template = id
		}
	}
	if template == 0 {
		t.Fatal("no main ship in reviewed fixture data")
	}
	ship, err := g.DB.CreateShip(context.Background(), NewShip(commander, template))
	if err != nil {
		t.Fatal(err)
	}
	return ship
}

func assistFleet(t *testing.T, g *Game, commander uint32) []uint32 {
	t.Helper()
	ships, err := g.DB.ListShipsByCommander(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uint32
	for _, ship := range ships {
		if shipTeam(ship) == teamMain || shipTeam(ship) == teamVanguard {
			ids = append(ids, ship.ID)
		}
	}
	return ids
}

func assistBattleKey(t *testing.T, g *Game, commander uint32) uint32 {
	t.Helper()
	entry, err := g.DB.PendingWorldBossAssist(context.Background(), commander)
	if err != nil || entry.BattleKey == 0 || entry.BattleKey >= 10000 {
		t.Fatalf("missing committed battle key: %+v, %v", entry, err)
	}
	return entry.BattleKey
}

func TestWorldBossAssistVisibilityScopesNoPhantomRows(t *testing.T) {
	g, viewer, owner, _, boss := assistFixture(t)
	ctx, now := context.Background(), serverNow()
	visible := func(want bool) {
		t.Helper()
		got, err := visibleWorldBoss(ctx, g.DB.Queries, viewer.ID, owner.ID, now)
		if err != nil || (got != nil) != want {
			t.Fatalf("visible=%v want=%v err=%v", got != nil, want, err)
		}
	}
	visible(true)
	boss.WorldSupport = 0
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	visible(false)
	boss.FriendSupport = now.Unix() + 1800
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	visible(false)
	manualSQL(t, g, "INSERT INTO friends VALUES(?,?,?)", viewer.ID, owner.ID, now.Unix())
	visible(true)
	manualSQL(t, g, "DELETE FROM friends WHERE commander_id=?", viewer.ID)
	boss.FriendSupport = 0
	boss.GuildSupport = now.Unix() + 1800
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	visible(false)
	manualSQL(t, g, "INSERT INTO guilds(id,name,policy,faction,created_at) VALUES(100001,'AssistGuild',1,1,1)")
	for _, id := range []uint32{viewer.ID, owner.ID} {
		manualSQL(t, g, "INSERT INTO guild_members(commander_id,guild_id,duty,join_time) VALUES(?,100001,4,1)", id)
	}
	visible(true)
	boss.BossLastTime = now.Unix() - 1
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	visible(false)
	if b, err := visibleWorldBoss(ctx, g.DB.Queries, viewer.ID, 9999999, now); err != nil || b != nil {
		t.Fatal("missing boss visible", err)
	}
	rows, err := g.DB.HandbookRows(ctx, "SELECT count(*) FROM world_bosses")
	if err != nil || rows[0][0] != 1 {
		t.Fatal("guessed ID created phantom boss rows", rows, err)
	}
}

func TestWorldBossAssistDefeatedPushVisibilityDoesNotPermitNewBattle(t *testing.T) {
	g, viewer, owner, _, boss := assistFixture(t)
	ctx, now := context.Background(), serverNow()
	boss.BossHp = 0
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	if visible, err := visibleWorldBossState(ctx, g.DB.Queries, viewer.ID, owner.ID, now, true); err != nil || visible == nil {
		t.Fatal("shared defeated boss final push hidden", err)
	}
	if visible, err := visibleWorldBoss(ctx, g.DB.Queries, viewer.ID, owner.ID, now); err != nil || visible != nil {
		t.Fatal("defeated boss became fightable", err)
	}
	for _, change := range []func(){func() { boss.WorldSupport = 0 }, func() { boss.WorldSupport = now.Unix() + 1800; boss.BossLastTime = now.Unix() - 1 }} {
		change()
		if err := boss.save(ctx, g.DB.Queries); err != nil {
			t.Fatal(err)
		}
		if visible, err := visibleWorldBossState(ctx, g.DB.Queries, viewer.ID, owner.ID, now, true); err != nil || visible != nil {
			t.Fatal("final push bypassed permission/expiry", err)
		}
	}
}

func TestWorldBossAssistBeginFinishAttemptsDamageRewardNoReplay(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	begin := &protobuf.CS_40001{System: proto.Uint32(systemWorldBoss), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, viewer.ID)}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	count, err := g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if err != nil || count != 1 {
		t.Fatal("begin did not spend one assist attempt", count, err)
	}
	if fixtureTask(t, g, viewer.ID, 23106).Progress != 1 || fixtureTask(t, g, viewer.ID, 23105).Progress != 0 {
		t.Fatal("other/own tasks mixed")
	}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	count, _ = g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if count != 1 {
		t.Fatal("pending duplicate began again")
	}
	level := worldBossLevel(boss.BossTemplateID, boss.BossLv)
	damage := level.HP / 5
	finish := &protobuf.CS_40003{System: proto.Uint32(systemWorldBoss), Data: proto.Uint32(owner.ID), Key: proto.Uint32(assistBattleKey(t, g, viewer.ID)),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship.ID)}},
		EnemyInfo:  []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(level.EnemyID), DamageTaken: proto.Uint32(damage)}}}
	if err := g.finishWorldBoss(client, finish); err != nil {
		t.Fatal(err)
	}
	row, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil || row.BossHp != level.HP-damage || row.BossDamage != 0 {
		t.Fatal("wrong owner damage attribution", row, err)
	}
	assists, err := g.DB.WorldBossAssists(ctx, owner.ID, boss.BossLastTime)
	if err != nil || len(assists) != 1 || assists[0].Damage != damage || assists[0].PendingAt != 0 {
		t.Fatal("assist damage/receipt missing", assists, err)
	}
	pt, err := g.DB.HandbookRows(ctx, "SELECT pt FROM meta_pts WHERE commander_id=? AND group_id=?", viewer.ID, worldBossTemplates[boss.BossTemplateID].MetaID)
	if err != nil || pt[0][0] != int64(worldBossAssistPt(1, damage, level.HP)) {
		t.Fatal("assist reward mismatch", pt, err)
	}
	if err := g.finishWorldBoss(client, finish); err != nil {
		t.Fatal(err)
	}
	again, _ := g.DB.HandbookRows(ctx, "SELECT pt FROM meta_pts WHERE commander_id=? AND group_id=?", viewer.ID, worldBossTemplates[boss.BossTemplateID].MetaID)
	if again[0][0] != pt[0][0] {
		t.Fatal("finish replay gave reward twice")
	}
	for n := uint32(1); n < worldBossAssistMax; n++ {
		if err := g.beginWorldBoss(client, begin); err != nil {
			t.Fatal(err)
		}
		// Abandoning consumes an attempt but grants no reward.
		if err := g.DB.ClearPendingWorldBossAssists(ctx, viewer.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	count, _ = g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if count != worldBossAssistMax {
		t.Fatal("daily assist maximum bypassed", count)
	}
	manualSQL(t, g, "UPDATE world_boss_assist_attempts_v1 SET day=? WHERE commander_id=?", startOfDay(serverNow()).Unix()-86400, viewer.ID)
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	count, _ = g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if count != 1 {
		t.Fatal("next-day attempt reset failed")
	}
	updated, _ := g.DB.GetShip(ctx, db.GetShipParams{ID: ship.ID, CommanderID: viewer.ID})
	if updated.Level != ship.Level || updated.Exp != ship.Exp || updated.Energy != ship.Energy {
		t.Fatal("META assist altered ship EXP/morale")
	}
}

func TestWorldBossAssistPublishedRewardBands(t *testing.T) {
	for _, r := range []struct{ damage, expected uint32 }{{0, 59}, {1, 63}, {100, 63}, {101, 67}, {250, 67}, {251, 71}, {450, 71}, {451, 73}, {700, 73}, {701, 75}, {1000, 75}} {
		if got := worldBossAssistPt(15, r.damage, 1000); got != r.expected {
			t.Fatalf("damage %d: %d != %d", r.damage, got, r.expected)
		}
	}
}

func TestWorldBossAssistFormationAndMalformedFinishNoMutation(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	fleet := assistFleet(t, g, viewer.ID)
	if len(fleet) != 2 {
		t.Fatalf("expected one front and one main fixture, got %v", fleet)
	}
	for _, ids := range [][]uint32{{fleet[0]}, {fleet[1]}, {fleet[0], fleet[0]}, {ship.ID, 9999999}} {
		if err := g.beginWorldBoss(client, &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: ids}); err != nil {
			t.Fatal(err)
		}
		count, err := g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
		if err != nil || count != 0 {
			t.Fatal("invalid formation spent an attempt", count, err)
		}
		if _, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID); err == nil {
			t.Fatal("invalid formation created pending receipt")
		}
	}
	if err := g.beginWorldBoss(client, &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: fleet}); err != nil {
		t.Fatal(err)
	}
	level := worldBossLevel(boss.BossTemplateID, boss.BossLv)
	valid := &protobuf.CS_40003{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), Key: proto.Uint32(assistBattleKey(t, g, viewer.ID)),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship.ID), HpRest: proto.Uint32(fullHP)}},
		EnemyInfo:  []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(level.EnemyID), DamageTaken: proto.Uint32(100)}}}
	before, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, modify := range []func(*protobuf.CS_40003){
		func(r *protobuf.CS_40003) { r.Key = nil },
		func(r *protobuf.CS_40003) { r.Key = proto.Uint32(0) },
		func(r *protobuf.CS_40003) { r.Key = proto.Uint32(valid.GetKey() + 1) },
		func(r *protobuf.CS_40003) { r.Statistics = nil },
		func(r *protobuf.CS_40003) { r.EnemyInfo = nil },
		func(r *protobuf.CS_40003) { r.Statistics[0].ShipId = proto.Uint32(9999999) },
		func(r *protobuf.CS_40003) {
			r.Statistics = append(r.Statistics, proto.Clone(r.Statistics[0]).(*protobuf.STATISTICSINFO))
		},
		func(r *protobuf.CS_40003) { r.Statistics[0].HpRest = proto.Uint32(fullHP + 1) },
		func(r *protobuf.CS_40003) { r.EnemyInfo[0].EnemyId = proto.Uint32(level.EnemyID + 1) },
		func(r *protobuf.CS_40003) {
			r.EnemyInfo = append(r.EnemyInfo, proto.Clone(r.EnemyInfo[0]).(*protobuf.ENEMYINFO))
		},
		func(r *protobuf.CS_40003) { r.Data = proto.Uint32(owner.ID + 999) },
	} {
		bad := proto.Clone(valid).(*protobuf.CS_40003)
		modify(bad)
		if err := g.finishWorldBoss(client, bad); err != nil {
			t.Fatal(err)
		}
		after, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("invalid finish consumed/modified pending receipt", after, err)
		}
		afterBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
		if err != nil || !reflect.DeepEqual(beforeBoss, afterBoss) {
			t.Fatal("invalid finish modified owner", err)
		}
		rows, err := g.DB.HandbookRows(ctx, "SELECT count(*) FROM meta_pts WHERE commander_id=?", viewer.ID)
		if err != nil || rows[0][0] != 0 {
			t.Fatal("invalid finish granted reward", rows, err)
		}
	}
	if err := g.finishWorldBoss(client, valid); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID); err == nil {
		t.Fatal("valid finish did not consume pending receipt")
	}
}

func TestWorldBossAssistIllegalBeginAndThirtyParticipantCap(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	for _, ids := range [][]uint32{nil, {ship.ID, ship.ID}, {9999999}} {
		if err := g.beginWorldBoss(client, &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: ids}); err != nil {
			t.Fatal(err)
		}
	}
	count, _ := g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if count != 0 || fixtureTask(t, g, viewer.ID, 23106).Progress != 0 {
		t.Fatal("illegal beginning spent/count")
	}
	for i := uint32(0); i < worldBossFighterMax; i++ {
		p, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 80000 + i, Name: "LimitParticipant", StarterShip: 101171, RegisteredAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := g.DB.SaveWorldBossAssist(ctx, db.WorldBossAssist{Owner: owner.ID, Commander: p.ID, ExpiresAt: boss.BossLastTime, Ships: []byte("[]"), Template: boss.BossTemplateID, Level: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.beginWorldBoss(client, &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, viewer.ID)}); err != nil {
		t.Fatal(err)
	}
	count, _ = g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if count != 0 {
		t.Fatal("31st participant consumed attempt")
	}
}

func TestWorldBossAssistArchiveNoRewardQuitAndConcurrentFinishes(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	var archive uint32
	for id := range worldBossTemplates {
		if archivedWorldBoss(id) {
			archive = id
			break
		}
	}
	if archive == 0 {
		t.Fatal("no archive fixture")
	}
	boss.BossTemplateID = archive
	boss.BossLv = 15
	boss.BossHp = worldBossLevel(archive, 15).HP
	boss.WorldSupport = 0
	boss.FriendSupport = serverNow().Unix() + 1800
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	manualSQL(t, g, "INSERT INTO friends VALUES(?,?,?)", viewer.ID, owner.ID, serverNow().Unix())
	begin := &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, viewer.ID)}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	if err := g.handleQuitBattle(client, &protobuf.CS_40005{System: proto.Uint32(50)}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID); err == nil {
		t.Fatal("quit kept pending reward")
	}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	level := worldBossLevel(archive, 15)
	finish := &protobuf.CS_40003{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), Key: proto.Uint32(assistBattleKey(t, g, viewer.ID)), Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship.ID)}},
		EnemyInfo: []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(level.EnemyID), DamageTaken: proto.Uint32(100)}}}
	if err := g.finishWorldBoss(client, finish); err != nil {
		t.Fatal(err)
	}
	count, _ := g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
	if count != 0 || fixtureTask(t, g, viewer.ID, 23106).Progress != 0 {
		t.Fatal("archive burned current attempt/manual")
	}
	rows, err := g.DB.HandbookRows(ctx, "SELECT count(*) FROM meta_pts WHERE commander_id=?", viewer.ID)
	if err != nil || rows[0][0] != 0 {
		t.Fatal("archive assist granted reward")
	}
	// Two real helpers settle overkill concurrently; SQLite transactions must
	// preserve the HP floor and individually consume their pending receipts.
	boss.BossTemplateID = currentWorldBoss(serverNow())
	boss.BossLv = 1
	boss.BossHp = 100
	boss.FriendSupport = 0
	boss.WorldSupport = serverNow().Unix() + 1800
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	second, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 99121, Name: "SecondHelper", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	secondShip := addManualFixtureShip(t, g, second.ID, 30)
	addAssistMainShip(t, g, second.ID)
	secondClient := &connection.Client{CommanderID: second.ID}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	if err := g.beginWorldBoss(secondClient, &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, second.ID)}); err != nil {
		t.Fatal(err)
	}
	enemy := worldBossLevel(boss.BossTemplateID, 1).EnemyID
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for _, pair := range []struct {
		client *connection.Client
		ship   uint32
	}{{client, ship.ID}, {secondClient, secondShip.ID}} {
		key := assistBattleKey(t, g, pair.client.CommanderID)
		wg.Add(1)
		go func(c *connection.Client, id, key uint32) {
			defer wg.Done()
			errors <- g.finishWorldBoss(c, &protobuf.CS_40003{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), Key: proto.Uint32(key),
				Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(id)}}, EnemyInfo: []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(enemy), DamageTaken: proto.Uint32(100)}}})
		}(pair.client, pair.ship, key)
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	row, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil || row.BossHp != 0 {
		t.Fatal("concurrent overkill HP", row, err)
	}
	for _, id := range []uint32{viewer.ID, second.ID} {
		if _, err := g.DB.PendingWorldBossAssist(ctx, id); err == nil {
			t.Fatal("concurrent receipt not consumed")
		}
	}
}

func TestWorldBossAssistStaleKeyAndBossSnapshotNoMutation(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	begin := &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, viewer.ID)}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	oldKey := assistBattleKey(t, g, viewer.ID)
	if err := g.handleQuitBattle(client, &protobuf.CS_40005{System: proto.Uint32(50)}); err != nil {
		t.Fatal(err)
	}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	key := assistBattleKey(t, g, viewer.ID)
	if key == oldKey {
		t.Fatal("new beginning reused last battle key")
	}
	level := worldBossLevel(boss.BossTemplateID, boss.BossLv)
	finish := &protobuf.CS_40003{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), Key: proto.Uint32(key),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship.ID)}},
		EnemyInfo:  []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(level.EnemyID), DamageTaken: proto.Uint32(100)}}}
	assertRefusedNoMutation := func(request *protobuf.CS_40003) {
		t.Helper()
		before, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
		if err != nil {
			t.Fatal(err)
		}
		beforeBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := g.finishWorldBoss(client, request); err != nil {
			t.Fatal(err)
		}
		after, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("invalid receipt consumed", err)
		}
		afterBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
		if err != nil || !reflect.DeepEqual(beforeBoss, afterBoss) {
			t.Fatal("invalid receipt changed owner", err)
		}
		points, err := g.DB.HandbookRows(ctx, "SELECT count(*) FROM meta_pts WHERE commander_id=?", viewer.ID)
		if err != nil || points[0][0] != 0 {
			t.Fatal("invalid receipt granted points", points, err)
		}
		count, err := g.DB.WorldBossAssistAttempts(ctx, viewer.ID, startOfDay(serverNow()).Unix())
		if err != nil || count != 2 {
			t.Fatal("invalid finish changed attempts", count, err)
		}
	}
	stale := proto.Clone(finish).(*protobuf.CS_40003)
	stale.Key = proto.Uint32(oldKey)
	assertRefusedNoMutation(stale)
	for _, query := range []string{
		"UPDATE world_bosses SET boss_lv=boss_lv+1 WHERE commander_id=?",
		"UPDATE world_bosses SET boss_last_time=boss_last_time+1 WHERE commander_id=?",
		"UPDATE world_bosses SET boss_template_id=0 WHERE commander_id=?",
	} {
		manualSQL(t, g, query, owner.ID)
		assertRefusedNoMutation(finish)
		if err := boss.save(ctx, g.DB.Queries); err != nil {
			t.Fatal(err)
		}
	}
	manualSQL(t, g, "UPDATE world_boss_assist_participants_v2 SET pending_at=? WHERE commander_id=?", serverNow().Unix()-1801, viewer.ID)
	assertRefusedNoMutation(finish)
	manualSQL(t, g, "UPDATE world_boss_assist_participants_v2 SET pending_at=?,battle_key=0 WHERE commander_id=?", serverNow().Unix(), viewer.ID)
	assertRefusedNoMutation(finish)
	// An old v1 keyless receipt cannot grant, but also cannot lock out a new
	// legitimate beginning; spent attempts and ranking damage remain stored.
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	finish.Key = proto.Uint32(assistBattleKey(t, g, viewer.ID))
	if err := g.finishWorldBoss(client, finish); err != nil {
		t.Fatal(err)
	}
	row, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil || row.BossHp != level.HP-100 {
		t.Fatal("valid replacement receipt failed", row, err)
	}
}

func TestWorldBossAssistGenerationOwnerClaimLateFinishAndReplacement(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	begin := &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, viewer.ID)}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	entry, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil || entry.Generation == 0 {
		t.Fatal("missing generation", entry, err)
	}
	level := worldBossLevel(entry.Template, entry.Level)
	finish := &protobuf.CS_40003{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), Key: proto.Uint32(entry.BattleKey),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship.ID)}},
		EnemyInfo:  []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(level.EnemyID), DamageTaken: proto.Uint32(100)}}}
	// A real owner award retires the defeated generation, not the helper's
	// paid pending battle. Two concurrent duplicate finishes still award once.
	manualSQL(t, g, "UPDATE world_bosses SET boss_hp=0 WHERE commander_id=?", owner.ID)
	ownerClient := &connection.Client{CommanderID: owner.ID}
	if err := g.handleWorldBossAward(ownerClient, &protobuf.CS_34511{BossId: proto.Uint32(owner.ID)}); err != nil {
		t.Fatal(err)
	}
	gen, err := g.DB.WorldBossAssistGeneration(ctx, entry.Generation)
	if err != nil || !gen.Retired || !gen.Defeated {
		t.Fatal("owner award failed to preserve defeated generation", gen, err)
	}
	ownerPt, err := g.DB.HandbookRows(ctx, "SELECT pt FROM meta_pts WHERE commander_id=?", owner.ID)
	if err != nil || ownerPt[0][0] != int64(worldBossKillPt(1)) {
		t.Fatal("owner reward", ownerPt, err)
	}
	if err := g.handleWorldBossAward(ownerClient, &protobuf.CS_34511{BossId: proto.Uint32(owner.ID)}); err != nil {
		t.Fatal(err)
	}
	// New boss deliberately has the exact same public identity fields. Only
	// the committed generation distinguishes it from the previous summon.
	var replacement int64
	err = g.DB.InTx(ctx, func(q *db.Queries) error {
		if err := boss.save(ctx, q); err != nil {
			return err
		}
		var err error
		replacement, err = q.EnsureWorldBossAssistGeneration(ctx, boss.WorldBoss, true)
		return err
	})
	if err != nil || replacement == entry.Generation {
		t.Fatal("replacement generation reused", replacement, err)
	}
	beforeBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- g.finishWorldBoss(client, finish) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	afterBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil || !reflect.DeepEqual(beforeBoss, afterBoss) {
		t.Fatal("old finish damaged replacement boss", err)
	}
	pt, err := g.DB.HandbookRows(ctx, "SELECT pt FROM meta_pts WHERE commander_id=?", viewer.ID)
	if err != nil || pt[0][0] != int64(worldBossAssistPt(1, 100, level.HP)) {
		t.Fatal("late finish lost/doubled reward", pt, err)
	}
	ownerAfter, err := g.DB.HandbookRows(ctx, "SELECT pt FROM meta_pts WHERE commander_id=?", owner.ID)
	if err != nil || !reflect.DeepEqual(ownerPt, ownerAfter) {
		t.Fatal("duplicate owner claim", ownerAfter, err)
	}
	assists, err := g.DB.WorldBossAssists(ctx, owner.ID, boss.BossLastTime)
	if err != nil || len(assists) != 0 {
		t.Fatal("old ranking leaked into identical replacement", assists, err)
	}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	next, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil || next.Generation != replacement || next.BattleKey == entry.BattleKey || next.Damage != 0 {
		t.Fatal("new receipt carries old generation/key/ranking", next, err)
	}
	if err := g.finishWorldBoss(client, finish); err != nil {
		t.Fatal(err)
	}
	still, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil || !reflect.DeepEqual(next, still) {
		t.Fatal("old key consumed new receipt", still, err)
	}
}

func TestWorldBossAssistExpiredGenerationAndRewardFailureRollback(t *testing.T) {
	g, viewer, owner, ship, boss := assistFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: viewer.ID}
	begin := &protobuf.CS_40001{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), ShipIdList: assistFleet(t, g, viewer.ID)}
	if err := g.beginWorldBoss(client, begin); err != nil {
		t.Fatal(err)
	}
	entry, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	level := worldBossLevel(entry.Template, entry.Level)
	finish := &protobuf.CS_40003{System: proto.Uint32(50), Data: proto.Uint32(owner.ID), Key: proto.Uint32(entry.BattleKey),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship.ID)}},
		EnemyInfo:  []*protobuf.ENEMYINFO{{EnemyId: proto.Uint32(level.EnemyID), DamageTaken: proto.Uint32(100)}}}
	beforeBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	manualSQL(t, g, "CREATE TRIGGER fail_assist_reward BEFORE INSERT ON meta_pts BEGIN SELECT RAISE(ABORT,'isolated reward failure'); END")
	if err := g.finishWorldBoss(client, finish); err == nil {
		t.Fatal("injected storage failure silently accepted")
	}
	after, err := g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil || !reflect.DeepEqual(entry, after) {
		t.Fatal("failed reward consumed receipt", after, err)
	}
	afterBoss, err := g.DB.GetWorldBoss(ctx, owner.ID)
	if err != nil || !reflect.DeepEqual(beforeBoss, afterBoss) {
		t.Fatal("failed reward persisted HP", err)
	}
	manualSQL(t, g, "DROP TRIGGER fail_assist_reward")
	// Abandoned, living generations do not gain the defeated-boss exception.
	err = g.DB.InTx(ctx, func(q *db.Queries) error { return q.RetireWorldBossAssistGeneration(ctx, boss.WorldBoss) })
	if err != nil {
		t.Fatal(err)
	}
	if err := g.finishWorldBoss(client, finish); err != nil {
		t.Fatal(err)
	}
	after, err = g.DB.PendingWorldBossAssist(ctx, viewer.ID)
	if err != nil || !reflect.DeepEqual(entry, after) {
		t.Fatal("expired generation consumed receipt", after, err)
	}
	rows, err := g.DB.HandbookRows(ctx, "SELECT count(*) FROM meta_pts WHERE commander_id=?", viewer.ID)
	if err != nil || rows[0][0] != 0 {
		t.Fatal("abandoned generation awarded points", rows, err)
	}
}
