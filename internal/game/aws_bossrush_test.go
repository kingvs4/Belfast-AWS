package game

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 29 (夜班修复窗口 2026-12-07): 51402 BossRush, the normal series 7001 / 7002 / 7003.

const (
	brActivity = 51402
	brPT       = 66133 // the 51404 PT item
)

type brFixture struct {
	g        *Game
	client   *connection.Client
	player   db.Commander
	surface  []uint32 // three surface ships
	sub      uint32
	captured *protobuf.SC_40009
}

func newBossRushFixture(t *testing.T) brFixture {
	t.Helper()
	g, p, surface, sub, _ := submarineFixture(t)
	openForTest(t, brActivity)
	openForTest(t, 51404)
	setBossRushRun(p.ID, nil)
	t.Cleanup(func() { setBossRushRun(p.ID, nil) })
	return brFixture{
		g: g, client: &connection.Client{CommanderID: p.ID}, player: p, sub: sub.ID,
		surface: []uint32{surface.ID, addManualFixtureShip(t, g, p.ID, 30).ID, addManualFixtureShip(t, g, p.ID, 30).ID},
	}
}

// save writes the activity's fleets: id -> ships
func (f brFixture) save(t *testing.T, fleets map[uint32][]uint32) {
	t.Helper()
	var groups []*protobuf.GROUPINFO_P11
	for id, ships := range fleets {
		groups = append(groups, &protobuf.GROUPINFO_P11{Id: proto.Uint32(id), ShipList: ships})
	}
	if err := f.g.handleEditActivityFleet(f.client, &protobuf.CS_11204{ActivityId: proto.Uint32(brActivity), GroupList: groups}); err != nil {
		t.Fatal(err)
	}
}

func (f brFixture) start(t *testing.T, series uint32, list, list2 []uint32) {
	t.Helper()
	req := &protobuf.CS_11202{ActivityId: proto.Uint32(brActivity), Cmd: proto.Uint32(1), Arg1: proto.Uint32(series), ArgList: list, ArgList2: list2}
	if err := f.g.handleActivityOperation(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f brFixture) begin(t *testing.T, expedition uint32, ships ...uint32) {
	t.Helper()
	req := &protobuf.CS_40001{System: proto.Uint32(systemBossRush), Data: proto.Uint32(expedition), ShipIdList: ships}
	if err := f.g.handleBeginStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f brFixture) finish(t *testing.T, expedition, score uint32, ships ...uint32) {
	t.Helper()
	var stats []*protobuf.STATISTICSINFO
	for _, id := range ships {
		stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)})
	}
	req := &protobuf.CS_40003{System: proto.Uint32(systemBossRush), Data: proto.Uint32(expedition), Score: proto.Uint32(score), Statistics: stats, KillIdList: []uint32{1}}
	if err := f.g.handleFinishStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f brFixture) claim(t *testing.T) {
	t.Helper()
	req := &protobuf.CS_11202{ActivityId: proto.Uint32(brActivity), Cmd: proto.Uint32(2)}
	if err := f.g.handleActivityOperation(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f brFixture) pt(t *testing.T) uint32 { t.Helper(); return walletPT(t, f.g, f.player.ID, brPT) }

// clear marks series as cleared (the prerequisite of the next one)
func (f brFixture) clear(t *testing.T, series ...uint32) {
	t.Helper()
	if _, _, err := f.g.commit(context.Background(), f.player.ID, func(tx *Tx) error {
		st, err := activityState(tx.ctx, tx.Queries, tx.commanderID, activityConfigs[brActivity])
		if err != nil {
			return err
		}
		data, _ := json.Marshal(bossRushState{Pass: series})
		st.StrData1 = string(data)
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(st))
	}); err != nil {
		t.Fatal(err)
	}
}

func brExpeditions(t *testing.T, series uint32) []uint32 {
	t.Helper()
	row, ok := bossRushSeries[series]
	if !ok {
		t.Fatalf("no series %d", series)
	}
	return row.Expedition
}

