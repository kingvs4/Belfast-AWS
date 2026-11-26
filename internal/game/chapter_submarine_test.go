package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func submarineFixture(t *testing.T) (*Game, db.Commander, db.Ship, db.Ship, *protobuf.FLEET_INFO) {
	t.Helper()
	g, p, _ := fullManualFixture(t)
	surface := addManualFixtureShip(t, g, p.ID, 30)
	var template uint32
	for id, cfg := range ownableShips {
		if cfg.Type == 8 && (template == 0 || id < template) {
			template = id
		}
	}
	sub, err := g.DB.CreateShip(context.Background(), NewShip(p.ID, template))
	if err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleUpdateFleet(client, &protobuf.CS_12102{Id: proto.Uint32(11), ShipList: []uint32{sub.ID}}); err != nil {
		t.Fatal(err)
	}
	manualSQL(t, g, "INSERT INTO commander_resources(commander_id,resource_id,amount) VALUES(?,2,100000)", p.ID)
	return g, p, surface, sub, &protobuf.FLEET_INFO{Id: proto.Uint32(1),
		MainTeam: []*protobuf.TEAM_INFO{{Id: proto.Uint32(1), ShipList: []uint32{surface.ID}}},
		SubmarineTeam: []*protobuf.TEAM_INFO{{Id: proto.Uint32(11), ShipList: []uint32{sub.ID}}}}
}

func TestCampaignSubmarineSortieRequiredFieldsAndPersistence(t *testing.T) {
	for _, chapter := range []uint32{304, 504} {
		t.Run(stringLevel(chapter), func(t *testing.T) {
			g, p, surface, sub, fleet := submarineFixture(t)
			client := &connection.Client{CommanderID: p.ID}
			if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}); err != nil {
				t.Fatal(err)
			}
			session, err := loadChapter(context.Background(), g.DB.Queries, p.ID)
			if err != nil || session == nil || len(session.info.SubmarineGroupList) != 1 {
				t.Fatalf("missing submarine session: %v %v", session, err)
			}
			group := session.info.SubmarineGroupList[0]
			if group.GetId() != 11 || group.GetFleetId() != 11 || group.ShipList[0].GetId() != sub.ID ||
				group.StepCount == nil || group.GetBullet() != shipStatistics[sub.TemplateID].Ammo+chapterTemplates[chapter].ammoSubmarine ||
				group.GetPos().GetRow() != group.GetStartPos().GetRow() || group.GetPos().GetColumn() != group.GetStartPos().GetColumn() {
				t.Fatalf("wrong submarine info %+v", group)
			}
			if err := proto.CheckInitialized(session.info); err != nil {
				t.Fatal(err)
			}
			if session.info.MainGroupList[0].ShipList[0].GetId() != surface.ID {
				t.Fatal("surface fleet changed")
			}
			again, err := loadChapter(context.Background(), g.DB.Queries, p.ID)
			if err != nil || !proto.Equal(session.info, again.info) {
				t.Fatalf("save/reload mismatch: %v", err)
			}
		})
	}
}

func TestCampaignSubmarineIllegalTeamsNoSortieOrSpend(t *testing.T) {
	g, p, surface, sub, fleet := submarineFixture(t)
	ctx := context.Background()
	for _, modify := range []func(*protobuf.FLEET_INFO){
		func(f *protobuf.FLEET_INFO) { f.SubmarineTeam[0].ShipList = []uint32{surface.ID} },
		func(f *protobuf.FLEET_INFO) { f.SubmarineTeam[0].ShipList = []uint32{sub.ID, sub.ID} },
		func(f *protobuf.FLEET_INFO) { f.SubmarineTeam[0].ShipList = []uint32{9999999} },
		func(f *protobuf.FLEET_INFO) { f.MainTeam[0].ShipList = []uint32{sub.ID} },
		func(f *protobuf.FLEET_INFO) { f.SubmarineTeam[0].Id = proto.Uint32(15) },
	} {
		invalid := proto.Clone(fleet).(*protobuf.FLEET_INFO)
		modify(invalid)
		if _, err := checkSortieSubmarines(ctx, g.DB.Queries, p.ID, chapterTemplates[304], invalid); !refused(err) {
			t.Fatalf("invalid fleet accepted: %v", err)
		}
	}
	if _, err := checkSortieSubmarines(ctx, g.DB.Queries, p.ID, chapterTemplates[104], fleet); !refused(err) {
		t.Fatalf("unsupported chapter accepted: %v", err)
	}
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(104), Fleet: fleet}); err != nil {
		t.Fatal(err)
	}
	if session, err := loadChapter(ctx, g.DB.Queries, p.ID); err != nil || session != nil {
		t.Fatalf("invalid sortie stored: %v %v", session, err)
	}
	rows, err := g.DB.HandbookRows(ctx, "SELECT amount FROM commander_resources WHERE commander_id=? AND resource_id=2", p.ID)
	if err != nil || rows[0][0] != 100000 {
		t.Fatalf("refusal spent oil: %v %v", rows, err)
	}
}

