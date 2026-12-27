package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 119 (2026-12-12): activitybosses.go (upstream's bodies, untested until
// now): the server-wide boss HP of the boss battle (CS_26031, type 52) and
// of the DATE A LANE collab boss rush (CS_26081, type 132). The replies stay
// in the client's unexported buffers; what is checked is the HP marks the
// requests timestamp (activity_boss_marks). 4915 (boss 10, 10000 HP, PT page
// 4916) and 50256 (series 1-6, boss 13 of 300 HP, boss 14 of 700) are the
// data's.

const (
	bossAct     = 4915
	bossPtAct   = 4916
	bossOtherPt = 5179 // 5178's PT page
	bossID      = 10
	collabAct   = 50256
)

// bossSet stores data1 and data1_list in the commander's row of activity act.
func bossSet(t *testing.T, game *Game, commander, act, data1 uint32, list []uint32) {
	t.Helper()
	ctx := context.Background()
	row, err := activityState(ctx, game.DB.Queries, commander, activityConfigs[act])
	must(t, err)
	row.Data1, row.Data1List = data1, list
	must(t, game.DB.SaveActivity(ctx, db.SaveActivityParams(row)))
}

// bossMarks are the marks of a boss of activity act and when they were reached.
func bossMarks(t *testing.T, game *Game, act, boss uint32) map[uint32]int64 {
	t.Helper()
	rows, err := game.DB.ListActivityBossMarks(context.Background(), act)
	must(t, err)
	out := map[uint32]int64{}
	for _, row := range rows {
		if row.BossID == boss {
			out[row.Mark] = row.ReachedAt
		}
	}
	return out
}

func markSet(marks map[uint32]int64) []uint32 {
	var out []uint32
	for mark := range marks {
		out = append(out, mark)
	}
	slices.Sort(out)
	return out
}

func bossFixture(t *testing.T) (*Game, *connection.Client, uint32) {
	t.Helper()
	game, player, _ := fullManualFixture(t)
	other, err := game.DB.CreateCommander(context.Background(), db.CreateCommanderParams{
		AccountID: 80001, Name: "BossB", StarterShip: 101171, RegisteredAt: time.Now().Add(-time.Hour).Unix(),
	})
	must(t, err)
	return game, &connection.Client{CommanderID: player.ID}, other.ID
}

func TestBossHpRate(t *testing.T) {
	for _, c := range []struct{ hp, damage, want uint32 }{
		{0, 5, bossHpMax}, // no HP in the data: full
		{10000, 0, 10000},
		{10000, 2500, 7500},
		{10000, 10000, 0},
		{10000, 99999, 0}, // past the HP: 0, not an underflow
		{300, 1, 9966},    // 299/300 rounded down
		{7000, 1, 9998},   // 6999/7000 rounded down
	} {
		if got := bossHpRate(c.hp, c.damage); got != c.want {
			t.Errorf("bossHpRate(%d, %d) = %d, want %d", c.hp, c.damage, got, c.want)
		}
	}
}

func TestActivityBossPageMarks(t *testing.T) {
	game, client, other := bossFixture(t)
	me := client.CommanderID
	config := activityConfigs[bossAct]
	if config.Type != activityTypeBossBattleMark2 || !slices.Equal(activityWorldBossConfigs[config.ConfigID].BossID, []uint32{bossID}) || extraEnemyConfigs[bossID].HP != 10000 {
		t.Fatalf("activity %d: type %d config %d boss %v", bossAct, config.Type, config.ConfigID, activityWorldBossConfigs[config.ConfigID].BossID)
	}
	if got := bossPtActivities(bossAct); !slices.Equal(got, []uint32{bossPtAct}) {
		t.Fatalf("PT pages of %d: %v, want [%d]", bossAct, got, bossPtAct)
	}
	if _, open := openActivity(bossAct, time.Now()); open {
		t.Fatal("4915 is open, the premise of the refusal")
	}
	page := func(act uint32) {
		t.Helper()
		must(t, game.handleActivityBossPage(client, &protobuf.CS_26031{ActId: proto.Uint32(act)}))
	}

	// closed: nothing reached, whatever the PT
	bossSet(t, game, me, bossPtAct, 20000, nil)
	page(bossAct)
	if got := bossMarks(t, game, bossAct, bossID); len(got) != 0 {
		t.Fatalf("a closed boss battle reached %v", got)
	}
	// an open activity of another type: refused too
	openForTest(t, voteAct)
	must(t, game.handleActivityBossPage(client, &protobuf.CS_26031{ActId: proto.Uint32(voteAct)}))
	if rows, err := game.DB.ListActivityBossMarks(context.Background(), voteAct); err != nil || len(rows) != 0 {
		t.Fatalf("the vote stage got marks: %v %v", rows, err)
	}

	openForTest(t, bossAct)
	// another boss's PT page counts nothing
	bossSet(t, game, me, bossPtAct, 0, nil)
	bossSet(t, game, me, bossOtherPt, 20000, nil)
	page(bossAct)
	if got := bossMarks(t, game, bossAct, bossID); len(got) != 0 {
		t.Fatalf("another page's PT reached %v", got)
	}

	// 2000 + 500 of two commanders: exactly 7500 left, the first mark
	bossSet(t, game, me, bossPtAct, 2000, nil)
	bossSet(t, game, other, bossPtAct, 500, nil)
	page(bossAct)
	if got := markSet(bossMarks(t, game, bossAct, bossID)); !slices.Equal(got, []uint32{7500}) {
		t.Fatalf("2500 damage: marks %v, want [7500]", got)
	}

	// a mark keeps the first time it was reached
	manualSQL(t, game, "UPDATE activity_boss_marks SET reached_at=1 WHERE activity_id=? AND boss_id=? AND mark=7500", bossAct, bossID)
	bossSet(t, game, me, bossPtAct, 7000, nil)
	page(bossAct)
	marks := bossMarks(t, game, bossAct, bossID)
	if got := markSet(marks); !slices.Equal(got, []uint32{2500, 5000, 7500}) || marks[7500] != 1 {
		t.Fatalf("7500 damage: marks %v, want 2500 5000 7500 with 7500 at 1", marks)
	}

	// past the HP: every mark, the boss dead
	bossSet(t, game, me, bossPtAct, 12000, nil)
	page(bossAct)
	if got := markSet(bossMarks(t, game, bossAct, bossID)); !slices.Equal(got, []uint32{0, 2500, 5000, 7500}) {
		t.Fatalf("12500 damage: marks %v", got)
	}
}

func TestCollabBossRushMarks(t *testing.T) {
	game, client, other := bossFixture(t)
	me := client.CommanderID
	config := activityConfigs[collabAct]
	if config.Type != activityTypeBossRushDalCollab {
		t.Fatalf("activity %d: type %d", collabAct, config.Type)
	}
	for series, want := range map[uint32][2]uint32{1: {13, 300}, 2: {14, 700}} {
		boss := extraEnemySeriesConfigs[series].BossID
		if len(boss) == 0 || boss[0] != want[0] || extraEnemyConfigs[boss[0]].HP != want[1] {
			t.Fatalf("series %d: boss %v", series, boss)
		}
	}
	rush := func(act uint32) {
		t.Helper()
		must(t, game.handleCollabBossRushData(client, &protobuf.CS_26081{ActId: proto.Uint32(act)}))
	}
	wins := func(series uint32, n int) []uint32 {
		out := make([]uint32, n)
		for i := range out {
			out[i] = series
		}
		return out
	}
	// 200 + 100 wins of series 1 (300 HP: dead), 7 of series 2 (700 HP: 99%)
	bossSet(t, game, me, collabAct, 0, append(wins(1, 200), wins(2, 7)...))
	bossSet(t, game, other, collabAct, 0, wins(1, 100))

	// closed: nothing reached
	rush(collabAct)
	if rows, err := game.DB.ListActivityBossMarks(context.Background(), collabAct); err != nil || len(rows) != 0 {
		t.Fatalf("a closed collab got marks: %v %v", rows, err)
	}
	// a boss battle (type 52) asked as a collab: refused
	openForTest(t, bossAct)
	bossSet(t, game, me, bossPtAct, 20000, nil)
	rush(bossAct)
	if rows, err := game.DB.ListActivityBossMarks(context.Background(), bossAct); err != nil || len(rows) != 0 {
		t.Fatalf("a boss battle asked as a collab got marks: %v %v", rows, err)
	}

	openForTest(t, collabAct)
	rush(collabAct)
	if got := markSet(bossMarks(t, game, collabAct, 13)); !slices.Equal(got, []uint32{0}) {
		t.Fatalf("series 1 (300 wins): marks %v, want [0]", got)
	}
	if got := bossMarks(t, game, collabAct, 14); len(got) != 0 {
		t.Fatalf("series 2 (7 wins): marks %v", got)
	}

	// the death keeps the first time
	manualSQL(t, game, "UPDATE activity_boss_marks SET reached_at=1 WHERE activity_id=? AND boss_id=13", collabAct)
	rush(collabAct)
	if got := bossMarks(t, game, collabAct, 13); got[0] != 1 {
		t.Fatalf("the death's time was rewritten: %v", got)
	}
}