func TestBossRushOnlyTheNormalSeriesAreServed(t *testing.T) {
	fullManualFixture(t)
	config := activityConfigs[brActivity]
	// 补丁 91: the E.X series 7005 (5 battles) is served too, and pays nothing
	for series, battles := range map[uint32]int{7001: 1, 7002: 2, 7003: 3, 7004: 4, 7005: 5} {
		row, ok := bossRushServed(config, series)
		if !ok || len(row.Expedition) != battles {
			t.Errorf("series %d: %+v ok=%v, want %d battles", series, row, ok, battles)
		}
	}
	if row, _ := bossRushServed(config, 7005); row.Type != bossRushTypeEX || len(bossRushAwards(row, true)) != 0 {
		t.Errorf("7005: type %d awards %v, want an E.X series paying nothing", row.Type, bossRushAwards(row, true))
	}
	for _, series := range []uint32{1, 0} {
		if _, ok := bossRushServed(config, series); ok {
			t.Errorf("series %d must not be served", series)
		}
	}
	// the awards are the wiki's: 40 / 140 (+25) / 360 (+60) PT of the 51404 item
	for series, want := range map[uint32][2]uint32{7001: {40, 0}, 7002: {140, 25}, 7003: {360, 60}, 7004: {800, 0}} {
		row, _ := bossRushServed(config, series)
		single, multi := bossRushAwards(row, false), bossRushAwards(row, true)
		if len(single) != 1 || single[0].GetType() != 8 || single[0].GetId() != brPT || single[0].GetNumber() != want[0] {
			t.Errorf("series %d single awards %v, want %d PT", series, single, want[0])
		}
		total := uint32(0)
		for _, d := range multi {
			if d.GetId() == brPT {
				total += d.GetNumber()
			}
		}
		if total != want[0]+want[1] {
			t.Errorf("series %d multi PT %d, want %d", series, total, want[0]+want[1])
		}
	}
	if _, ok := bossRushServed(activityConfigs[51404], 7001); ok {
		t.Fatal("a PT activity served as a boss rush")
	}
	// every BossRush activity has a first series this serves
	served := 0
	for _, c := range activityConfigs {
		if c.Type != activityTypeBossRush {
			continue
		}
		for _, id := range slicesIDs(c) {
			if _, ok := bossRushServed(c, id); ok {
				served++
				break
			}
		}
	}
	if served < 8 {
		t.Fatalf("%d boss rush activities have a served series, want at least 8", served)
	}
}

func slicesIDs(c activityConfig) []uint32 {
	var ids []uint32
	_ = json.Unmarshal(c.ConfigData, &ids)
	return ids
}

// 补丁 91: the same code serves the E.X series of the other type 93 activities
// (type 3, no entry oil, 5 battles, nothing paid); 50521/50522 have none.
func TestBossRushEXOfTheOtherActivitiesIsServed(t *testing.T) {
	fullManualFixture(t)
	for activity, series := range map[uint32]uint32{5402: 2005, 5888: 1005, 50013: 3005, 50351: 5005, 51071: 6005} {
		config, ok := activityConfigs[activity]
		if !ok {
			t.Fatalf("no activity %d", activity)
		}
		row, ok := bossRushServed(config, series)
		if !ok || row.Type != bossRushTypeEX || len(row.Expedition) != 5 || len(bossRushAwards(row, true)) != 0 {
			t.Errorf("activity %d series %d: %+v ok=%v, want an E.X series of 5 battles paying nothing", activity, series, row, ok)
		}
	}
	for _, activity := range []uint32{50521, 50522} {
		config := activityConfigs[activity]
		for _, series := range gamedata.IDs(config.ConfigData) {
			if row, ok := bossRushServed(config, series); ok && row.Type == bossRushTypeEX {
				t.Errorf("activity %d series %d: an E.X series, want none", activity, series)
			}
		}
	}
}

