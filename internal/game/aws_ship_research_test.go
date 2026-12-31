package game

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestShipResearchCampaignVictories(t *testing.T) {
	g, p, client, fleet := dutyFixture(t)
	ctx := t.Context()
	newResearch := func(team string, except uint32) db.Ship {
		t.Helper()
		cfg := pick175(t, func(c blueprintConfig) bool {
			id := c.shipTemplate()
			return id != except && ownableShips[id].blueprint && shipTeam(db.Ship{TemplateID: id}) == team
		})
		params := NewShip(p.ID, cfg.shipTemplate())
		params.Level = phantomUnlockLevel
		ship, err := g.DB.CreateShip(ctx, params)
		must(t, err)
		return ship
	}
	first := newResearch(teamMain, 0)
	second := newResearch(teamVanguard, 0)
	reserve := newResearch(teamMain, first.TemplateID)
	ordinary := fleet.MainTeam[0].ShipList[0]
	fleet.MainTeam[0].ShipList = []uint32{first.ID, second.ID, ordinary, reserve.ID}
	chapter := dutySortie(t, g, p, client, fleet, 0, nil)
	if chapter == nil {
		t.Fatal("sortie refused")
	}
	pos := chapter.group(1).GetPos()
	enemy := chapter.template.enemies[0].id
	setCell(chapter.cell(pos.GetRow(), pos.GetColumn()), attachEnemy, enemy, cellFlagActive)
	must(t, chapter.save(ctx, g.DB.Queries, p.ID))
	start := &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), ShipIdList: fleet.MainTeam[0].ShipList}
	finish := twoFleetFinishRequest(start, scoreS)
	for _, id := range []uint32{ordinary, second.ID} {
		finish.Statistics = append(finish.Statistics, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id), HpRest: proto.Uint32(fullHP)})
	}
	check := func(wantFirst, wantSecond uint32, pending bool) {
		t.Helper()
		counts, err := shipVictories(ctx, g.DB.Queries, p.ID)
		must(t, err)
		if counts[first.ID] != wantFirst || counts[second.ID] != wantSecond || counts[reserve.ID] != 0 || counts[ordinary] != 0 {
			t.Fatalf("victories %v, want %d and %d for the two participants only", counts, wantFirst, wantSecond)
		}
		_, err = g.DB.CampaignBattleBeginning(ctx, p.ID)
		if pending && err != nil || !pending && !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("battle pending=%v: %v", pending, err)
		}
	}
	t.Run("loss", func(t *testing.T) {
		beginStandingCampaignBattle(t, g, p, client, start)
		loss := proto.Clone(finish).(*protobuf.CS_40003)
		loss.Score = proto.Uint32(scoreC)
		must(t, g.handleFinishStage(client, loss))
		check(0, 0, false)
	})
	t.Run("quit", func(t *testing.T) {
		beginStandingCampaignBattle(t, g, p, client, start)
		must(t, g.handleQuitBattle(client, &protobuf.CS_40005{System: start.System}))
		must(t, g.handleFinishStage(client, finish))
		check(0, 0, false)
	})
	beginStandingCampaignBattle(t, g, p, client, start)
	duplicate := proto.Clone(finish).(*protobuf.CS_40003)
	duplicate.Statistics = append(duplicate.Statistics, duplicate.Statistics[0])
	must(t, g.handleFinishStage(client, duplicate))
	check(0, 0, true)

	quest := phantomQuests[phantomQuestVictories]
	if quest.Type != phantomQuestVictories || quest.TargetNum != 200 {
		t.Fatalf("victory quest %+v", quest)
	}
	manualSQL(t, g, "INSERT INTO ship_victories VALUES (?,?)", first.ID, quest.TargetNum-1)
	claim := &protobuf.CS_12210{ShipId: proto.Uint32(first.ID), SkinShadowId: proto.Uint32(phantomQuestVictories)}
	unlock := func(want bool) {
		t.Helper()
		must(t, g.handleFinishPhantomQuest(client, claim))
		got, err := hasSkinShadow(ctx, g.DB.Queries, first.ID, claim.GetSkinShadowId())
		must(t, err)
		if got != want {
			t.Fatalf("victory shadow unlocked=%v, want %v", got, want)
		}
	}
	unlock(false)
	t.Run("rollback", func(t *testing.T) {
		// The first counter was updated before this insert. Both writes,
		// the oil and the start must survive a failed settlement together.
		oil := dutyOil(t, g, p)
		manualSQL(t, g, "CREATE TRIGGER fail_victory AFTER INSERT ON ship_victories WHEN NEW.victories=1 BEGIN SELECT RAISE(ABORT,'victory rollback'); END")
		err := g.handleFinishStage(client, finish)
		manualSQL(t, g, "DROP TRIGGER fail_victory")
		if err == nil || !strings.Contains(err.Error(), "victory rollback") || dutyOil(t, g, p) != oil {
			t.Fatalf("settlement rollback: %v", err)
		}
		check(199, 0, true)
	})
	must(t, g.handleFinishStage(client, finish))
	check(200, 1, false)
	must(t, g.handleFinishStage(client, finish))
	check(200, 1, false)
	ids := []uint32{reserve.ID, first.ID, ordinary, first.ID, second.ID, 0}
	reply, err := phantomQuestProgress(ctx, g.DB.Queries, p.ID, ids)
	must(t, err)
	rows := reply.GetShipCountList()
	if len(rows) != 3 || rows[0].GetKey() != reserve.ID || rows[0].GetValue() != 0 ||
		rows[1].GetKey() != first.ID || rows[1].GetValue() != 200 || rows[2].GetKey() != second.ID || rows[2].GetValue() != 1 {
		t.Fatalf("phantom progress %v", rows)
	}
	other, err := phantomQuestProgress(ctx, g.DB.Queries, p.ID+1, ids)
	must(t, err)
	if len(other.GetShipCountList()) != 0 {
		t.Fatal("another commander saw victory counts")
	}
	must(t, g.handleGetPhantomQuestProgress(client, &protobuf.CS_12212{ShipIdList: ids}))
	unlock(true)
	unlock(true)
	check(200, 1, false)
}

