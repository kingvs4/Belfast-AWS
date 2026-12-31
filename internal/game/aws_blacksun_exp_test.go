package game

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestBlackSunExpWindow(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, gamedata.Zone())
	end := start.AddDate(0, 0, 7).Add(12 * time.Hour)
	cfg := activityConfigs[51699]
	if cfg.Time.Raw != `"stop"` || cfg.Type != 58 || cfg.ConfigID != 44 || len(blackSunExpGroups) != 5 {
		t.Fatalf("activity or groups: %+v %v", cfg, blackSunExpGroups)
	}
	// Neither a stored activity nor another type 58 window can activate 51699.
	must(t, g.DB.SaveActivity(t.Context(), db.SaveActivityParams{CommanderID: p.ID, ActivityID: 51699, Data1: 1}))
	other := openForTest(t, 5506)
	openForTest(t, 1000150)
	stopped := cfg
	t.Cleanup(func() { activityConfigs[51699] = stopped })
	other.ConfigID = 44
	activityConfigs[5506] = other
	if activeBlackSunExp(start) != nil {
		t.Fatal("another window enabled the bonus")
	}
	_, open, err := g.commanderActivity(t.Context(), p.ID, 51699, start)
	must(t, err)
	if open {
		t.Fatal("old state enabled a stopped activity")
	}
	cfg.Time = gamedata.Window{Start: start, End: end}
	activityConfigs[51699] = cfg
	if activeBlackSunExp(start.Add(-time.Second)) != nil || len(activeBlackSunExp(start)) != 5 ||
		len(activeBlackSunExp(end.Add(-time.Second))) != 5 || activeBlackSunExp(end) != nil {
		t.Fatal("unexpected bonus window")
	}
	for _, bad := range []activityConfig{
		{ID: 51699, Type: 58, ConfigID: 30, Time: cfg.Time},
		{ID: 51699, Type: 87, ConfigID: 44, Time: cfg.Time},
		{ID: 5506, Type: 58, ConfigID: 44, Time: cfg.Time},
	} {
		activityConfigs[51699] = bad
		if activeBlackSunExp(start) != nil {
			t.Fatalf("mismatched row granted EXP: %+v", bad)
		}
	}
}

func TestBlackSunExpBadRows(t *testing.T) {
	row := shipExpUpConfig{ID: 44, ExpUp: [][]uint32{{90502, 2000}, {970708, 2000}, {10716, 2000}, {20516, 2000}}}
	if groups, err := row.blackSunGroups(); groups != nil || err == nil {
		t.Fatal("accepted a partial row")
	}
	for _, bad := range [][]uint32{nil, {40704}, {40704, 2000, 1}, {90502, 2000}, {0, 2000}, {40704, 20000}} {
		row.ExpUp = append(row.ExpUp[:4], bad)
		if groups, err := row.blackSunGroups(); err == nil || groups != nil {
			t.Fatalf("invalid pair %v gave %v", bad, groups)
		}
	}
}

func TestBlackSunExpShips(t *testing.T) {
	fullManualFixture(t)
	openForTest(t, 51699)
	now := time.Now()
	byID := map[uint32]db.Ship{}
	var stats []*protobuf.STATISTICSINFO
	add := func(template uint32) {
		id := uint32(len(stats) + 1)
		byID[id] = db.Ship{ID: id, TemplateID: template, Level: 30, MaxLevel: 100, Energy: 50}
		stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id)})
	}
	for _, group := range []uint32{90502, 970708, 10716, 20516, 40704} {
		for star := uint32(1); star <= 4; star++ {
			add(group*10 + star)
		}
	}
	for _, id := range []uint32{900539, 900503, 900482} {
		add(id)
	}
	add(805031) // other group
	add(905029) // unknown variant, even though its numeric prefix matches
	stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(999)})
	// 111 * 1.03 * 1.20 = 137.196. Adding the bonuses or flooring either
	// intermediate result gives 136. Mixing recipients checks rate isolation.
	expedition := expeditionTemplate{Exp: 111}
	result := settleBattleShips(stats, byID, expedition, 1.03, scoreA, 0, 0, now)
	if len(result.exps) != 25 || len(result.updated) != 25 || len(result.events) != 25 {
		t.Fatalf("participants: %d/%d/%d", len(result.exps), len(result.updated), len(result.events))
	}
	for i, entry := range result.exps {
		want := uint32(137)
		if i >= 23 {
			want = 114
		}
		event, ship := result.events[i], result.updated[i]
		if entry.GetShipId() != stats[i].GetShipId() || entry.GetExp() != want || ship.Exp != want ||
			event.SubType != TaskSubSortieExp || event.Count != want {
			t.Fatalf("template %d: reply %v, stored %d, event %+v, want %d", ship.TemplateID, entry, ship.Exp, event, want)
		}
	}
	// A loss keeps the existing C-rank EXP and affinity rules. Only the
	// accumulated EXP of an eligible ship contributes to the lecture hall.
	ship := byID[4]
	ship.Level = ship.MaxLevel
	byID[4] = ship
	lost := settleBattleShips(stats[3:4], byID, expedition, 1, scoreC, 0, 0, now)
	if len(lost.proficiency) != 1 || lost.proficiency[0] != 13 || lost.exps[0].GetExp() != 13 ||
		lost.updated[0].Exp != 13 || lost.updated[0].Intimacy != ship.Intimacy {
		t.Fatalf("C-rank EXP: %+v", lost)
	}
	zero := settleBattleShips(stats[:1], byID, expeditionTemplate{}, 1, scoreS, 1, 1, now)
	if zero.exps[0].GetExp() != 0 || zero.updated[0].Exp != 0 {
		t.Fatal("created EXP on a zero-EXP stage")
	}
}

