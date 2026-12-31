package game

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func (f brFixture) stored(t *testing.T) db.CommanderBossRush {
	t.Helper()
	row, err := f.g.DB.GetBossRush(t.Context(), f.player.ID)
	must(t, err)
	return row
}

func (f brFixture) oil(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.player.ID, ResourceOil)
}

func TestBossRushStorageReopen(t *testing.T) {
	other := newBossRushFixture(t)
	other.save(t, map[uint32][]uint32{70010: {other.surface[0]}})
	other.start(t, 7001, []uint32{70010}, nil)
	otherRow := other.stored(t)

	path := filepath.Join(t.TempDir(), "rush.db")
	open := func() *Game {
		t.Helper()
		store, err := db.Open(path)
		must(t, err)
		return &Game{DB: store}
	}
	g := open()
	p, err := g.DB.CreateCommander(t.Context(), db.CreateCommanderParams{
		AccountID: 1, Name: "Rush", StarterShip: 101171, RegisteredAt: time.Now().Unix(),
	})
	must(t, err)
	if p.ID != other.player.ID {
		t.Fatal("expected equal commander IDs in independent stores")
	}
	f := brFixture{g: g, player: p, client: &connection.Client{CommanderID: p.ID}}
	t.Cleanup(func() { must(t, f.g.DB.Close()) })
	reopen := func() {
		t.Helper()
		must(t, f.g.DB.Close())
		f.g = open()
		f.client = &connection.Client{CommanderID: p.ID}
	}
	a, b := addManualFixtureShip(t, g, p.ID, 30).ID, addManualFixtureShip(t, g, p.ID, 30).ID
	manualSQL(t, g, "INSERT INTO commander_resources(commander_id,resource_id,amount) VALUES(?,2,100000)", p.ID)
	f.clear(t, 7001)
	e := brExpeditions(t, 7002)
	f.save(t, map[uint32][]uint32{70020: {a}, 70021: {b}})
	f.start(t, 7002, []uint32{70020, 70021}, nil)
	row := f.stored(t)
	if row.ActivityID != brActivity || row.SeriesID != 7002 || row.Mode != 2 || row.StartedAt == 0 {
		t.Fatalf("initial round: %+v", row)
	}
	reopen()
	f.begin(t, e[0], a)
	paid := f.oil(t)
	pending := f.run(t).PendingID
	reopen()
	f.begin(t, e[0], a)
	if pending == 0 || f.run(t).PendingID != pending || f.oil(t) != paid {
		t.Fatal("repeated start changed the paid beginning")
	}
	f.finish(t, e[0], scoreS, a)
	first := f.run(t)
	if len(first.Results) != 1 || first.PendingID != 0 || first.done() {
		t.Fatalf("first result: %+v", first)
	}
	reopen()
	f.save(t, map[uint32][]uint32{70021: {a}})
	f.begin(t, e[1], a)
	if f.run(t).PendingID != 0 {
		t.Fatal("fleet edit replaced the in-progress team")
	}
	f.begin(t, e[1], b)
	f.finish(t, e[1], scoreS, b)
	last := f.run(t)
	if len(last.Results) != 2 || !last.won || !proto.Equal(first.Results[0], last.Results[0]) {
		t.Fatalf("second result: %+v", last)
	}
	trail := reflect.ValueOf(f.client).Elem().FieldByName("trailBuffer").Bytes()
	frame, err := protocol.ReadFrame(bytes.NewReader(trail))
	must(t, err)
	var settlement protobuf.SC_40009
	must(t, proto.Unmarshal(frame[protocol.HeaderSize:], &settlement))
	if len(frame) != len(trail) || protocol.ParseHeader(frame).ID != 40009 || settlement.GetSystem() != systemBossRush ||
		settlement.GetArg1() != 7002 || len(settlement.GetRe40004()) != 2 {
		t.Fatalf("unexpected settlement: %v", &settlement)
	}
	for i, reply := range last.Results {
		if !proto.Equal(protocol.FillRequired(reply), settlement.GetRe40004()[i]) {
			t.Fatalf("settlement lost reply %d", i)
		}
	}
	reopen()
	before := f.oil(t)
	f.claim(t)
	reopen()
	f.claim(t)
	settled := f.stored(t)
	var progress bossRushProgress
	must(t, json.Unmarshal([]byte(settled.Battles), &progress))
	if f.run(t) != nil || !progress.Settled || len(progress.Results) != 2 || f.pt(t) != 165 ||
		f.oil(t) != before-last.EndOil || settled.StartedAt != row.StartedAt || rushRecords(t, f.g, p.ID)[7002] == 0 {
		t.Fatalf("claim did not settle once: %+v", settled)
	}
	info := activityPTInfo(t, f.g, p, brActivity)
	if info.GetData1() != 0 || !slices.Equal(info.GetData2List(), []uint32{7001}) || !slices.Equal(info.GetData3List(), []uint32{7002}) {
		t.Fatalf("reopened activity: %v", info)
	}
	if other.stored(t) != otherRow || other.pt(t) != 0 {
		t.Fatal("another database with the same commander ID changed")
	}
}

