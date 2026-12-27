package game

import (
	"context"
	"maps"
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestRushAutoRefusesActiveCampaign(t *testing.T) {
	g, player, client, _ := standingCampaignBattle(t)
	ctx := context.Background()
	id := player.ID
	const series = 7001
	now := time.Now()
	openForTest(t, rushAutoConfigs[series].LinkID)
	seedRushRecord(t, g, id, series, 100)
	addAutoTicket(t, g, id, chapterTicketMain, now.Add(time.Hour).Unix(), 1)
	setOil(t, g, id, 100)

	chapter, err := g.DB.GetChapterState(ctx, id)
	must(t, err)
	before, present := autoStateRow(t, g, id)
	tickets := autoTickets(t, g, id)
	records := rushRecords(t, g, id)
	if list, err := rushStart(g, id, series, 1, 1, now); !refused(err) || len(list) != 0 {
		t.Fatalf("Rush during campaign: list %v err %v", list, err)
	}
	req := &protobuf.CS_13012{Type: proto.Uint32(chapterAutoRush), Id: proto.Uint32(series), Num: proto.Uint32(1), TicketNum: proto.Uint32(1)}
	must(t, g.handleStartChapterAuto(client, req))
	after, err := g.DB.GetChapterState(ctx, id)
	must(t, err)
	if !reflect.DeepEqual(after, chapter) {
		t.Fatal("Rush changed the active chapter")
	}
	if !maps.Equal(autoTickets(t, g, id), tickets) || voteResource(t, g, id, ResourceOil) != 100 {
		t.Fatal("refused Rush consumed a permit or oil")
	}
	if state, ok := autoStateRow(t, g, id); ok != present || state != before || !maps.Equal(rushRecords(t, g, id), records) {
		t.Fatal("refused Rush changed handover time, stored oil or records")
	}
	battles, err := g.DB.ListChapterAutoBattles(ctx, id)
	must(t, err)
	if len(battles) != 0 {
		t.Fatalf("refused Rush queued %v", battles)
	}

	// The exact same record, ticket and balance work once the map is gone.
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	list, err := rushStart(g, id, series, 1, 1, now)
	must(t, err)
	if len(list) != 1 || list[0].GetSeconds() != 100 || list[0].GetType() != chapterAutoRush {
		t.Fatalf("Rush after retreat: %v", list)
	}
	if voteResource(t, g, id, ResourceOil) != 92 || len(autoTickets(t, g, id)) != 0 {
		t.Fatal("valid Rush did not spend one permit and eight oil")
	}
}
