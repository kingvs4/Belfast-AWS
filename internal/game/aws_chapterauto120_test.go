package game

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 120 (2026-12-12): the handover's requests through their handlers,
// which 补丁 92 only reached through tx.startChapterAuto / endChapterAuto:
// CS_13016 (more time, the whole logic in the handler), and the boss rush
// handover's CS_13012 / CS_13014. The replies stay in the client's unexported
// buffers; what is checked is what is stored, a refusal rolling everything
// back. The stored rows are read raw (no day reset), so a run across
// midnight changes nothing but the day-reset step, which then skips.

// autoTickets are the commander's stored permits by (type, expiry).
func autoTickets(t *testing.T, g *Game, commander uint32) map[[2]int64]uint32 {
	t.Helper()
	rows, err := g.DB.ListChapterAutoTickets(context.Background(), commander)
	must(t, err)
	out := map[[2]int64]uint32{}
	for _, row := range rows {
		out[[2]int64{int64(row.Type), row.ExpireAt}] = row.Count
	}
	return out
}

func addAutoTicket(t *testing.T, g *Game, commander, kind uint32, expire int64, count uint32) {
	t.Helper()
	must(t, g.DB.AddChapterAutoTickets(context.Background(), db.AddChapterAutoTicketsParams{CommanderID: commander, Type: kind, ExpireAt: expire, Count: count}))
}

// autoStateRow is the stored handover state as is, false without one.
func autoStateRow(t *testing.T, g *Game, commander uint32) (db.ChapterAutoState, bool) {
	t.Helper()
	row, err := g.DB.GetChapterAutoState(context.Background(), commander)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

func setOil(t *testing.T, g *Game, commander, amount uint32) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_resources (commander_id, resource_id, amount) VALUES (?, ?, ?) ON CONFLICT (commander_id, resource_id) DO UPDATE SET amount = excluded.amount", commander, ResourceOil, amount)
}

func TestChapterAutoAddTimeHandler(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	if chapterAutoTimeLimit != 28800 || chapterAutoTicketSeconds[chapterTicketMain] != 3600 || chapterAutoTicketSeconds[chapterTicketTime] != 3600 {
		t.Fatalf("gameset: limit %d, seconds %v", chapterAutoTimeLimit, chapterAutoTicketSeconds)
	}
	add := func(main, extra uint32) {
		t.Helper()
		must(t, g.handleAddChapterAutoTime(client, &protobuf.CS_13016{TicketNum_1: proto.Uint32(main), TicketNum_3: proto.Uint32(extra)}))
	}
	now := time.Now().Unix()
	soon, later := [2]int64{chapterTicketMain, now + 3600}, [2]int64{chapterTicketMain, now + 7200}
	timeTicket, expired := [2]int64{chapterTicketTime, now + 7200}, [2]int64{chapterTicketMain, now - 10}
	addAutoTicket(t, g, id, chapterTicketMain, soon[1], 1)
	addAutoTicket(t, g, id, chapterTicketMain, later[1], 1)
	addAutoTicket(t, g, id, chapterTicketTime, timeTicket[1], 1)
	addAutoTicket(t, g, id, chapterTicketMain, expired[1], 5)
	all := map[[2]int64]uint32{soon: 1, later: 1, timeTicket: 1, expired: 5}
	unchanged := func(step string) {
		t.Helper()
		got := autoTickets(t, g, id)
		if len(got) != len(all) {
			t.Fatalf("%s: permits %v, want %v", step, got, all)
		}
		for key, n := range all {
			if got[key] != n {
				t.Fatalf("%s: permits %v, want %v", step, got, all)
			}
		}
		// before the first time added no state is stored: a refusal rolls
		// back the state it would have saved too
		if row, ok := autoStateRow(t, g, id); ok {
			t.Fatalf("%s: a state was stored: %+v", step, row)
		}
	}

	// refused: nothing asked; 3 campaign permits of 2 (the expired ones don't
	// count); the campaign one taken, then 2 time permits of 1: rolled back
	add(0, 0)
	unchanged("nothing asked")
	add(3, 0)
	unchanged("3 campaign permits")
	add(1, 2)
	unchanged("2 time permits")

	// one of each: two hours, the soonest campaign permit taken, the expired
	// ones dropped
	add(1, 1)
	got := autoTickets(t, g, id)
	if len(got) != 1 || got[later] != 1 {
		t.Fatalf("after one of each: permits %v, want only %v", got, later)
	}
	row, ok := autoStateRow(t, g, id)
	if !ok || row.ExtraTime != 7200 {
		t.Fatalf("after one of each: state %v %+v, want extra 7200", ok, row)
	}

	// the day the state was stored is over: the time added starts again from 0
	manualSQL(t, g, "UPDATE chapter_auto_states SET day = day - 86400, time_used = 500 WHERE commander_id = ?", id)
	add(1, 0)
	row, _ = autoStateRow(t, g, id)
	if today := startOfDay(time.Now()).Unix(); row.Day != today {
		t.Skipf("the day changed during the test (%d, today %d)", row.Day, today)
	}
	if row.ExtraTime != 3600 || row.TimeUsed != 0 {
		t.Fatalf("a new day: extra %d used %d, want 3600 0", row.ExtraTime, row.TimeUsed)
	}
	if got := autoTickets(t, g, id); len(got) != 0 {
		t.Fatalf("permits left %v", got)
	}
}