func TestBossRushStorageRollbackAndClaim(t *testing.T) {
	f := newBossRushFixture(t)
	id, ship := f.player.ID, f.surface[0]
	e := brExpeditions(t, 7001)[0]
	f.save(t, map[uint32][]uint32{70010: {ship}})
	f.start(t, 7001, []uint32{70010}, nil)
	failSave := func(action func() error) {
		t.Helper()
		before, oil, pt := f.stored(t), f.oil(t), f.pt(t)
		ships, err := shipsByID(t.Context(), f.g.DB.Queries, id, []uint32{ship})
		must(t, err)
		player, err := f.g.DB.GetCommander(t.Context(), id)
		must(t, err)
		manualSQL(t, f.g, "CREATE TRIGGER fail_rush BEFORE UPDATE ON commander_boss_rush BEGIN SELECT RAISE(ABORT,'rush save failed'); END")
		err = action()
		manualSQL(t, f.g, "DROP TRIGGER fail_rush")
		if err == nil || !strings.Contains(err.Error(), "rush save failed") {
			t.Fatalf("expected injected save error, got %v", err)
		}
		after, err := shipsByID(t.Context(), f.g.DB.Queries, id, []uint32{ship})
		must(t, err)
		now, err := f.g.DB.GetCommander(t.Context(), id)
		must(t, err)
		if before != f.stored(t) || oil != f.oil(t) || pt != f.pt(t) || !reflect.DeepEqual(ships, after) || !reflect.DeepEqual(player, now) {
			t.Fatal("failed save left partial progress, oil, exp or drops")
		}
	}
	failSave(func() error {
		return f.g.handleBeginStage(f.client, &protobuf.CS_40001{System: proto.Uint32(systemBossRush), Data: proto.Uint32(e), ShipIdList: []uint32{ship}})
	})
	f.begin(t, e, ship)
	failSave(func() error {
		return f.g.handleFinishStage(f.client, &protobuf.CS_40003{System: proto.Uint32(systemBossRush), Data: proto.Uint32(e),
			Score: proto.Uint32(scoreS), Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(ship)}}})
	})
	f.finish(t, e, scoreS, ship)
	f.finish(t, e, scoreS, ship)
	counts, err := listTaskCounters(t.Context(), f.g.DB.Queries, id)
	must(t, err)
	if counts[taskCounterKey{TaskSubWin, 0}] != 1 || !f.run(t).won {
		t.Fatal("result retry counted the wrong number of wins")
	}
	claim := func() error {
		return f.g.handleActivityOperation(&connection.Client{CommanderID: id}, ops(brActivity, 2, 0, 0))
	}
	failSave(claim)
	if len(rushRecords(t, f.g, id)) != 0 || readBossRushState(state(t, f.g, id, brActivity)).cleared(7001) {
		t.Fatal("failed claim left a handover or clear record")
	}
	oil, cost := f.oil(t), f.run(t).EndOil
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- claim() }()
	}
	for range 2 {
		must(t, <-errs)
	}
	if f.pt(t) != 40 || f.oil(t) != oil-cost || f.run(t) != nil {
		t.Fatal("concurrent claims did not settle exactly once")
	}
}

func TestBossRushStorageGuards(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7001)[0]
	a, b := f.surface[0], f.surface[1]
	f.save(t, map[uint32][]uint32{70010: {a, b}, 70011: {f.sub}})
	f.start(t, 7001, []uint32{70010}, []uint32{70011})
	pause := func(fn func()) {
		t.Helper()
		current := activityConfigs[brActivity]
		closed := current
		closed.Time = gamedata.Window{}
		activityConfigs[brActivity] = closed
		defer func() { activityConfigs[brActivity] = current }()
		before, oil := f.stored(t), f.oil(t)
		fn()
		if before != f.stored(t) || oil != f.oil(t) || f.pt(t) != 0 {
			t.Fatal("stopped activity advanced")
		}
	}
	pause(func() { f.begin(t, e, a) })
	f.begin(t, e, a)
	before := f.stored(t)
	pause(func() { f.finish(t, e, scoreS, a) })
	for _, ids := range [][]uint32{{b}, {f.sub}, {a, a}, {a, b}, {a, f.sub, f.sub}} {
		f.finish(t, e, scoreS, ids...)
	}
	quit := func(system uint32) {
		must(t, f.g.handleQuitBattle(f.client, &protobuf.CS_40005{System: proto.Uint32(system)}))
	}
	quit(systemBossRushEX)
	if f.stored(t) != before {
		t.Fatal("wrong ships or quit system consumed the start")
	}
	pending := f.run(t).PendingID
	quit(systemBossRush)
	f.finish(t, e, scoreS, a)
	if run := f.run(t); pending == 0 || run.PendingID != 0 || run.done() {
		t.Fatal("withdrawal allowed a stale finish")
	}
	f.begin(t, e, a)
	if run := f.run(t); run.PendingID == 0 || run.PendingID == pending {
		t.Fatal("new battle reused a consumed beginning")
	}
	valid := f.stored(t)
	manualSQL(t, f.g, "UPDATE boss_rush_beginnings SET target=0 WHERE commander_id=?", f.player.ID)
	f.finish(t, e, scoreS, a)
	if f.stored(t) != valid {
		t.Fatal("mismatched target was consumed")
	}
	manualSQL(t, f.g, "UPDATE boss_rush_beginnings SET target=? WHERE commander_id=?", e, f.player.ID)
	manualSQL(t, f.g, "UPDATE commander_boss_rush SET battles='{}' WHERE commander_id=?", f.player.ID)
	f.finish(t, e, scoreS, a)
	f.claim(t)
	if f.stored(t).Battles != "{}" || f.pt(t) != 0 {
		t.Fatal("invalid round advanced")
	}
	manualSQL(t, f.g, "UPDATE commander_boss_rush SET battles=? WHERE commander_id=?", valid.Battles, f.player.ID)
	f.finish(t, e, scoreS, a)
	pause(func() { f.claim(t) })
	f.claim(t)
	if f.pt(t) != 40 {
		t.Fatal("refused requests lost the original battle")
	}
}