func TestBossRushSimpleRoundPaysAtClaimOnce(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7001)
	f.save(t, map[uint32][]uint32{70010: {f.surface[0]}, 70011: {f.sub}})
	f.start(t, 7001, []uint32{70010}, []uint32{70011})
	if run := bossRushRunOf(f.player.ID); run == nil || run.series != 7001 || run.multi || run.begun || run.done {
		t.Fatalf("round after cmd 1: %+v", run)
	}
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0], f.sub)
	if run := bossRushRunOf(f.player.ID); !run.done || !run.won || len(run.results) != 1 {
		t.Fatalf("after 40003: %+v", run)
	}
	if f.pt(t) != 0 {
		t.Fatal("the award was paid before cmd 2")
	}
	f.claim(t)
	if got := f.pt(t); got != 40 {
		t.Fatalf("wallet %d after the claim, want 40", got)
	}
	if got := state(t, f.g, f.player.ID, 51404).Data1; got != 40 {
		t.Fatalf("51404 counted %d PT, want 40", got)
	}
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("the claimed round is still there: %+v", run)
	}
	if st := state(t, f.g, f.player.ID, brActivity); st.Data1 != 0 {
		t.Fatalf("data1 %d: the pending-award flag must stay 0 (the login would claim by itself)", st.Data1)
	}
	info := activityPTInfo(t, f.g, f.player, brActivity)
	if !slices.Equal(info.GetData2List(), []uint32{7001}) || info.StrData1 != nil || len(info.GetData3List()) != 0 || len(info.GetGroupList()) != 2 {
		t.Fatalf("SC_11200: data2_list %v data3_list %v str_data1 %v groups %d", info.GetData2List(), info.GetData3List(), info.StrData1, len(info.GetGroupList()))
	}
	f.claim(t) // twice
	if f.pt(t) != 40 {
		t.Fatalf("a second claim paid: %d", f.pt(t))
	}
	// the same series again pays again, and is listed once
	f.start(t, 7001, []uint32{70010}, nil)
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0])
	f.claim(t)
	if f.pt(t) != 80 {
		t.Fatalf("wallet %d after the second round, want 80", f.pt(t))
	}
	if kept := readBossRushState(state(t, f.g, f.player.ID, brActivity)); !slices.Equal(kept.Pass, []uint32{7001}) {
		t.Fatalf("cleared series %+v", kept)
	}
}

func TestBossRushLostRoundPaysNothing(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7001)
	f.save(t, map[uint32][]uint32{70010: {f.surface[0]}})
	f.start(t, 7001, []uint32{70010}, nil)
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreC, f.surface[0])
	if run := bossRushRunOf(f.player.ID); !run.done || run.won {
		t.Fatalf("after a lost battle: %+v", run)
	}
	f.claim(t) // the result page ends the round with cmd 2 all the same
	if f.pt(t) != 0 {
		t.Fatalf("a lost round paid %d", f.pt(t))
	}
	if kept := readBossRushState(state(t, f.g, f.player.ID, brActivity)); len(kept.Pass) != 0 {
		t.Fatalf("a lost round cleared %+v", kept)
	}
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("the round is still there: %+v", run)
	}
}

