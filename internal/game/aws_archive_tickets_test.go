package game

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func wantArchiveTickets(t *testing.T, g *Game, id, want uint32) {
	t.Helper()
	info, err := reactChapter(t.Context(), g.DB.Queries, id, time.Now())
	must(t, err)
	if info.GetCount() != want {
		t.Fatalf("archive balance on login: %d, want %d", info.GetCount(), want)
	}
}

func TestArchiveTicketPrices(t *testing.T) {
	fullManualFixture(t)
	for _, tc := range []struct{ activity, series, want uint32 }{
		{pmArchive, 1001001, 1}, {pmArchive, 1001002, 2}, {pmArchive, 1001003, 3},
		{pmArchive2, 1002001, 1}, {pmArchive2, 1002002, 2}, {pmArchive2, 1002003, 3},
		{brActivity, 7003, 0},
	} {
		if price, err := rushTicketCost(tc.activity, tc.series); err != nil || price != tc.want {
			t.Fatalf("activity %d series %d: price %d, want %d, err %v", tc.activity, tc.series, price, tc.want, err)
		}
	}
	if _, err := rushTicketCost(pmArchive, 1002001); !refused(err) {
		t.Fatalf("foreign series: %v", err)
	}
}

func TestArchiveTicketManual(t *testing.T) {
	f := newBossRushFixture(t)
	g, client, id := f.g, f.client, f.player.ID
	const series = 1002003
	pmStart(t, g, client, pmArchive2)
	saveArchiveClears(t, g, id, pmArchive2, bossRushState{Multi: []uint32{1002002}})
	req := &protobuf.CS_11202{
		ActivityId: proto.Uint32(pmArchive2), Cmd: proto.Uint32(1), Arg1: proto.Uint32(series),
		ArgList: fleetRange(series*10, 3),
	}
	var groups []*protobuf.GROUPINFO_P11
	for i, fleet := range req.ArgList {
		groups = append(groups, &protobuf.GROUPINFO_P11{Id: proto.Uint32(fleet), ShipList: []uint32{f.surface[i]}})
	}
	must(t, g.handleEditActivityFleet(client, &protobuf.CS_11204{ActivityId: req.ActivityId, GroupList: groups}))
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: 2}))
	must(t, g.handleActivityOperation(client, req))
	if f.run(t) != nil {
		t.Fatal("started a three-ticket series with two tickets")
	}
	wantArchiveTickets(t, g, id, 2)
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: 3}))
	manualSQL(t, g, `CREATE TRIGGER reject_round BEFORE INSERT ON commander_boss_rush
		BEGIN SELECT RAISE(ABORT, 'round write'); END`)
	if err := g.handleActivityOperation(client, req); err == nil || refused(err) {
		t.Fatalf("expected round write failure: %v", err)
	}
	wantArchiveTickets(t, g, id, 3)
	manualSQL(t, g, "DROP TRIGGER reject_round")
	must(t, g.handleActivityOperation(client, req))
	if run := f.run(t); run == nil || !run.multi || run.series != series {
		t.Fatalf("multi-team start: %+v", run)
	}
	wantArchiveTickets(t, g, id, 0)
	first := brExpeditions(t, series)[0]
	f.begin(t, first, f.surface[0])
	before := f.stored(t)
	if f.run(t).PendingID == 0 {
		t.Fatal("missing paid battle start")
	}
	must(t, g.handleActivityOperation(client, req))
	if f.stored(t) != before {
		t.Fatal("an unaffordable replacement discarded the pending round")
	}
	f.finish(t, first, scoreC, f.surface[0])
	wantArchiveTickets(t, g, id, 0)
}

func TestArchiveTicketHandover(t *testing.T) {
	f := newBossRushFixture(t)
	g, id := f.g, f.player.ID
	const series = 1001002
	now := time.Now()
	pmStart(t, g, f.client, pmArchive)
	seedRushRecord(t, g, id, series, 100)
	setOil(t, g, id, 100)
	addAutoTicket(t, g, id, chapterTicketMain, now.Unix()+60, 2)
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: 6}))
	list, err := rushStart(g, id, series, 3, 2, now)
	must(t, err)
	if len(list) != 3 || list[0].GetTicketTime() == 0 || list[1].GetTicketTime() == 0 || list[2].GetTicketTime() != 0 {
		t.Fatalf("permit assignment: %v", list)
	}
	wantArchiveTickets(t, g, id, 2)
	if _, err := rushStart(g, id, series, 1, 0, now); !refused(err) {
		t.Fatalf("second handover: %v", err)
	}
	pmEnd(t, g, f.client, pmArchive, permanentStop)
	// The first sortie is complete at equality. The second permit expired,
	// but its two archive tickets are refundable after closing the archive.
	end := now.Add(100 * time.Second)
	reply := rushEnd(t, g, id, end)
	if reply.GetOil() != 30 || reply.GetSeconds() != 200 || reply.GetClassExp() != 175 || len(reply.GetChapterAutoTicketList()) != 0 {
		t.Fatalf("partial cancellation: %v", reply)
	}
	wantArchiveTickets(t, g, id, 4)
	must(t, g.handleEndChapterAuto(f.client, &protobuf.CS_13014{}))
	wantArchiveTickets(t, g, id, 4)
	pmStart(t, g, f.client, pmArchive)
	_, err = rushStart(g, id, series, 1, 0, end)
	must(t, err)
	wantArchiveTickets(t, g, id, 4)
	rushEnd(t, g, id, end)
	wantArchiveTickets(t, g, id, 4)
}

