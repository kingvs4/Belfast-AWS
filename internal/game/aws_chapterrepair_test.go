package game

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func repairRequest(group, ship uint32) *protobuf.CS_13103 {
	return &protobuf.CS_13103{Act: proto.Uint32(6), GroupId: proto.Uint32(group), ActArg_1: proto.Uint32(ship)}
}

func repairReply(t *testing.T, client *connection.Client) *protobuf.SC_13104 {
	t.Helper()
	reader := bytes.NewReader(reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes())
	frame, err := protocol.ReadFrame(reader)
	must(t, err)
	if protocol.ParseHeader(frame).ID != 13104 {
		t.Fatal("missing SC_13104")
	}
	msg := new(protobuf.SC_13104)
	must(t, proto.Unmarshal(frame[protocol.HeaderSize:], msg))
	return msg
}

func TestChapterRepairLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, p, client, _ := standingCampaignBattle(t)
		id, ctx := p.ID, t.Context()
		time.Sleep(time.Until(nextDay(time.Now()).Add(-time.Second)))
		if dailyLevels[chapterRepairDayID] != nil || chapterDayID == chapterRepairDayID {
			t.Fatal("repair counter conflicts with a daily quota")
		}
		first := lifecycleChapter(t, g, id)
		ship := first.group(1).ShipList[0].GetId()
		other := first.group(2).ShipList[0].GetId()
		damage := func(hp uint32) {
			t.Helper()
			s := lifecycleChapter(t, g, id)
			s.group(1).ShipList[0].HpRant = proto.Uint32(hp)
			s.group(2).ShipList[0].HpRant = proto.Uint32(23)
			must(t, s.save(ctx, g.DB.Queries, id))
		}
		check := func(hp, count, free, paid uint32) {
			t.Helper()
			msg, err := currentChapter(ctx, g.DB.Queries, id)
			must(t, err)
			if msg.DailyRepairCount == nil || msg.GetDailyRepairCount() != count {
				t.Fatalf("SC_13000 count %d, want %d", msg.GetDailyRepairCount(), count)
			}
			groups := msg.GetCurrentChapter().GetMainGroupList()
			if len(groups) != 2 || groups[0].ShipList[0].GetHpRant() != hp || groups[1].ShipList[0].GetHpRant() != 23 {
				t.Fatalf("expected hp %d, 23: %v", hp, groups)
			}
			if a, b := resourceAmount(t, g, id, ResourceFreeGem), resourceAmount(t, g, id, ResourceGem); a != free || b != paid {
				t.Fatalf("balance %d/%d, want %d/%d", a, b, free, paid)
			}
		}
		request := func(group, target uint32, success bool) {
			t.Helper()
			c := &connection.Client{CommanderID: id}
			must(t, g.handleChapterOp(c, repairRequest(group, target)))
			reply := repairReply(t, c)
			ships := reply.GetShipUpdate()
			if success {
				if reply.GetResult() != 0 || len(ships) != 1 || ships[0].GetId() != target || ships[0].GetHpRant() != fullHP {
					t.Fatal(reply)
				}
			} else if reply.GetResult() == 0 || len(ships) != 0 {
				t.Fatalf("accepted invalid repair: %v", reply)
			}
		}
		damage(3000)
		request(1, ship, false)
		request(1, other, false)
		request(0, other, false)
		request(1, 0, false)
		check(3000, 0, 0, 0)
		damage(2999)
		request(1, ship, true)
		request(1, ship, false)
		check(fullHP, 1, 0, 0)
		damage(0)
		gr130Set(t, g, id, ResourceFreeGem, 40)
		gr130Set(t, g, id, ResourceGem, 59)
		request(1, ship, false)
		check(0, 1, 40, 59)
		gr130Set(t, g, id, ResourceGem, 360)
		manualSQL(t, g, "CREATE TRIGGER repair_abort BEFORE UPDATE ON chapter_states BEGIN SELECT RAISE(ABORT,'repair rollback'); END")
		err := g.handleChapterOp(client, repairRequest(1, ship))
		if err == nil || !strings.Contains(err.Error(), "repair rollback") {
			t.Fatalf("save failed: %v", err)
		}
		manualSQL(t, g, "DROP TRIGGER repair_abort")
		check(0, 1, 40, 360)
		for n := uint32(2); n <= 4; n++ {
			request(1, ship, true)
			request(1, ship, false)
			check(fullHP, n, 0, 500-100*n)
			damage(0)
		}
		request(1, ship, false)
		check(0, 4, 0, 100)
		time.Sleep(time.Second)
		check(0, 0, 0, 100)
		request(1, ship, true)
		check(fullHP, 1, 0, 100)
		day, err := readChapterDay(ctx, g.DB.Queries, id, time.Now())
		must(t, err)
		if day.current || day.elite != 0 || day.repairs != 1 {
			t.Fatalf("repair changed the chapter victory date: %+v", day)
		}
		lifecycleOp(t, g, client, opRetreat, 0, 0)
		request(1, ship, false)
		login, err := currentChapter(ctx, g.DB.Queries, id)
		must(t, err)
		if login.CurrentChapter != nil || login.GetDailyRepairCount() != 1 {
			t.Fatal(login)
		}
	})
}

func TestChapterRepairReceiptAndRace(t *testing.T) {
	g, p, client, begin := standingCampaignBattle(t)
	ctx, id := t.Context(), p.ID
	s := lifecycleChapter(t, g, id)
	ship := s.group(1).ShipList[0]
	ship.HpRant = proto.Uint32(1000)
	must(t, s.save(ctx, g.DB.Queries, id))
	before := beginStandingCampaignBattle(t, g, p, client, begin)
	c := &connection.Client{CommanderID: id}
	must(t, g.handleChapterOp(c, repairRequest(1, ship.GetId())))
	after, err := g.DB.CampaignBattleBeginning(ctx, id)
	must(t, err)
	if repairReply(t, c).GetResult() == 0 || !reflect.DeepEqual(before, after) {
		t.Fatal("repair superseded a pending battle")
	}
	must(t, g.DB.DeleteCampaignBattleBeginning(ctx, id))
	lifecycleOp(t, g, client, 6, 1, ship.GetId())
	gr130Set(t, g, id, ResourceGem, 200)
	must(t, s.save(ctx, g.DB.Queries, id)) // damage again before two paid requests
	clients := []*connection.Client{{CommanderID: id}, {CommanderID: id}}
	results := make(chan error, len(clients))
	for _, caller := range clients {
		go func() { results <- g.handleChapterOp(caller, repairRequest(1, ship.GetId())) }()
	}
	for range clients {
		must(t, <-results)
	}
	one, two := repairReply(t, clients[0]), repairReply(t, clients[1])
	login, err := currentChapter(ctx, g.DB.Queries, id)
	must(t, err)
	if (one.GetResult() == 0) == (two.GetResult() == 0) || login.GetDailyRepairCount() != 2 || resourceAmount(t, g, id, ResourceGem) != 100 {
		t.Fatalf("concurrent repairs: %v / %v, used %d", one, two, login.GetDailyRepairCount())
	}
}