func TestBossRushNormalSingleTeamNeedsThePreviousSeriesAndPlaysTwoBattles(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7002)
	f.save(t, map[uint32][]uint32{70020: {f.surface[0]}, 70022: {f.sub}})
	f.start(t, 7002, []uint32{70020}, []uint32{70022})
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("7002 started before 7001 was cleared: %+v", run)
	}
	f.clear(t, 7001)
	f.start(t, 7002, []uint32{70020}, []uint32{70022})
	run := bossRushRunOf(f.player.ID)
	if run == nil || run.multi || len(run.expeditions) != 2 || !slices.Equal(run.surface[0], run.surface[1]) {
		t.Fatalf("single-team round: %+v", run)
	}
	f.begin(t, e[1], f.surface[0]) // the second battle first
	if run.begun {
		t.Fatal("began the second battle first")
	}
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0])
	if run.done || run.index != 1 || run.begun || len(run.results) != 1 {
		t.Fatalf("after the first battle: %+v", run)
	}
	f.claim(t) // not over
	if f.pt(t) != 0 {
		t.Fatal("paid in the middle of a round")
	}
	f.begin(t, e[0], f.surface[0]) // the first again
	if run.begun {
		t.Fatal("fought the first battle twice")
	}
	f.begin(t, e[1], f.surface[0])
	f.finish(t, e[1], scoreS, f.surface[0])
	if !run.done || !run.won || len(run.results) != 2 {
		t.Fatalf("after the second battle: %+v", run)
	}
	f.claim(t)
	if f.pt(t) != 140 {
		t.Fatalf("single-team 7002 paid %d, want 140", f.pt(t))
	}
	kept := readBossRushState(state(t, f.g, f.player.ID, brActivity))
	if !slices.Equal(kept.Pass, []uint32{7001, 7002}) || len(kept.Multi) != 0 {
		t.Fatalf("cleared %+v", kept)
	}
}

func TestBossRushNormalMultiTeamUsesOneFleetPerBattleAndPaysTheExtra(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7002)
	f.clear(t, 7001)
	f.save(t, map[uint32][]uint32{70020: {f.surface[0]}, 70021: {f.surface[1]}, 70022: {f.sub}})
	f.start(t, 7002, []uint32{70020, 70021}, []uint32{70022})
	run := bossRushRunOf(f.player.ID)
	if run == nil || !run.multi || !slices.Equal(run.surface[0], []uint32{f.surface[0]}) || !slices.Equal(run.surface[1], []uint32{f.surface[1]}) {
		t.Fatalf("multi-team round: %+v", run)
	}
	f.begin(t, e[0], f.surface[1]) // the second team's ship in the first battle
	if run.begun {
		t.Fatal("a ship of another team began the battle")
	}
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0])
	f.begin(t, e[1], f.surface[0]) // the first team again
	if run.begun {
		t.Fatal("the first team fought the second battle")
	}
	f.begin(t, e[1], f.surface[1])
	f.finish(t, e[1], scoreS, f.surface[1])
	f.claim(t)
	if f.pt(t) != 165 {
		t.Fatalf("multi-team 7002 paid %d, want 165", f.pt(t))
	}
	kept := readBossRushState(state(t, f.g, f.player.ID, brActivity))
	if !slices.Equal(kept.Pass, []uint32{7001}) || !slices.Equal(kept.Multi, []uint32{7002}) {
		t.Fatalf("cleared %+v", kept)
	}
	info := activityPTInfo(t, f.g, f.player, brActivity)
	if !slices.Equal(info.GetData2List(), []uint32{7001}) || !slices.Equal(info.GetData3List(), []uint32{7002}) {
		t.Fatalf("SC_11200 data2_list %v data3_list %v", info.GetData2List(), info.GetData3List())
	}
}

func TestBossRushALostBattleMidRoundEndsItWithNothing(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7002)
	f.clear(t, 7001)
	f.save(t, map[uint32][]uint32{70020: {f.surface[0]}})
	f.start(t, 7002, []uint32{70020}, nil)
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0])
	f.begin(t, e[1], f.surface[0])
	f.finish(t, e[1], scoreC, f.surface[0])
	run := bossRushRunOf(f.player.ID)
	if !run.done || run.won || len(run.results) != 2 {
		t.Fatalf("after losing the second battle: %+v", run)
	}
	f.claim(t)
	if f.pt(t) != 0 {
		t.Fatalf("a lost round paid %d", f.pt(t))
	}
	if kept := readBossRushState(state(t, f.g, f.player.ID, brActivity)); slices.Contains(kept.Pass, 7002) {
		t.Fatalf("a lost round cleared 7002: %+v", kept)
	}
}