func TestArchiveTicketRollback(t *testing.T) {
	f := newBossRushFixture(t)
	g, client, id := f.g, f.client, f.player.ID
	const series = 1002003
	pmStart(t, g, client, pmArchive2)
	seedRushRecord(t, g, id, series, 600)
	expiry := time.Now().Add(time.Hour).Unix()
	addAutoTicket(t, g, id, chapterTicketMain, expiry, 2)
	setOil(t, g, id, 200)
	start := &protobuf.CS_13012{Type: proto.Uint32(chapterAutoRush), Id: proto.Uint32(series), Num: proto.Uint32(2), TicketNum: proto.Uint32(2)}
	end := &protobuf.CS_13014{Num: proto.Uint32(2)}
	check := func(tickets, oil, permits uint32, count int) {
		t.Helper()
		wantArchiveTickets(t, g, id, tickets)
		rows, err := g.DB.ListChapterAutoBattles(t.Context(), id)
		must(t, err)
		if len(rows) != count || f.oil(t) != oil || autoTickets(t, g, id)[[2]int64{chapterTicketMain, expiry}] != permits {
			t.Fatalf("rows=%v oil=%d permits=%v", rows, f.oil(t), autoTickets(t, g, id))
		}
	}
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: 5}))
	must(t, g.handleStartChapterAuto(client, start))
	check(5, 200, 2, 0)
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: 6}))
	manualSQL(t, g, `CREATE TRIGGER reject_second BEFORE INSERT ON chapter_auto_battles WHEN NEW.seq = 1
		BEGIN SELECT RAISE(ABORT, 'second sortie'); END`)
	if err := g.handleStartChapterAuto(client, start); err == nil || refused(err) {
		t.Fatalf("expected queue failure: %v", err)
	}
	check(6, 200, 2, 0)
	if state, ok := autoStateRow(t, g, id); ok && state.TimeUsed != 0 {
		t.Fatalf("time charged after failed start: %+v", state)
	}
	manualSQL(t, g, "DROP TRIGGER reject_second")
	must(t, g.handleStartChapterAuto(client, start))
	check(0, 50, 0, 2)
	before, _ := autoStateRow(t, g, id)
	manualSQL(t, g, `CREATE TRIGGER reject_end BEFORE DELETE ON chapter_auto_battles
		BEGIN SELECT RAISE(ABORT, 'cancel'); END`)
	if err := g.handleEndChapterAuto(client, end); err == nil || refused(err) {
		t.Fatalf("expected cancellation failure: %v", err)
	}
	check(0, 50, 0, 2)
	if after, _ := autoStateRow(t, g, id); after != before {
		t.Fatalf("time or stored oil changed: %+v -> %+v", before, after)
	}
	manualSQL(t, g, "DROP TRIGGER reject_end")
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: remasterTicketMax - 1}))
	must(t, g.handleEndChapterAuto(client, end))
	check(remasterTicketMax, 50, 2, 0)
}

func TestArchiveTicketLegacy(t *testing.T) {
	f := newBossRushFixture(t)
	g, id := f.g, f.player.ID
	now := time.Now()
	// The pre-upgrade queue has a permit timestamp but no paid amount.
	manualSQL(t, g, `INSERT INTO chapter_auto_battles
		(commander_id, seq, type, chapter_id, finish_at, ticket_expire_at, seconds)
		VALUES (?,0,4,1001003,?,?,60)`, id, now.Unix()+60, now.Unix()+600)
	reply := rushEnd(t, g, id, now)
	if len(reply.GetChapterAutoTicketList()) != 1 || reply.GetOil() != 75 {
		t.Fatalf("old permit refund: %v", reply)
	}
	wantArchiveTickets(t, g, id, 0)
}
