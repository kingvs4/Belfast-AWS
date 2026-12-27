package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestManualCurrentBeaconCountsOnlySuccessfulOwnBegin(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	ship := addManualFixtureShip(t, g, p.ID, 100)
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{23105, 23106}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	openWorldBossSeasonForTest(t) // 补丁 77: the test needs a current season whatever the date
	boss, err := loadWorldBoss(ctx, g.DB.Queries, p.ID, serverNow())
	if err != nil {
		t.Fatal(err)
	}
	template := currentWorldBoss(serverNow())
	if template == 0 {
		t.Fatal("test data has no current beacon season")
	}
	boss.BossTemplateID, boss.BossLv, boss.BossHp = template, 1, 1000
	boss.BossLastTime = serverNow().Unix() + 3600
	boss.BossFightCount = 0
	if err := boss.save(ctx, g.DB.Queries); err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: p.ID}
	begin := func(owner uint32, ships []uint32) {
		t.Helper()
		if err := g.beginWorldBoss(client, &protobuf.CS_40001{
			System: proto.Uint32(systemWorldBoss), Data: proto.Uint32(owner), ShipIdList: ships,
		}); err != nil {
			t.Fatal(err)
		}
	}
	begin(p.ID+100, []uint32{ship.ID})
	begin(p.ID, nil)
	if got := fixtureTask(t, g, p.ID, 23105).Progress; got != 0 {
		t.Fatalf("refused beginnings counted: %d", got)
	}
	begin(p.ID, []uint32{ship.ID})
	if got := fixtureTask(t, g, p.ID, 23105).Progress; got != 1 {
		t.Fatalf("successful current beacon did not count: %d", got)
	}
	if got := fixtureTask(t, g, p.ID, 23106).Progress; got != 0 {
		t.Fatalf("own beacon incorrectly counted as other: %d", got)
	}
	if got, err := taskCounter(ctx, g.DB.Queries, p.ID, 311, 0); err != nil || got != 1 {
		t.Fatalf("counter got=%d err=%v", got, err)
	}
	// Expired and unaffordable beginnings must roll back rather than add events.
	manualSQL(t, g, "UPDATE world_bosses SET boss_last_time=? WHERE commander_id=?", serverNow().Unix()-1, p.ID)
	begin(p.ID, []uint32{ship.ID})
	manualSQL(t, g, "UPDATE world_bosses SET boss_last_time=? WHERE commander_id=?", serverNow().Unix()+3600, p.ID)
	begin(p.ID, []uint32{ship.ID})
	if got, err := taskCounter(ctx, g.DB.Queries, p.ID, 311, 0); err != nil || got != 1 {
		t.Fatalf("failed repeat doubled counter: %d %v", got, err)
	}
}