func TestBossRushHardSeriesOilIsHeldToTheLimit(t *testing.T) {
	// 7003: use_oil_limit [25, 16]: a team pays at most 25 oil for a battle (start
	// + end), the submarines 16
	if got := bossRushEndOil([]uint32{25, 16}, 10, 30, 20); got != 15+16 {
		t.Fatalf("end oil %d, want 31", got)
	}
	if got := bossRushEndOil([]uint32{25, 16}, 30, 30, 5); got != 0+5 {
		t.Fatalf("a start over the limit still owed %d", got)
	}
	if got := bossRushEndOil([]uint32{0, 0}, 10, 30, 20); got != 50 {
		t.Fatalf("no limit: %d, want 50", got)
	}
	if got := bossRushEndOil(nil, 10, 30, 20); got != 50 {
		t.Fatalf("no limit row: %d, want 50", got)
	}

	f := newBossRushFixture(t)
	e := brExpeditions(t, 7003)
	f.clear(t, 7001, 7002)
	f.save(t, map[uint32][]uint32{70030: {f.surface[0]}})
	f.start(t, 7003, []uint32{70030}, nil)
	for i, expedition := range e {
		f.begin(t, expedition, f.surface[0])
		f.finish(t, expedition, scoreS, f.surface[0])
		if run := bossRushRunOf(f.player.ID); run.done != (i == len(e)-1) {
			t.Fatalf("battle %d: done=%v", i+1, run.done)
		}
	}
	f.claim(t)
	if f.pt(t) != 360 {
		t.Fatalf("7003 paid %d, want 360", f.pt(t))
	}
}

func TestBossRushSPOnceADayMultiTeamOnly(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7004)
	if len(e) != 4 {
		t.Fatalf("7004 has %d battles", len(e))
	}
	f.clear(t, 7001, 7002, 7003)
	ships := map[uint32][]uint32{70040: {f.surface[0]}, 70041: {f.surface[1]}, 70042: {f.surface[2]}, 70043: {f.surface[0]}, 70044: {f.sub}}
	f.save(t, ships)
	f.start(t, 7004, []uint32{70040}, nil) // S.P is multi-team only
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("single-team S.P started: %+v", run)
	}
	fleets := []uint32{70040, 70041, 70042, 70043}
	play := func() {
		t.Helper()
		f.start(t, 7004, fleets, []uint32{70044})
		run := bossRushRunOf(f.player.ID)
		if run == nil {
			return
		}
		for i, expedition := range e {
			f.begin(t, expedition, run.surface[i]...)
			f.finish(t, expedition, scoreS, run.surface[i]...)
		}
		f.claim(t)
	}
	play()
	if f.pt(t) != 800 {
		t.Fatalf("S.P paid %d, want 800", f.pt(t))
	}
	info := activityPTInfo(t, f.g, f.player, brActivity)
	slot := slices.Index(slicesIDs(activityConfigs[brActivity]), 7004)
	if len(info.GetData1List()) != 5 || info.GetData1List()[slot] != 1 || info.GetData2() != 0 {
		t.Fatalf("SC_11200 data1_list %v data2 %d: one win of 7004 today", info.GetData1List(), info.GetData2())
	}
	play() // the day's only win is used
	if f.pt(t) != 800 {
		t.Fatalf("a second S.P win in a day paid: %d", f.pt(t))
	}
	// the next day it is free again: put the stored day back
	if _, _, err := f.g.commit(context.Background(), f.player.ID, func(tx *Tx) error {
		st, err := activityState(tx.ctx, tx.Queries, tx.commanderID, activityConfigs[brActivity])
		if err != nil {
			return err
		}
		st.Data2--
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(st))
	}); err != nil {
		t.Fatal(err)
	}
	if info := activityPTInfo(t, f.g, f.player, brActivity); info.GetData1List()[slot] != 0 {
		t.Fatalf("yesterday's win is still counted: %v", info.GetData1List())
	}
	play()
	if f.pt(t) != 1600 {
		t.Fatalf("S.P paid %d on the next day, want 1600", f.pt(t))
	}
}