const metaTestSkill = 800040 // 9707011, level 1 needs 4000 exp

func studyShip(t *testing.T, g *Game, commander uint32) db.Ship {
	t.Helper()
	ctx := t.Context()
	ship, err := g.DB.CreateShip(ctx, NewShip(commander, 9707011))
	must(t, err)
	for _, id := range []uint32{metaTestSkill, 800050} {
		must(t, g.DB.AddShipSkill(ctx, db.AddShipSkillParams{ShipID: ship.ID, SkillID: id, Level: 1}))
	}
	must(t, g.DB.SetMetaTactics(ctx, db.SetMetaTacticsParams{ShipID: ship.ID, SkillID: metaTestSkill, Day: metaDay(time.Now())}))
	return ship
}

func studyProgress(t *testing.T, g *Game, ship db.Ship) (db.ShipMetaTactic, map[[2]uint32]uint32) {
	t.Helper()
	tx := newTx(t.Context(), g.DB.Queries, ship.CommanderID)
	state, err := tx.loadOneMetaTactics(ship.ID, metaDay(time.Now()))
	must(t, err)
	rows, err := tx.metaTaskProgress(state)
	must(t, err)
	counts := map[[2]uint32]uint32{}
	for _, row := range rows {
		counts[[2]uint32{row.GetSkillId(), row.GetTaskId()}] = row.GetFinishCnt()
	}
	return state.state, counts
}