func TestCampaignSubmarineEquipmentHuntingInheritanceAndNonStacking(t *testing.T) {
	g,p,_,sub,_:=submarineFixture(t)
	ctx:=context.Background()
	ships:=map[uint32]db.Ship{sub.ID:sub}
	base,err:=chapterSubmarineEquipment(ctx,g.DB.Queries,p.ID,ships)
	if err!=nil || base[sub.ID]!=(submarineEquipmentBonus{}){t.Fatal("unexpected base bonus",base,err)}
	manualSQL(t,g,"INSERT INTO ship_equipments(ship_id,pos,equip_id,skin_id) VALUES(?,4,3151,0)",sub.ID)
	bonuses,err:=chapterSubmarineEquipment(ctx,g.DB.Queries,p.ID,ships)
	if err!=nil || bonuses[sub.ID].HuntingLevel!=2{t.Fatal("upgraded inherited equipment missing",bonuses,err)}
	manualSQL(t,g,"INSERT INTO ship_equipments(ship_id,pos,equip_id,skin_id) VALUES(?,5,3153,0)",sub.ID)
	bonuses,err=chapterSubmarineEquipment(ctx,g.DB.Queries,p.ID,ships)
	if err!=nil || bonuses[sub.ID].HuntingLevel!=2{t.Fatal("same equip_limit stacked",bonuses,err)}
	// An invalid weapon-slot record must not gain auxiliary range bonuses.
	manualSQL(t,g,"DELETE FROM ship_equipments WHERE ship_id=?",sub.ID)
	manualSQL(t,g,"INSERT INTO ship_equipments(ship_id,pos,equip_id,skin_id) VALUES(?,1,3151,0)",sub.ID)
	invalid,err:=chapterSubmarineEquipment(ctx,g.DB.Queries,p.ID,ships)
	if err!=nil || invalid[sub.ID]!=(submarineEquipmentBonus{}){t.Fatal("invalid slot bonus applied",invalid,err)}
	if _,err:=chapterSubmarineEquipment(ctx,g.DB.Queries,p.ID+999,ships);!refused(err){t.Fatal("cross-owner equipment read allowed",err)}
	// Select an actual offset added by this equipment, not an invented range.
	stat:=shipStatistics[sub.TemplateID]
	group:=&protobuf.GROUPINCHAPTER_P13{StartPos:cellPos(20,20),ShipList:[]*protobuf.SHIPINCHAPTER_P13{{Id:proto.Uint32(sub.ID),HpRant:proto.Uint32(fullHP)}}}
	var target *protobuf.CHAPTERCELLPOS_P13
	for _,level:=range stat.HuntingRange {
		for _,offset:=range level {
			pos:=cellPos(uint32(20+offset[0]),uint32(20+offset[1]))
			if !submarineInRange(group,pos,ships,nil) && submarineInRange(group,pos,ships,bonuses){target=pos;break}
		}
		if target!=nil{break}
	}
	if target==nil{t.Fatal("no reviewed extra hunting offset")}
	group.ShipList[0].HpRant=proto.Uint32(0)
	if submarineInRange(group,target,ships,bonuses){t.Fatal("dead submarine had hunting range")}
}

func TestCampaignSubmarineEquipmentAmmoAddedToChapterOnce(t *testing.T) {
	g,p,_,sub,fleet:=submarineFixture(t)
	ctx:=context.Background()
	manualSQL(t,g,"INSERT INTO ship_equipments(ship_id,pos,equip_id,skin_id) VALUES(?,4,3151,0)",sub.ID)
	// Explicit synthetic parameter isolates arithmetic; real hunting data is
	// tested above, this does not claim a real equipment grants three ammo.
	old:=equipSubmarineBonuses[3151]
	equipSubmarineBonuses[3151]=submarineEquipmentBonus{Ammo:3,HuntingLevel:old.HuntingLevel}
	t.Cleanup(func(){equipSubmarineBonuses[3151]=old})
	client:=&connection.Client{CommanderID:p.ID}
	if err:=g.handleTracking13101(client,&protobuf.CS_13101{Id:proto.Uint32(304),Fleet:fleet});err!=nil{t.Fatal(err)}
	session,err:=loadChapter(ctx,g.DB.Queries,p.ID)
	if err!=nil || session==nil{t.Fatal(err)}
	want:=shipStatistics[sub.TemplateID].Ammo+chapterTemplates[304].ammoSubmarine+3
	if got:=session.info.SubmarineGroupList[0].GetBullet();got!=want{t.Fatalf("ammo=%d want=%d",got,want)}
	again,err:=loadChapter(ctx,g.DB.Queries,p.ID)
	if err!=nil || again.info.SubmarineGroupList[0].GetBullet()!=want{t.Fatal("load applied equipment ammo again",err)}
}