func TestBossRushRefusals(t *testing.T) {
	f := newBossRushFixture(t)
	e1, e2 := brExpeditions(t, 7001), brExpeditions(t, 7002)
	f.save(t, map[uint32][]uint32{70010: {f.surface[0]}, 70011: {f.sub}, 70020: {f.surface[0]}, 70021: {f.surface[1]}, 70022: {f.sub}})

	// cmd 1: not served series, wrong fleet ids, a fleet with no ships, a series not yet unlocked
	for name, call := range map[string]func(){
		"series 7005 (EX)":                   func() { f.start(t, 7005, []uint32{70050}, nil) },
		"wrong fleet id":                     func() { f.start(t, 7001, []uint32{70020}, nil) },
		"two fleets for a one-battle series": func() { f.start(t, 7001, []uint32{70010, 70011}, nil) },
		"wrong sub fleet":                    func() { f.start(t, 7001, []uint32{70010}, []uint32{70012}) },
		"no fleet at all":                    func() { f.start(t, 7001, nil, nil) },
		"7002 before 7001":                   func() { f.start(t, 7002, []uint32{70020}, nil) },
	} {
		call()
		if run := bossRushRunOf(f.player.ID); run != nil {
			t.Fatalf("%s started a round: %+v", name, run)
		}
	}
	// with 7001 cleared: a fleet that is not saved, a team with no ships
	f.clear(t, 7001)
	for name, list := range map[string][]uint32{
		"a fleet that is not saved": {70020, 70021, 70029},
		"an empty team":             {70020, 70023},
	} {
		f.start(t, 7002, list, nil)
		if run := bossRushRunOf(f.player.ID); run != nil {
			t.Fatalf("%s started a round: %+v", name, run)
		}
	}
	f.clear(t) // 7001 is not cleared again
	// no round: nothing begins, finishes or claims
	f.begin(t, e1[0], f.surface[0])
	f.finish(t, e1[0], scoreS, f.surface[0])
	f.claim(t)
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("a round appeared: %+v", run)
	}

	f.start(t, 7001, []uint32{70010}, nil)
	run := bossRushRunOf(f.player.ID)
	if run == nil || len(run.submarine) != 0 {
		t.Fatalf("round without a submarine fleet: %+v", run)
	}
	f.claim(t)                                    // not fought yet
	f.finish(t, e1[0], scoreS, f.surface[0])      // not begun
	f.begin(t, e2[0], f.surface[0])               // another expedition
	f.begin(t, e1[0], f.sub)                      // a ship outside the surface fleet
	f.begin(t, e1[0])                             // no ship
	f.begin(t, e1[0], f.surface[0], f.surface[0]) // twice the same ship
	if run.begun || run.done {
		t.Fatalf("a refused request moved the round: %+v", run)
	}
	f.begin(t, e1[0], f.surface[0])
	f.begin(t, e1[0], f.surface[0]) // twice
	f.claim(t)                      // not finished
	f.finish(t, e1[0], scoreS, 999999)
	f.finish(t, e2[0], scoreS, f.surface[0])
	if run.done {
		t.Fatalf("a refused 40003 finished the battle: %+v", run)
	}
	if f.pt(t) != 0 {
		t.Fatalf("a refusal paid %d", f.pt(t))
	}
	f.finish(t, e1[0], scoreS, f.surface[0])
	f.finish(t, e1[0], scoreS, f.surface[0]) // twice
	f.claim(t)
	if f.pt(t) != 40 {
		t.Fatalf("wallet %d, want 40", f.pt(t))
	}
}

func TestBossRushIsRefusedWhileTheActivityIsClosed(t *testing.T) {
	g, p, _, _, _ := submarineFixture(t)
	setBossRushRun(p.ID, nil)
	t.Cleanup(func() { setBossRushRun(p.ID, nil) })
	client := &connection.Client{CommanderID: p.ID}
	req := &protobuf.CS_11202{ActivityId: proto.Uint32(brActivity), Cmd: proto.Uint32(1), Arg1: proto.Uint32(7001), ArgList: []uint32{70010}}
	if err := g.handleActivityOperation(client, req); err != nil {
		t.Fatal(err)
	}
	if run := bossRushRunOf(p.ID); run != nil {
		t.Fatalf("a closed activity started a round: %+v", run)
	}
}