func TestShipResearchMetaLimits(t *testing.T) {
	_, _, _ = fullManualFixture(t)
	if metaDayExpMax != 30000 || metaDoubleExpMax != 9000 || len(metaMissions) != 630 {
		t.Fatalf("META settings: %d %d %d", metaDayExpMax, metaDoubleExpMax, len(metaMissions))
	}
	fresh := func() metaStudy {
		return metaStudy{skill: db.ShipSkill{SkillID: metaTestSkill, Level: 1}, done: map[uint32]uint32{}}
	}
	win := TaskEvent{SubType: TaskSubWin, Count: 1}
	for _, tc := range []struct{ before, after, exp, bonus uint32 }{
		{0, 2, 60, 30}, {28, 30, 60, 30}, {29, 30, 30, 0}, {30, 30, 0, 0},
	} {
		s := fresh()
		s.done[3] = tc.before
		if s.count(win) != (tc.exp > 0) || s.done[3] != tc.after || s.skill.Exp != tc.exp || s.state.DoubleExp != tc.bonus {
			t.Fatalf("win starting at %d: %+v", tc.before, s)
		}
	}
	s := fresh()
	s.state.DayExp, s.state.DoubleExp = 17980, 8990
	s.count(win)
	s.count(win)
	if s.done[3] != 3 || s.state.DoubleExp != 9000 || s.state.DayExp != 18050 || s.skill.Exp != 70 {
		t.Fatalf("bonus cutoff: %+v", s)
	}
	s.state.DayExp = 29996
	s.count(win)
	if s.count(win) || s.done[3] != 4 || s.state.DayExp != 30000 || s.skill.Exp != 74 {
		t.Fatalf("daily cap: %+v", s)
	}
	s = fresh()
	s.skill.Exp = 3999
	s.count(win)
	if s.skill.Level != 2 || s.skill.Exp != 59 || len(s.done) != 0 || s.state.DayExp != 60 {
		t.Fatalf("level-up: %+v", s)
	}
	s.count(win)
	if s.done[3] != 2 || s.skill.Exp != 119 {
		t.Fatalf("new level: %+v", s)
	}
	s.skill.Level, s.skill.Exp = 9, 59999
	s.count(win)
	if s.skill.Level != 10 || s.skill.Exp != 0 || s.count(win) {
		t.Fatalf("max level: %+v", s)
	}
	s = fresh()
	for _, level := range []uint32{30, 31, 55, 56} {
		s.count(TaskEvent{SubType: metaShipWin, Target: level, ShipGroups: []uint32{970701, 970701}})
	}
	if s.count(TaskEvent{SubType: metaShipWin, Target: 100, ShipGroups: []uint32{970702}}) ||
		s.done[101] != 8 || s.done[102] != 6 || s.done[103] != 2 || len(s.done) != 3 {
		t.Fatalf("ship and enemy thresholds: %+v", s)
	}
}

