package game

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestMetaClassroomEligibility(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx, id := t.Context(), player.ID
	client := &connection.Client{CommanderID: id}
	ship := studyShip(t, g, id)
	const book = 16001
	if player.SkillClassNum == 0 || skillMaxLevel(metaTestSkill) <= 1 || lessonBooks[book].exp != 100 {
		t.Fatal("fixture must otherwise qualify for a regular lesson")
	}
	must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: id, ItemID: book, Count: 1}))
	req := &protobuf.CS_22201{RoomId: proto.Uint32(1), ShipId: proto.Uint32(ship.ID), SkillPos: proto.Uint32(metaTestSkill), ItemId: proto.Uint32(book)}
	must(t, g.handleStartLesson(client, req))
	classes, err := g.DB.ListSkillClasses(ctx, id)
	must(t, err)
	if len(classes) != 0 || mgItem(t, g, id, book) != 1 {
		t.Fatalf("META lesson occupied a room or consumed a book: %+v", classes)
	}

	// A lesson from an older save must still pay its earned experience once.
	finish := time.Now().Unix() - 1
	must(t, g.DB.AddSkillClass(ctx, db.AddSkillClassParams{
		CommanderID: id, RoomID: 1, ShipID: ship.ID, SkillID: metaTestSkill, ItemID: book,
		StartTime: finish - 7200, FinishTime: finish, Exp: 75,
	}))
	end := &protobuf.CS_22203{RoomId: proto.Uint32(1), Type: proto.Uint32(cancelTypeAuto)}
	must(t, g.handleEndLesson(client, end))
	must(t, g.handleEndLesson(client, end))
	skill, err := g.DB.GetShipSkill(ctx, db.GetShipSkillParams{CommanderID: id, ShipID: ship.ID, SkillID: metaTestSkill})
	must(t, err)
	classes, err = g.DB.ListSkillClasses(ctx, id)
	must(t, err)
	if len(classes) != 0 || skill.Level != 1 || skill.Exp != 75 || mgItem(t, g, id, book) != 1 {
		t.Fatalf("saved lesson: skill=%+v classes=%+v", skill, classes)
	}
}