// 补丁 91: system 13 with no round started is refused, as before
func TestBossRushEXWithoutARoundIsRefused(t *testing.T) {
	f := newBossRushFixture(t)
	if err := f.g.handleBeginStage(f.client, &protobuf.CS_40001{System: proto.Uint32(systemBossRushEX), Data: proto.Uint32(1), ShipIdList: []uint32{f.surface[0]}}); err != nil {
		t.Fatal(err)
	}
	if err := f.g.handleFinishStage(f.client, &protobuf.CS_40003{System: proto.Uint32(systemBossRushEX), Data: proto.Uint32(1), Score: proto.Uint32(scoreS)}); err != nil {
		t.Fatal(err)
	}
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("EX made a round: %+v", run)
	}
}

// exBegin / exFinish are CS_40001 / CS_40003 of an E.X battle (system 13)
func (f brFixture) exBegin(t *testing.T, system, expedition uint32, ships ...uint32) {
	t.Helper()
	req := &protobuf.CS_40001{System: proto.Uint32(system), Data: proto.Uint32(expedition), ShipIdList: ships}
	if err := f.g.handleBeginStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f brFixture) exFinish(t *testing.T, system, expedition, score uint32, ships ...uint32) {
	t.Helper()
	var stats []*protobuf.STATISTICSINFO
	for _, id := range ships {
		stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)})
	}
	req := &protobuf.CS_40003{System: proto.Uint32(system), Data: proto.Uint32(expedition), Score: proto.Uint32(score), Statistics: stats, KillIdList: []uint32{1}}
	if err := f.g.handleFinishStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

