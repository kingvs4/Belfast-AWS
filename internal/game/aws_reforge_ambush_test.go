package game

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestConfirmReforgeSpWeaponRetry(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	const template = 10000
	if cfg := spweapons[template]; cfg.Random1 < 7 || cfg.Random2 < 3 {
		t.Fatalf("unexpected roll range for %d: %+v", template, cfg)
	}
	// A repeated discard would leave the same values even if it wrote a row.
	manualSQL(t, g, `CREATE TRIGGER reject_empty_confirmation BEFORE UPDATE ON spweapons
		WHEN OLD.attr_temp_1 = 0 AND OLD.attr_temp_2 = 0 AND NEW.attr_temp_1 = 0 AND NEW.attr_temp_2 = 0
		BEGIN SELECT RAISE(ABORT, 'updated with no pending roll'); END`)
	for _, tc := range []struct {
		name         string
		cmd          uint32
		temp1, temp2 uint32
		want1, want2 uint32
	}{
		{"exchange", 1, 7, 3, 7, 3},
		{"discard", 0, 7, 3, 2, 1},
		{"only first", 1, 7, 0, 7, 0},
		{"only second", 1, 0, 3, 0, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, err := g.DB.CreateSpWeapon(ctx, db.CreateSpWeaponParams{
				CommanderID: player.ID, TemplateID: template, Attr1: 2, Attr2: 1, Pt: 4,
			})
			must(t, err)
			must(t, g.DB.UpdateSpWeapon(ctx, db.UpdateSpWeaponParams{
				CommanderID: player.ID, ID: row.ID, TemplateID: template, Pt: row.Pt,
				Attr1: row.Attr1, Attr2: row.Attr2, AttrTemp1: tc.temp1, AttrTemp2: tc.temp2,
			}))
			want := row
			want.Attr1, want.Attr2 = tc.want1, tc.want2
			// Neither discard nor exchange may write again once the roll is cleared.
			for i, cmd := range []uint32{tc.cmd, 0, spweaponConfirmExchange} {
				must(t, g.handleConfirmReforgeSpWeapon(client, &protobuf.CS_14207{
					ShipId: proto.Uint32(0), SpweaponId: proto.Uint32(row.ID), Cmd: proto.Uint32(cmd),
				}))
				got, err := g.DB.GetSpWeapon(ctx, db.GetSpWeaponParams{CommanderID: player.ID, ID: row.ID})
				must(t, err)
				if got != want {
					t.Fatalf("attempt %d cmd %d: stored %+v, want %+v", i+1, cmd, got, want)
				}
			}
		})
	}
}

func TestLoopSkipsScriptedAmbush(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ship := addManualFixtureShip(t, g, player.ID, 30)
	// CN 1-1 has a straight route from (4,1) to (4,5). Only (4,3) can
	// trigger an ambush, and its scripted rate guarantees one in normal mode.
	const chapter = 101
	const oil = 1000
	manualSQL(t, g, "INSERT INTO commander_resources VALUES(?,?,?)", player.ID, ResourceOil, oil)
	manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id,progress) VALUES(?,?,99)", player.ID, chapter)
	fleet := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: []*protobuf.TEAM_INFO{
		{Id: proto.Uint32(1), ShipList: []uint32{ship.ID}},
	}}
	start := func(loop uint32) {
		t.Helper()
		must(t, g.handleTracking13101(client, &protobuf.CS_13101{
			Id: proto.Uint32(chapter), Fleet: fleet, LoopFlag: proto.Uint32(loop),
		}))
	}
	start(1)
	saved, err := loadChapter(context.Background(), g.DB.Queries, player.ID)
	must(t, err)
	if saved != nil || voteResource(t, g, player.ID, ResourceOil) != oil {
		t.Fatal("loop at 99% entered the map or spent oil")
	}
	manualSQL(t, g, "UPDATE chapter_progress SET progress=100 WHERE commander_id=? AND chapter_id=?", player.ID, chapter)
	for _, loop := range []uint32{0, 1} {
		start(loop)
		must(t, g.handleChapterOp(client, &protobuf.CS_13103{
			Act: proto.Uint32(opMove), GroupId: proto.Uint32(1), ActArg_1: proto.Uint32(4), ActArg_2: proto.Uint32(5),
		}))
		session := lifecycleChapter(t, g, player.ID)
		group := session.group(1)
		cell := session.cell(4, 3)
		if session.info.GetLoopFlag() != loop || group == nil || cell == nil {
			t.Fatalf("loop %d: incomplete saved sortie", loop)
		}
		steps := uint32(4)
		if loop == 0 {
			steps = 2
			if len(session.ambushed) != 1 || session.ambushed[0] != [2]uint32{4, 3} ||
				cell.GetItemType() != attachAmbush || cell.GetItemFlag() != cellFlagAmbush {
				t.Fatalf("normal ambush: cell %v, history %v", cell, session.ambushed)
			}
		} else if len(session.ambushed) != 0 || cell.GetItemType() != attachNone || cell.GetItemFlag() != cellFlagActive {
			t.Fatalf("loop ambush: cell %v, history %v", cell, session.ambushed)
		}
		if !proto.Equal(group.GetPos(), cellPos(4, 1+steps)) || group.GetStepCount() != steps || session.info.GetMoveStepCount() != steps {
			t.Fatalf("loop %d: at %v, fleet steps %d, map steps %d", loop, group.GetPos(), group.GetStepCount(), session.info.GetMoveStepCount())
		}
		if got := voteResource(t, g, player.ID, ResourceOil); got != oil-(loop+1)*session.template.oil {
			t.Fatalf("loop %d: oil left %d", loop, got)
		}
		lifecycleOp(t, g, client, opRetreat, 0, 0)
	}
}