func TestCampaignSubmarineSettlementAmmoOilHPAndDuplicateGuard(t *testing.T) {
	g, p, surface, sub, fleet := submarineFixture(t)
	ctx := context.Background()
	now := time.Now()
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{23014}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(304), Fleet: fleet}); err != nil {
		t.Fatal(err)
	}
	session, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || session == nil {
		t.Fatal(err)
	}
	group := session.info.SubmarineGroupList[0]
	// Place the enemy on a real hunting-range cell in this isolated fixture.
	stat := shipStatistics[sub.TemplateID]
	if len(stat.HuntingRange) == 0 || len(stat.HuntingRange[0]) == 0 {
		t.Fatal("no hunting range in data")
	}
	var target *protobuf.CHAPTERCELLINFO_P13
	for _, offsets := range stat.HuntingRange[:min(int(max(stat.HuntingRangeLevel, 1)), len(stat.HuntingRange))] {
		for _, at := range offsets {
			r, c := int32(group.GetStartPos().GetRow())+at[0], int32(group.GetStartPos().GetColumn())+at[1]
			if r >= 0 && c >= 0 && session.cell(uint32(r), uint32(c)) != nil {
				target = session.cell(uint32(r), uint32(c))
				break
			}
		}
		if target != nil { break }
	}
	if target == nil { t.Fatal("no real hunting cell") }
	enemy := session.template.enemies[0].id
	setCell(target, attachEnemy, enemy, cellFlagActive)
	session.info.MainGroupList[0].Pos = proto.Clone(target.Pos).(*protobuf.CHAPTERCELLPOS_P13)
	if err := session.save(ctx, g.DB.Queries, p.ID); err != nil { t.Fatal(err) }
	finish := &protobuf.CS_40003{System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), Score: proto.Uint32(scoreS),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(surface.ID), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)},
			{ShipId: proto.Uint32(sub.ID), HpRest: proto.Uint32(8000), DamageCause: proto.Uint32(50)}}}
	if err := g.handleFinishStage(client, finish); err != nil { t.Fatal(err) }
	if fixtureTask(t, g, p.ID, 23014).Progress != 0 { t.Fatal("finish without begin counted") }
	if err := g.handleBeginStage(client, &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), ShipIdList: []uint32{surface.ID}}); err != nil { t.Fatal(err) }
	// Unaffordable support rolls back the battle receipt, ammo, HP, and count.
	manualSQL(t, g, "UPDATE commander_resources SET amount=0 WHERE commander_id=? AND resource_id=2", p.ID)
	if err := g.handleFinishStage(client, finish); err != nil { t.Fatal(err) }
	blocked, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || blocked.info.SubmarineGroupList[0].GetBullet() != group.GetBullet() || fixtureTask(t, g, p.ID, 23014).Progress != 0 {
		t.Fatalf("unaffordable support did not roll back: %v", err)
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); err != nil { t.Fatal("receipt lost on refused finish", err) }
	manualSQL(t, g, "UPDATE commander_resources SET amount=100000 WHERE commander_id=? AND resource_id=2", p.ID)
	if err := g.handleFinishStage(client, finish); err != nil { t.Fatal(err) }
	session, err = loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil { t.Fatal(err) }
	got := session.info.SubmarineGroupList[0]
	if got.GetBullet()+1 != group.GetBullet() || got.ShipList[0].GetHpRant() != 8000 || fixtureTask(t, g, p.ID, 23014).Progress != 1 {
		t.Fatalf("settlement missing: %+v", got)
	}
	before, _ := g.DB.GetShip(ctx, db.GetShipParams{CommanderID:p.ID, ID:sub.ID})
	if before.Exp == 0 { t.Fatal("submarine got no EXP") }
	if err := g.handleFinishStage(client, finish); err != nil { t.Fatal(err) }
	after, _ := g.DB.GetShip(ctx, db.GetShipParams{CommanderID:p.ID, ID:sub.ID})
	if before.Exp != after.Exp { t.Fatal("duplicate granted EXP") }
	if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); err == nil { t.Fatal("begin receipt not consumed") }
	// A legitimate loss is a participation, but replaying it isn't another one.
	setCell(target, attachEnemy, enemy, cellFlagActive)
	session.info.CellList = blocked.info.CellList
	setCell(session.cell(target.GetPos().GetRow(), target.GetPos().GetColumn()), attachEnemy, enemy, cellFlagActive)
	if err := session.save(ctx, g.DB.Queries, p.ID); err != nil { t.Fatal(err) }
	if err := g.handleBeginStage(client, &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), ShipIdList: []uint32{surface.ID}}); err != nil { t.Fatal(err) }
	finish.Score = proto.Uint32(scoreC)
	if err := g.handleFinishStage(client, finish); err != nil { t.Fatal(err) }
	lost, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || lost.info.SubmarineGroupList[0].GetBullet() != 0 { t.Fatalf("loss ammo not stored: %v", err) }
	if err := g.handleFinishStage(client, finish); err != nil { t.Fatal(err) }
	again, _ := loadChapter(ctx, g.DB.Queries, p.ID)
	if !proto.Equal(lost.info, again.info) { t.Fatal("loss replay changed chapter") }
}