func TestShipResearchMetaPersistence(t *testing.T) {
	g, _, _ := fullManualFixture(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "research.db")
	open := func() *db.Store {
		t.Helper()
		store, err := db.Open(path)
		must(t, err)
		return store
	}
	g.DB = open()
	t.Cleanup(func() { must(t, g.DB.Close()) })
	player := func(account uint32, name string) db.Commander {
		t.Helper()
		p, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: account, Name: name, StarterShip: 101171, RegisteredAt: time.Now().Unix()})
		must(t, err)
		return p
	}
	p := player(1, "Research")
	first, second := studyShip(t, g, p.ID), studyShip(t, g, p.ID)
	other := studyShip(t, g, player(2, "Other").ID)
	cl := &connection.Client{CommanderID: p.ID}
	commit := func(events ...TaskEvent) []*protobuf.SKILL_INFO {
		t.Helper()
		tx, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
			tx.event(events...)
			return nil
		})
		must(t, err)
		var infos []*protobuf.SKILL_INFO
		for _, msg := range tx.pushes {
			if push, ok := msg.(*protobuf.SC_63316); ok {
				if infos != nil {
					t.Fatal("multiple 63316 pushes")
				}
				infos = push.GetSkillInfoList()
			}
		}
		return infos
	}
	if len(commit(TaskEvent{SubType: TaskSubSpendOil, Count: 1})) != 0 {
		t.Fatal("unrelated event advanced research")
	}
	infos := commit(TaskEvent{SubType: TaskSubCommission, Count: 2}, TaskEvent{SubType: TaskSubExercise, Count: 1})
	if len(infos) != 2 || infos[0].GetShipId() != first.ID || infos[1].GetShipId() != second.ID {
		t.Fatalf("incorrect push recipients %v", infos)
	}
	for _, info := range infos {
		if info.GetSkillId() != metaTestSkill || info.GetSkillLevel() != 1 || info.GetDayExp() != 110 || info.GetSkillExp() != 110 || info.GetAddExp() != 110 {
			t.Fatalf("incorrect pushed progress %v", info)
		}
	}
	if state, counts := studyProgress(t, g, other); state.DayExp != 0 || len(counts) != 0 {
		t.Fatal("unrelated commander advanced")
	}
	switchTo := func(skill uint32) {
		t.Helper()
		must(t, g.handleMetaTacticsSwitch(cl, &protobuf.CS_63307{ShipId: proto.Uint32(first.ID), SkillId: proto.Uint32(skill)}))
	}
	switchTo(800050)
	switchTo(metaTestSkill) // the day's switch is already used
	commit(TaskEvent{SubType: TaskSubWin, Count: 1})
	must(t, g.DB.Close())
	g.DB = open()
	state, counts := studyProgress(t, g, first)
	if state.SkillID != 800050 || state.Switches != 1 || state.DayExp != 170 || state.DoubleExp != 85 ||
		len(counts) != 3 || counts[[2]uint32{metaTestSkill, 1}] != 2 || counts[[2]uint32{metaTestSkill, 2}] != 4 || counts[[2]uint32{800050, 3}] != 2 {
		t.Fatalf("after reopen: %+v %v", state, counts)
	}
	must(t, g.handleMetaTactics(cl, &protobuf.CS_63313{ShipId: proto.Uint32(first.ID)}))
	must(t, g.handleMetaTacticsInfo(cl, &protobuf.CS_63317{ShipIdList: []uint32{first.ID, other.ID}}))
	manualSQL(t, g, "UPDATE ship_meta_tactics SET day=0 WHERE ship_id=?", first.ID)
	switchTo(metaTestSkill)
	commit(TaskEvent{SubType: TaskSubExercise, Count: 1})
	state, counts = studyProgress(t, g, first)
	if state.SkillID != metaTestSkill || state.DayExp != 30 || state.DoubleExp != 15 || state.Switches != 1 || counts[[2]uint32{metaTestSkill, 1}] != 4 {
		t.Fatalf("day rollover: %+v %v", state, counts)
	}
	manualSQL(t, g, "UPDATE ship_skills SET exp=3990 WHERE ship_id=? AND skill_id=?", first.ID, metaTestSkill)
	infos = commit(TaskEvent{SubType: TaskSubExercise, Count: 2})
	state, counts = studyProgress(t, g, first)
	if infos[0].GetSkillLevel() != 2 || infos[0].GetSkillExp() != 50 || infos[0].GetAddExp() != 60 ||
		state.DayExp != 90 || len(counts) != 2 || counts[[2]uint32{metaTestSkill, 1}] != 2 || counts[[2]uint32{800050, 3}] != 2 {
		t.Fatalf("stale level counts or exp: %v %+v %v", infos, state, counts)
	}
	manualSQL(t, g, "UPDATE ship_meta_tactics SET day=0 WHERE ship_id=?", first.ID)
	manualSQL(t, g, "UPDATE ship_skills SET level=10 WHERE ship_id=? AND skill_id=800050", first.ID)
	switchTo(800050)
	if state, _ := studyProgress(t, g, first); state.SkillID != metaTestSkill || state.Switches != 0 {
		t.Fatalf("switched to maxed skill: %+v", state)
	}
}

