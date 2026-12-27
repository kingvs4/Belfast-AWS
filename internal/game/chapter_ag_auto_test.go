package game

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestAGChapterAutoLifecycle(t *testing.T) {
	g, player, client, fleet := dutyFixture(t)
	ctx := context.Background()
	now := time.Now()
	config, ok := chapterAutoConfigs[dutyChapter]
	if !ok || config.OilLimit == 0 || config.ClassExp == 0 {
		t.Fatal("handover fixture needs a configured stage with oil and proficiency")
	}
	run := &protobuf.CS_13012{Type: proto.Uint32(chapterAutoCampaign), Id: proto.Uint32(dutyChapter),
		Num: proto.Uint32(2), TicketNum: proto.Uint32(1)}
	var scheduled []*protobuf.CHAPTER_AUTO_BATTLE
	start := func() error {
		_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
			var err error
			scheduled, err = tx.startChapterAuto(run, now)
			return err
		})
		return err
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(g.DB.SaveChapterAutoRecord(ctx, db.SaveChapterAutoRecordParams{
		CommanderID: player.ID, Type: chapterAutoCampaign, ChapterID: dutyChapter, Seconds: 60,
	}))
	progress, err := chapterProgress(ctx, g.DB.Queries, player.ID, dutyChapter)
	check(err)
	progress.Progress = 99
	check(g.DB.SaveChapterProgress(ctx, db.SaveChapterProgressParams(progress)))
	if err := start(); !errors.Is(err, errRefused) {
		t.Fatalf("uncleared stage: %v", err)
	}
	progress.Progress = 100
	check(g.DB.SaveChapterProgress(ctx, db.SaveChapterProgressParams(progress)))
	if err := start(); !errors.Is(err, ErrNotEnough) {
		t.Fatalf("missing permit: %v", err)
	}
	expiry := now.Add(24 * time.Hour).Unix()
	for kind := uint32(1); kind <= 3; kind++ {
		check(g.DB.AddChapterAutoTickets(ctx, db.AddChapterAutoTicketsParams{
			CommanderID: player.ID, Type: kind, ExpireAt: expiry, Count: 2,
		}))
	}
	check(saveChapterAutoState(ctx, g.DB.Queries, db.ChapterAutoState{
		CommanderID: player.ID, Day: startOfDay(now).Unix(), TimeUsed: chapterAutoTimeLimit,
	}))
	if err := start(); !errors.Is(err, errRefused) {
		t.Fatalf("exhausted daily time: %v", err)
	}
	check(g.handleAddChapterAutoTime(client, &protobuf.CS_13016{TicketNum_1: proto.Uint32(1), TicketNum_3: proto.Uint32(1)}))
	state, err := chapterAutoState(ctx, g.DB.Queries, player.ID, now)
	check(err)
	if state.ExtraTime != chapterAutoTicketSeconds[1]+chapterAutoTicketSeconds[3] {
		t.Fatalf("added time = %v", state)
	}
	tickets, err := validChapterTickets(ctx, g.DB.Queries, player.ID, now)
	check(err)
	if len(tickets) != 3 || tickets[0].Count != 1 || tickets[1].Count != 2 || tickets[2].Count != 1 {
		t.Fatalf("wrong ticket types consumed: %v", tickets)
	}
	tx := newTx(ctx, g.DB.Queries, player.ID)
	oil, err := tx.resourceAmount(ResourceOil)
	check(err)
	check(start())
	if len(scheduled) != 2 || scheduled[0].GetTicketTime() != uint32(expiry) || scheduled[1].GetTicketTime() != 0 {
		t.Fatalf("wrong schedule: %v", scheduled)
	}
	if got, err := tx.resourceAmount(ResourceOil); err != nil || got != oil-config.OilLimit {
		t.Fatalf("handover oil = %d, %v", got, err)
	}
	if err := start(); !errors.Is(err, errRefused) {
		t.Fatalf("duplicate start: %v", err)
	}
	if sortie := dutySortie(t, g, player, client, fleet, 0, nil); sortie != nil {
		t.Fatal("sortie started during handover")
	}
	// Drive the claim at the second finish time without sleeping.
	finishAt := now.Add(2 * time.Duration(chapterAutoFixTime(dutyChapter, 60)) * time.Second)
	var reply *protobuf.SC_13015
	end := func() error {
		_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
			var err error
			reply, err = tx.endChapterAuto(finishAt)
			return err
		})
		return err
	}
	check(end())
	if reply.GetClassExp() != 2*config.ClassExp || len(reply.GetDropList()) == 0 || reply.GetOil() != 0 {
		t.Fatalf("claim rewards: %v", reply)
	}
	if err := end(); !errors.Is(err, errRefused) {
		t.Fatalf("duplicate claim: %v", err)
	}
	tomorrow := startOfDay(now).AddDate(0, 0, 1).Add(time.Second)
	state, err = chapterAutoState(ctx, g.DB.Queries, player.ID, tomorrow)
	check(err)
	if state.TimeUsed != 0 || state.ExtraTime != 0 || chapterAutoRemaining(state) != int64(chapterAutoTimeLimit) {
		t.Fatalf("new day: %+v", state)
	}
}

func TestAGChapterAutoRefusesActiveSortie(t *testing.T) {
	g, player, client, _ := standingCampaignBattle(t)
	ctx := context.Background()
	if err := g.DB.SaveChapterAutoRecord(ctx, db.SaveChapterAutoRecordParams{
		CommanderID: player.ID, Type: chapterAutoCampaign, ChapterID: dutyChapter, Seconds: 60,
	}); err != nil {
		t.Fatal(err)
	}
	before := lifecycleChapter(t, g, player.ID)
	oil := dutyOil(t, g, player)
	if err := g.handleStartChapterAuto(client, &protobuf.CS_13012{
		Type: proto.Uint32(chapterAutoCampaign), Id: proto.Uint32(dutyChapter), Num: proto.Uint32(1),
	}); err != nil {
		t.Fatal(err)
	}
	list, err := g.DB.ListChapterAutoBattles(ctx, player.ID)
	if err != nil || len(list) != 0 || !proto.Equal(before.info, lifecycleChapter(t, g, player.ID).info) || oil != dutyOil(t, g, player) {
		t.Fatalf("handover mutated state during an active sortie: %v, %v", list, err)
	}
}