func TestRushAutoHandlers(t *testing.T) {
	f := newBossRushFixture(t)
	g, id, client := f.g, f.player.ID, f.client
	const series = 7001
	oil := rushAutoConfigs[series].OilLimit
	if oil != 8 {
		t.Fatalf("series %d oil_limit %d, want 8", series, oil)
	}
	seedRushRecord(t, g, id, series, 100)
	start := func(num, tickets uint32) {
		t.Helper()
		must(t, g.handleStartChapterAuto(client, &protobuf.CS_13012{Type: proto.Uint32(chapterAutoRush), Id: proto.Uint32(series), Num: proto.Uint32(num), TicketNum: proto.Uint32(tickets)}))
	}
	end := func() {
		t.Helper()
		must(t, g.handleEndChapterAuto(client, &protobuf.CS_13014{Num: proto.Uint32(0)}))
	}
	battles := func() []db.ChapterAutoBattle {
		t.Helper()
		rows, err := g.DB.ListChapterAutoBattles(context.Background(), id)
		must(t, err)
		return rows
	}
	none := func(step string) {
		t.Helper()
		if rows := battles(); len(rows) != 0 {
			t.Fatalf("%s: %d sorties", step, len(rows))
		}
		if row, ok := autoStateRow(t, g, id); ok && (row.TimeUsed != 0 || row.Oil != 0) {
			t.Fatalf("%s: state %+v", step, row)
		}
	}

	// nothing to end; more permits than sorties; a permit not owned
	end()
	none("an end without a handover")
	start(1, 2)
	none("more permits than sorties")
	start(1, 1)
	none("a permit not owned")

	// a permit, but no oil for it: the permit taken first, rolled back
	expire := time.Now().Unix() + 3600
	permit := [2]int64{chapterTicketMain, expire}
	addAutoTicket(t, g, id, chapterTicketMain, expire, 1)
	setOil(t, g, id, 0)
	start(1, 1)
	none("no oil")
	if got := autoTickets(t, g, id); got[permit] != 1 {
		t.Fatalf("no oil: permits %v, the permit lost", got)
	}

	// two sorties, one on the permit: 8 oil, 200 s
	setOil(t, g, id, 100)
	start(2, 1)
	if rows := battles(); len(rows) != 2 || rows[0].Type != chapterAutoRush || rows[0].ChapterID != series || rows[0].TicketExpireAt != expire || rows[1].TicketExpireAt != 0 {
		t.Fatalf("started: sorties %+v", rows)
	}
	if got := voteResource(t, g, id, ResourceOil); got != 100-oil {
		t.Fatalf("started: oil %d, want %d", got, 100-oil)
	}
	if got := autoTickets(t, g, id); len(got) != 0 {
		t.Fatalf("started: permits %v", got)
	}
	if row, _ := autoStateRow(t, g, id); row.TimeUsed != 200 {
		t.Fatalf("started: time used %d, want 200", row.TimeUsed)
	}
	// running: another start refused
	start(1, 0)
	if rows := battles(); len(rows) != 2 {
		t.Fatalf("a second start: %d sorties", len(rows))
	}

	// ended at once: the sorties gone, the permit back, its oil stored, the
	// time given back
	end()
	if rows := battles(); len(rows) != 0 {
		t.Fatalf("ended: %d sorties", len(rows))
	}
	if got := autoTickets(t, g, id); len(got) != 1 || got[permit] != 1 {
		t.Fatalf("ended: permits %v, want %v back", got, permit)
	}
	if row, _ := autoStateRow(t, g, id); row.Oil != oil || row.TimeUsed != 0 {
		t.Fatalf("ended: state %+v, want oil %d time 0", row, oil)
	}
	// nothing left to end
	end()
	if row, _ := autoStateRow(t, g, id); row.Oil != oil {
		t.Fatalf("a second end: state %+v", row)
	}
}