func TestBlackSunExpCampaign(t *testing.T) {
	g, p, client, start := standingCampaignBattle(t)
	openForTest(t, 51699)
	openForTest(t, 51706)
	openForTest(t, winterShrine2026)
	mgOp(t, g, client, 81, miniGameSpecial, 90, 2, 151, 1, 1)
	key := db.GetShipParams{CommanderID: p.ID, ID: start.ShipIdList[0]}
	manualSQL(t, g, "UPDATE ships SET template_id=? WHERE id=? AND commander_id=?", 905021, key.ID, p.ID)
	beginStandingCampaignBattle(t, g, p, client, start)
	read := func() db.Ship {
		ship, err := g.DB.GetShip(t.Context(), key)
		must(t, err)
		return ship
	}
	before := read()
	stage := expeditionTemplates[start.GetData()]
	gain := shipBattleExp(stage, scenarioExpRate*1.03*1.2, scoreS, before, true, true)
	if gain <= shipBattleExp(stage, scenarioExpRate*1.2, scoreS, before, true, true) {
		t.Fatal("stage cannot distinguish the card bonus")
	}
	manualSQL(t, g, "CREATE TRIGGER exp_fail AFTER UPDATE OF exp ON ships BEGIN SELECT RAISE(ABORT,'ship EXP rollback'); END")
	finish := twoFleetFinishRequest(start, scoreS)
	if err := g.handleFinishStage(client, finish); err == nil || !strings.Contains(err.Error(), "ship EXP rollback") {
		t.Fatalf("expected rollback, got %v", err)
	}
	if got := read(); got.Level != before.Level || got.Exp != before.Exp || got.Intimacy != before.Intimacy {
		t.Fatal("failed settlement changed the ship")
	}
	manualSQL(t, g, "DROP TRIGGER exp_fail")
	want := before
	addShipExp(&want, gain)
	for range 2 {
		must(t, g.handleFinishStage(client, finish))
		if got := read(); got.Exp != want.Exp || got.Level != want.Level {
			t.Fatalf("campaign EXP: got %d/%d, want %d/%d", got.Level, got.Exp, want.Level, want.Exp)
		}
	}
}

func TestBlackSunExpActBoss(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 107161)
	client := &connection.Client{CommanderID: p.ID}
	openForTest(t, actBoss81)
	stage := actBoss81Stages[0]
	key := db.GetShipParams{CommanderID: p.ID, ID: surface.ID}
	want, err := g.DB.GetShip(t.Context(), key)
	must(t, err)
	for _, rate := range []float64{1, 1.2} {
		if rate > 1 {
			openForTest(t, 51699)
		}
		gain := shipBattleExp(expeditionTemplates[stage], rate, scoreS, want, true, true)
		addShipExp(&want, gain)
		actBoss81Finish(t, g, client, surface.ID, stage, scoreS)
		got, err := g.DB.GetShip(t.Context(), key)
		must(t, err)
		if gain == 0 || got.Exp != want.Exp || got.Level != want.Level {
			t.Fatalf("boss rate %v: got %d/%d, want %d/%d", rate, got.Level, got.Exp, want.Level, want.Exp)
		}
		want = got
	}
}