func TestShipResearchMetaCampaign(t *testing.T) {
	g, p, cl, fleet := dutyFixture(t)
	ctx := t.Context()
	ship := studyShip(t, g, p.ID)
	fleet.MainTeam[0].ShipList = []uint32{ship.ID}
	chapter := dutySortie(t, g, p, cl, fleet, 0, nil)
	if chapter == nil {
		t.Fatal("sortie refused")
	}
	pos := chapter.group(1).GetPos()
	enemy := chapter.template.enemies[0].id
	setCell(chapter.cell(pos.GetRow(), pos.GetColumn()), attachEnemy, enemy, cellFlagActive)
	must(t, chapter.save(ctx, g.DB.Queries, p.ID))
	start := &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), ShipIdList: []uint32{ship.ID}}
	beginStandingCampaignBattle(t, g, p, cl, start)
	must(t, g.handleFinishStage(cl, twoFleetFinishRequest(start, scoreC)))
	beginStandingCampaignBattle(t, g, p, cl, start)
	must(t, g.handleQuitBattle(cl, &protobuf.CS_40005{System: start.System}))
	finish := twoFleetFinishRequest(start, scoreS)
	finish.KillIdList = []uint32{11, 12, 13}
	must(t, g.handleFinishStage(cl, finish))
	beginStandingCampaignBattle(t, g, p, cl, start)
	oil := dutyOil(t, g, p)
	manualSQL(t, g, "CREATE TRIGGER fail_meta_task AFTER INSERT ON ship_meta_tasks BEGIN SELECT RAISE(ABORT,'meta rollback'); END")
	err := g.handleFinishStage(cl, finish)
	manualSQL(t, g, "DROP TRIGGER fail_meta_task")
	if err == nil || !strings.Contains(err.Error(), "meta rollback") || dutyOil(t, g, p) != oil {
		t.Fatalf("mission rollback: %v", err)
	}
	_, err = g.DB.CampaignBattleBeginning(ctx, p.ID)
	must(t, err)
	if state, counts := studyProgress(t, g, ship); state.DayExp != 0 || state.DoubleExp != 0 || len(counts) != 0 {
		t.Fatalf("loss, quit or rollback advanced research: %+v %v", state, counts)
	}
	for range 2 {
		must(t, g.handleFinishStage(cl, finish))
		state, counts := studyProgress(t, g, ship)
		if counts[[2]uint32{metaTestSkill, 3}] != 2 || counts[[2]uint32{metaTestSkill, 4}] != 6 || counts[[2]uint32{metaTestSkill, 101}] != 2 {
			t.Fatalf("retry or replay: %+v %v", state, counts)
		}
		tactics, err := newTx(ctx, g.DB.Queries, p.ID).loadOneMetaTactics(ship.ID, metaDay(time.Now()))
		must(t, err)
		if state.DayExp < 132 || tactics.skillExp()[0].GetExp() != state.DayExp {
			t.Fatalf("skill experience not atomic: %+v %v", state, tactics.skillExp())
		}
	}
}

func TestShipResearchMetaWorld(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	cl := &connection.Client{CommanderID: p.ID}
	ship := studyShip(t, g, p.ID)
	tx := newTx(t.Context(), g.DB.Queries, p.ID)
	state := &worldState{MapID: 7, Maps: []worldMapID{{RandomID: 7, TemplateID: 2000}},
		Fleets: []*worldFleet{{ID: 1, Ships: []worldShip{{ID: ship.ID, HPRant: fullHP}}}}}
	var portTask uint32
	for id, cfg := range worldTasks {
		if cfg.ServerType == worldTaskServerPort && (portTask == 0 || id < portTask) {
			portTask = id
		}
	}
	if portTask == 0 {
		t.Fatal("missing port task")
	}
	state.Tasks = []worldTask{{ID: portTask, AcceptTime: 1, Progress: worldTasks[portTask].CompleteParameterNum}}
	must(t, tx.saveWorldState(state))
	must(t, tx.saveWorldMap(&worldMap{RandomID: 7, TemplateID: 2000, Attachments: []*worldAttachment{newWorldEnemy(210000, 0, 0)}}))
	start := &protobuf.CS_40001{System: proto.Uint32(systemWorld), Data: proto.Uint32(210000), ShipIdList: []uint32{ship.ID}}
	must(t, g.handleBeginStage(cl, start))
	finish := twoFleetFinishRequest(start, scoreS)
	finish.KillIdList = []uint32{21, 22}
	for range 2 {
		must(t, g.handleFinishStage(cl, finish))
		must(t, g.handleWorldSubmitTask(cl, &protobuf.CS_33207{TaskId: proto.Uint32(portTask)}))
	}
	_, counts := studyProgress(t, g, ship)
	for id, want := range map[uint32]uint32{3: 2, 5: 2, 6: 4, 7: 2, 101: 0, 200: 2} {
		if counts[[2]uint32{metaTestSkill, id}] != want {
			t.Fatalf("world mission %d want %d: %v", id, want, counts)
		}
	}
	cur := openWorldBossSeasonForTest(t)
	wb133Edit(t, g, p.ID, func(b *worldBoss) { b.SummonPt = 100 })
	for range 2 {
		must(t, wb133Summon(g, cl, cur))
	}
	must(t, g.handleBeginStage(cl, &protobuf.CS_40001{System: proto.Uint32(systemWorldBoss), Data: proto.Uint32(p.ID), ShipIdList: []uint32{ship.ID}}))
	_, counts = studyProgress(t, g, ship)
	if counts[[2]uint32{metaTestSkill, 301}] != 2 || counts[[2]uint32{metaTestSkill, 302}] != 1 {
		t.Fatalf("beacon analysis and participation: %v", counts)
	}
}
