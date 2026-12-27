package game

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 126 (2026-12-12): the returning player campaign (reflux.go). Before
// this no test called it: the campaign started at a login
// (startRefluxIfReturning), its sign-in CS_11753 (handleRefluxSign), its
// milestones CS_11755 (handleRefluxPtAward), its tasks claimed through
// CS_20005 (refluxTaskClaim / refluxTaskClaimed). The data: return_player_set
// {10, 30, 90, 14}; the return_* rows' level brackets 10-59 / 60-94 / 95-500;
// sign-in day 1 [2 20001 6] [4 206031 1] [1 2 1000/1200/1500], day 2
// [2 20001 6/6/7] [2 54011 100/120/150] [1 1 2500/3000/3500]; milestone 1
// needs 50 points ([4 100001 1]), milestone 2 100 ([1 2 2250/2600/3100]);
// task 56011 (target 15, reward_date 1, pt_award 80) pays [2 50004 42/56/70].

const (
	rf126Task = 56011
	rf126Next = 56012 // target 10, reward_date 1
)

func rf126Row(t *testing.T, g *Game, commander uint32) (db.CommanderReflux, bool) {
	t.Helper()
	row, err := g.DB.GetReflux(context.Background(), commander)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

// rf126Start sets the commander's level and last_online, then runs what a
// login at now runs.
func rf126Start(t *testing.T, g *Game, commander, level uint32, lastOnline int64, now time.Time) {
	t.Helper()
	ctx := context.Background()
	manualSQL(t, g, "UPDATE commanders SET level = ?, last_online = ? WHERE id = ?", level, lastOnline, commander)
	c, err := g.DB.GetCommander(ctx, commander)
	must(t, err)
	ships, err := g.DB.ListShipsByCommander(ctx, commander)
	must(t, err)
	must(t, g.startRefluxIfReturning(ctx, c, len(ships), now))
}

func rf126Ships(t *testing.T, g *Game, commander, template uint32) int {
	t.Helper()
	ships, err := g.DB.ListShipsByCommander(context.Background(), commander)
	must(t, err)
	n := 0
	for _, ship := range ships {
		if ship.TemplateID == template {
			n++
		}
	}
	return n
}

func rf126Set(t *testing.T, g *Game, commander uint32, set string, args ...any) {
	t.Helper()
	manualSQL(t, g, "UPDATE commander_reflux SET "+set+" WHERE commander_id = ?", append(args, commander)...)
}

func TestRF126StartRules(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	now := time.Now()
	long := now.Add(-31 * day).Unix()

	rf126Start(t, g, id, 9, long, now)
	if row, ok := rf126Row(t, g, id); ok {
		t.Fatalf("level 9 started %+v", row)
	}
	rf126Start(t, g, id, 10, 0, now)
	if row, ok := rf126Row(t, g, id); ok {
		t.Fatalf("never online started %+v", row)
	}
	rf126Start(t, g, id, 10, now.Add(-30*day+time.Minute).Unix(), now)
	if row, ok := rf126Row(t, g, id); ok {
		t.Fatalf("a minute short of 30 days offline started %+v", row)
	}

	// a ship at least, so that a ship count stored as 0 shows
	ll79Ship(t, g, id, cmTemplate(t, cmMain, true))
	ships, err := g.DB.ListShipsByCommander(context.Background(), id)
	must(t, err)
	if len(ships) == 0 {
		t.Fatal("no ship to count")
	}
	last := now.Add(-30 * day).Unix()
	rf126Start(t, g, id, 10, last, now)
	row, ok := rf126Row(t, g, id)
	if !ok {
		t.Fatal("30 days offline at level 10 didn't start")
	}
	want := db.CommanderReflux{CommanderID: id, ReturnLv: 10, ReturnTime: now.Unix(), ShipNumber: uint32(len(ships)), LastOfflineTime: last}
	if row != want {
		t.Fatalf("started %+v, want %+v", row, want)
	}
	for _, task := range refluxTaskIDs() {
		if got := fixtureTask(t, g, id, task); got.SubmitTime != 0 {
			t.Fatalf("task %d handed out claimed %+v", task, got)
		}
	}

	// the campaign under way: points, days, a milestone, a claimed task
	rf126Set(t, g, id, "pt = 80, sign_cnt = 3, sign_last_time = 5, pt_stage = 1")
	manualSQL(t, g, "UPDATE commander_tasks SET progress = 15, submit_time = 7 WHERE commander_id = ? AND task_id = ?", id, rf126Task)
	under := db.CommanderReflux{CommanderID: id, ReturnLv: 10, ReturnTime: now.Unix(), ShipNumber: uint32(len(ships)), LastOfflineTime: last, Pt: 80, SignCnt: 3, SignLastTime: 5, PtStage: 1}

	// 89 days on: still cooling down, nothing touched
	later := now.Add(89 * day)
	rf126Start(t, g, id, 70, later.Add(-31*day).Unix(), later)
	if row, _ := rf126Row(t, g, id); row != under {
		t.Fatalf("restarted during the cooldown: %+v, want %+v", row, under)
	}
	if got := fixtureTask(t, g, id, rf126Task); got.SubmitTime != 7 || got.Progress != 15 {
		t.Fatalf("task %d touched during the cooldown %+v", rf126Task, got)
	}

	// 90 days on: started over at the new level, its tasks again from zero
	later = now.Add(90 * day)
	last = later.Add(-31 * day).Unix()
	rf126Start(t, g, id, 70, last, later)
	row, _ = rf126Row(t, g, id)
	want = db.CommanderReflux{CommanderID: id, ReturnLv: 70, ReturnTime: later.Unix(), ShipNumber: uint32(len(ships)), LastOfflineTime: last}
	if row != want {
		t.Fatalf("restarted %+v, want %+v", row, want)
	}
	if got := fixtureTask(t, g, id, rf126Task); got.SubmitTime != 0 || got.Progress == 15 {
		t.Fatalf("task %d not handed out again %+v", rf126Task, got)
	}
}

func TestRF126LoginStarts(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	t.Cleanup(func() { lgUnwatch(client) })
	last := time.Now().Add(-31 * day).Unix()
	manualSQL(t, g, "UPDATE commanders SET level = 60, last_online = ? WHERE id = ?", last, id)
	start := time.Now()
	lgLogin(t, g, client, 0)
	row, ok := rf126Row(t, g, id)
	if !ok || row.ReturnLv != 60 || row.LastOfflineTime != last || row.ReturnTime < start.Unix() || row.ReturnTime > time.Now().Unix() {
		t.Fatalf("campaign after the login %+v (started %v)", row, ok)
	}
}

func TestRF126Sign(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	sign := func() {
		t.Helper()
		must(t, g.handleRefluxSign(client, &protobuf.CS_11753{}))
	}
	gold := func() uint32 { return voteResource(t, g, id, 2) }

	// no campaign
	before := gold()
	sign()
	if got := gold(); got != before {
		t.Fatalf("signed without a campaign: gold %d, want %d", got, before)
	}

	now := time.Now()
	rf126Start(t, g, id, 60, now.Add(-31*day).Unix(), now)
	gold0, oil0, cubes0 := gold(), voteResource(t, g, id, 1), mgItem(t, g, id, 20001)
	tickets0, ships0 := mgItem(t, g, id, 54011), rf126Ships(t, g, id, 206031)

	// day 1, level 60: bracket 60-94
	sign()
	row, _ := rf126Row(t, g, id)
	if row.SignCnt != 1 || row.SignLastTime < now.Unix() || row.SignLastTime > time.Now().Unix() {
		t.Fatalf("after day 1 %+v", row)
	}
	if got := gold(); got != gold0+1200 {
		t.Fatalf("gold %d after day 1, want %d", got, gold0+1200)
	}
	if got := mgItem(t, g, id, 20001); got != cubes0+6 {
		t.Fatalf("20001 %d after day 1, want %d", got, cubes0+6)
	}
	if got := rf126Ships(t, g, id, 206031); got != ships0+1 {
		t.Fatalf("206031 ships %d after day 1, want %d", got, ships0+1)
	}

	// the same server day again: refused
	sign()
	if row, _ := rf126Row(t, g, id); row.SignCnt != 1 || gold() != gold0+1200 {
		t.Fatalf("signed twice in a day: %+v gold %d", row, gold())
	}
	if !sameServerDay(now, time.Now()) {
		t.Skip("the server day changed during the test")
	}

	// signed yesterday: day 2
	rf126Set(t, g, id, "sign_last_time = ?", now.Add(-day).Unix())
	sign()
	if row, _ := rf126Row(t, g, id); row.SignCnt != 2 {
		t.Fatalf("after day 2 %+v", row)
	}
	if got := mgItem(t, g, id, 54011); got != tickets0+120 {
		t.Fatalf("54011 %d after day 2, want %d", got, tickets0+120)
	}
	if got := voteResource(t, g, id, 1); got != oil0+3000 {
		t.Fatalf("oil %d after day 2, want %d", got, oil0+3000)
	}
	if got := mgItem(t, g, id, 20001); got != cubes0+12 {
		t.Fatalf("20001 %d after day 2, want %d", got, cubes0+12)
	}

	refusedWith := func(name, set string, args ...any) {
		t.Helper()
		rf126Set(t, g, id, set, args...)
		before, row := gold(), func() db.CommanderReflux { r, _ := rf126Row(t, g, id); return r }()
		sign()
		after, _ := rf126Row(t, g, id)
		if after != row || gold() != before {
			t.Fatalf("%s: signed %+v -> %+v, gold %d -> %d", name, row, after, before, gold())
		}
	}
	refusedWith("all 14 days signed", "sign_cnt = ?, sign_last_time = 0", len(refluxSigns))
	refusedWith("level in no bracket", "sign_cnt = 2, sign_last_time = 0, return_lv = 5")
	refusedWith("campaign over", "return_lv = 60, return_time = ?", time.Now().Add(-14*day).Unix())

	// a day short of the end it still runs
	rf126Set(t, g, id, "return_time = ?", time.Now().Add(-13*day).Unix())
	sign()
	if row, _ := rf126Row(t, g, id); row.SignCnt != 3 {
		t.Fatalf("on day 14 of the campaign %+v", row)
	}
}

func TestRF126PtAward(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	claim := func() {
		t.Helper()
		must(t, g.handleRefluxPtAward(client, &protobuf.CS_11755{}))
	}
	gold := func() uint32 { return voteResource(t, g, id, 2) }
	stage := func() uint32 { row, _ := rf126Row(t, g, id); return row.PtStage }

	claim() // no campaign: nothing happens
	now := time.Now()
	rf126Start(t, g, id, 95, now.Add(-31*day).Unix(), now)
	bulins, gold0 := rf126Ships(t, g, id, 100001), gold()

	claim()
	rf126Set(t, g, id, "pt = 49")
	claim()
	if stage() != 0 || rf126Ships(t, g, id, 100001) != bulins {
		t.Fatalf("milestone 1 claimed short of 50 points: stage %d", stage())
	}
	rf126Set(t, g, id, "pt = 50")
	claim()
	if stage() != 1 || rf126Ships(t, g, id, 100001) != bulins+1 {
		t.Fatalf("milestone 1 at 50 points: stage %d, 100001 ships %d", stage(), rf126Ships(t, g, id, 100001))
	}
	claim() // milestone 2 needs 100
	if stage() != 1 || gold() != gold0 {
		t.Fatalf("milestone 2 claimed at 50 points: stage %d gold %d", stage(), gold())
	}
	rf126Set(t, g, id, "pt = 100")
	claim()
	if stage() != 2 || gold() != gold0+3100 {
		t.Fatalf("milestone 2 at level 95: stage %d gold %d, want %d", stage(), gold(), gold0+3100)
	}

	refusedWith := func(name, set string, args ...any) {
		t.Helper()
		rf126Set(t, g, id, set, args...)
		before, row := gold(), func() db.CommanderReflux { r, _ := rf126Row(t, g, id); return r }()
		claim()
		after, _ := rf126Row(t, g, id)
		if after != row || gold() != before {
			t.Fatalf("%s: claimed %+v -> %+v, gold %d -> %d", name, row, after, before, gold())
		}
	}
	refusedWith("all milestones claimed", "pt = 100000, pt_stage = ?", len(refluxPts))
	refusedWith("level in no bracket", "pt_stage = 1, return_lv = 5")
	refusedWith("campaign over", "return_lv = 95, return_time = ?", time.Now().Add(-14*day).Unix())
}

func TestRF126TaskClaim(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	submit := func(task uint32) {
		t.Helper()
		must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(task)}))
	}
	pt := func() uint32 { row, _ := rf126Row(t, g, id); return row.Pt }
	setProgress := func(task, progress uint32) {
		t.Helper()
		manualSQL(t, g, "UPDATE commander_tasks SET progress = ? WHERE commander_id = ? AND task_id = ?", progress, id, task)
	}

	now := time.Now()
	rf126Start(t, g, id, 10, now.Add(-31*day).Unix(), now)
	coins0 := mgItem(t, g, id, 50004)
	setProgress(rf126Task, 15)

	// no day signed yet (reward_date 1): locked
	submit(rf126Task)
	if got := fixtureTask(t, g, id, rf126Task); got.SubmitTime != 0 || pt() != 0 || mgItem(t, g, id, 50004) != coins0 {
		t.Fatalf("locked task claimed %+v pt %d", got, pt())
	}

	// a day signed: the level 10-59 drop instead of the task table's, 80 points
	rf126Set(t, g, id, "sign_cnt = 1")
	submit(rf126Task)
	if got := fixtureTask(t, g, id, rf126Task); got.SubmitTime == 0 {
		t.Fatal("unlocked task not claimed")
	}
	if got := mgItem(t, g, id, 50004); got != coins0+42 {
		t.Fatalf("50004 %d, want %d", got, coins0+42)
	}
	if got := pt(); got != 80 {
		t.Fatalf("points %d after the claim, want 80", got)
	}
	submit(rf126Task) // claimed already
	if got := pt(); got != 80 || mgItem(t, g, id, 50004) != coins0+42 {
		t.Fatalf("claimed twice: points %d", got)
	}

	// short of the target
	setProgress(rf126Next, 9)
	submit(rf126Next)
	if got := fixtureTask(t, g, id, rf126Next); got.SubmitTime != 0 || pt() != 80 {
		t.Fatalf("claimed short of its target %+v", got)
	}
	// the campaign over
	setProgress(rf126Next, 10)
	rf126Set(t, g, id, "return_time = ?", time.Now().Add(-14*day).Unix())
	submit(rf126Next)
	if got := fixtureTask(t, g, id, rf126Next); got.SubmitTime != 0 || pt() != 80 {
		t.Fatalf("claimed after the campaign %+v", got)
	}

	// the points the task gave claim milestone 1
	rf126Set(t, g, id, "return_time = ?", now.Unix())
	bulins := rf126Ships(t, g, id, 100001)
	must(t, g.handleRefluxPtAward(client, &protobuf.CS_11755{}))
	if row, _ := rf126Row(t, g, id); row.PtStage != 1 || rf126Ships(t, g, id, 100001) != bulins+1 {
		t.Fatalf("milestone 1 from the task's points: %+v", row)
	}
}