// 补丁 91: the E.X series 7005: after 7004, multi-team only, five battles of
// system 13 that cost no oil or morale and give no exp or affinity; each win
// counts for the sub_type 108 tasks with its number; cmd 2 pays nothing and
// marks 7005 cleared.
func TestBossRushEXRoundIsFreeCountsTheWinsAndPaysNothing(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7005)
	if len(e) != 5 {
		t.Fatalf("7005 has %d battles", len(e))
	}
	fleets := fleetRange(70050, 5)
	ships := map[uint32][]uint32{70055: {f.sub}}
	for i, id := range fleets {
		ships[id] = []uint32{f.surface[i%3]}
	}
	f.save(t, ships)
	f.start(t, 7005, fleets, []uint32{70055}) // 7004 not cleared
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("E.X started before 7004 was cleared: %+v", run)
	}
	f.clear(t, 7001, 7002, 7003, 7004)
	f.start(t, 7005, []uint32{70050}, nil) // single team
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("single-team E.X started: %+v", run)
	}
	f.start(t, 7005, fleets, []uint32{70055})
	run := bossRushRunOf(f.player.ID)
	if run == nil || !run.ex || !run.multi || run.system() != systemBossRushEX {
		t.Fatalf("E.X round: %+v", run)
	}
	f.exBegin(t, systemBossRush, e[0], run.surface[0]...) // system 12 for an E.X battle
	if run.begun {
		t.Fatal("an E.X battle began as system 12")
	}
	ctx := context.Background()
	all := append(slices.Clone(f.surface), f.sub)
	before, err := shipsByID(ctx, f.g.DB.Queries, f.player.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	oil := resourceAmount(t, f.g, f.player.ID, ResourceOil)
	commander, err := f.g.DB.GetCommander(ctx, f.player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, expedition := range e {
		f.exBegin(t, systemBossRushEX, expedition, run.surface[i]...)
		if !run.begun {
			t.Fatalf("battle %d did not begin", i+1)
		}
		f.exFinish(t, systemBossRush, expedition, scoreS, run.surface[i]...) // system 12 for an E.X battle
		if !run.begun || len(run.results) != i {
			t.Fatalf("battle %d finished as system 12", i+1)
		}
		f.exFinish(t, systemBossRushEX, expedition, scoreS, append(slices.Clone(run.surface[i]), f.sub)...)
		if len(run.results) != i+1 || run.done != (i == len(e)-1) {
			t.Fatalf("battle %d: results %d done %v", i+1, len(run.results), run.done)
		}
		reply := run.results[i]
		if reply.GetPlayerExp() != 0 || len(reply.GetShipExpList()) != 2 {
			t.Fatalf("battle %d reply: player exp %d, ships %v", i+1, reply.GetPlayerExp(), reply.GetShipExpList())
		}
		for _, se := range reply.GetShipExpList() {
			if se.GetExp() != 0 || se.GetIntimacy() != maxIntimacy {
				t.Fatalf("battle %d ship %d: exp %d intimacy %d, want 0 / 10000", i+1, se.GetShipId(), se.GetExp(), se.GetIntimacy())
			}
		}
	}
	if !run.won {
		t.Fatalf("the round was not won: %+v", run)
	}
	if got := resourceAmount(t, f.g, f.player.ID, ResourceOil); got != oil {
		t.Fatalf("oil %d -> %d: E.X costs no oil", oil, got)
	}
	after, err := shipsByID(ctx, f.g.DB.Queries, f.player.ID, all)
	if err != nil {
		t.Fatal(err)
	}
	for id, ship := range after {
		b := before[id]
		if ship.Energy != b.Energy || ship.Exp != b.Exp || ship.Level != b.Level || ship.Intimacy != b.Intimacy {
			t.Fatalf("ship %d changed: energy %d->%d exp %d->%d intimacy %d->%d", id, b.Energy, ship.Energy, b.Exp, ship.Exp, b.Intimacy, ship.Intimacy)
		}
	}
	if now, _ := f.g.DB.GetCommander(ctx, f.player.ID); now.Exp != commander.Exp || now.Level != commander.Level {
		t.Fatalf("commander exp %d -> %d: E.X gives none", commander.Exp, now.Exp)
	}
	counters, err := listTaskCounters(ctx, f.g.DB.Queries, f.player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for n := uint32(1); n <= 5; n++ {
		if got := counters[taskCounterKey{TaskSubBossRushEXWin, n}]; got != 1 {
			t.Fatalf("sub 108 counter of battle %d: %d, want 1", n, got)
		}
	}
	if got := counters[taskCounterKey{TaskSubWin, 0}]; got != 5 {
		t.Fatalf("battles won %d, want 5", got)
	}
	f.claim(t)
	if f.pt(t) != 0 || resourceAmount(t, f.g, f.player.ID, ResourceOil) != oil {
		t.Fatalf("E.X paid: PT %d oil %d", f.pt(t), resourceAmount(t, f.g, f.player.ID, ResourceOil))
	}
	if kept := readBossRushState(state(t, f.g, f.player.ID, brActivity)); !slices.Equal(kept.Multi, []uint32{7005}) {
		t.Fatalf("cleared %+v, want 7005 multi", kept)
	}
	if run := bossRushRunOf(f.player.ID); run != nil {
		t.Fatalf("the claimed round is still there: %+v", run)
	}

	// a lost E.X battle ends the round; it counts for no task
	f.start(t, 7005, fleets, nil)
	run = bossRushRunOf(f.player.ID)
	f.exBegin(t, systemBossRushEX, e[0], run.surface[0]...)
	f.exFinish(t, systemBossRushEX, e[0], scoreC, run.surface[0]...)
	if !run.done || run.won {
		t.Fatalf("after a lost E.X battle: %+v", run)
	}
	f.claim(t)
	counters, _ = listTaskCounters(ctx, f.g.DB.Queries, f.player.ID)
	if got := counters[taskCounterKey{TaskSubBossRushEXWin, 1}]; got != 1 {
		t.Fatalf("a lost battle counted: sub 108 battle 1 = %d", got)
	}
}
