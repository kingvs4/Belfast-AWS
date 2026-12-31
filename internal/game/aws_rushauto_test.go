package game

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 92: the boss rush handover (ChapterAutoProxy.TYPE.RUSH, chapterautorush.go).

func rushRecords(t *testing.T, g *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := g.DB.Queries.ListChapterAutoRecords(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]uint32{}
	for _, row := range rows {
		if row.Type == chapterAutoRush {
			out[row.ChapterID] = row.Seconds
		}
	}
	return out
}

func seedRushRecord(t *testing.T, g *Game, commander, series, seconds uint32) {
	t.Helper()
	err := g.DB.Queries.SaveChapterAutoRecord(context.Background(), db.SaveChapterAutoRecordParams{
		CommanderID: commander, Type: chapterAutoRush, ChapterID: series, Seconds: seconds,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func rushStart(g *Game, commander, series, num, tickets uint32, now time.Time) ([]*protobuf.CHAPTER_AUTO_BATTLE, error) {
	var list []*protobuf.CHAPTER_AUTO_BATTLE
	_, _, err := g.commit(context.Background(), commander, func(tx *Tx) (err error) {
		req := &protobuf.CS_13012{Type: proto.Uint32(chapterAutoRush), Id: proto.Uint32(series), Num: proto.Uint32(num), TicketNum: proto.Uint32(tickets)}
		list, err = tx.startChapterAuto(req, now)
		return err
	})
	return list, err
}

func rushEnd(t *testing.T, g *Game, commander uint32, now time.Time) *protobuf.SC_13015 {
	t.Helper()
	var reply *protobuf.SC_13015
	if _, _, err := g.commit(context.Background(), commander, func(tx *Tx) (err error) {
		reply, err = tx.endChapterAuto(now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestRushAutoTableIsLoaded(t *testing.T) {
	fullManualFixture(t)
	if len(rushAutoConfigs) != 9 {
		t.Fatalf("%d activity_series_enemy_auto rows, want 9", len(rushAutoConfigs))
	}
	for series, want := range map[uint32]rushAutoConfig{
		7001:    {ClassExp: 50, LinkID: 51402, OilLimit: 8, TimeRate: 1},
		7003:    {ClassExp: 450, LinkID: 51402, OilLimit: 75, TimeRate: 1},
		1002002: {ClassExp: 175, LinkID: 50522, OilLimit: 30, TimeRate: 1},
	} {
		if got := rushAutoConfigs[series]; got != want {
			t.Errorf("series %d: %+v, want %+v", series, got, want)
		}
	}
	if got := rushAutoFixTime(7001, 123); got != 123 {
		t.Errorf("fix time of 123s: %d (time_rate 1, time_correction 0)", got)
	}
	if got := rushAutoFixTime(7004, 77); got != 77 {
		t.Errorf("a series without a row takes its record: %d", got)
	}
}

func TestRushAutoRecordIsSetByAWonRoundOnly(t *testing.T) {
	f := newBossRushFixture(t)
	e := brExpeditions(t, 7001)
	f.save(t, map[uint32][]uint32{70010: {f.surface[0]}})
	// a lost round records nothing
	f.start(t, 7001, []uint32{70010}, nil)
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreC, f.surface[0])
	f.claim(t)
	if got := rushRecords(t, f.g, f.player.ID); len(got) != 0 {
		t.Fatalf("a lost round recorded %v", got)
	}
	// a won one records the seconds since cmd 1
	f.start(t, 7001, []uint32{70010}, nil)
	manualSQL(t, f.g, "UPDATE commander_boss_rush SET started_at=? WHERE commander_id=?", time.Now().Unix()-90, f.player.ID)
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0])
	f.claim(t)
	if got := rushRecords(t, f.g, f.player.ID)[7001]; got < 90 || got > 120 {
		t.Fatalf("record %ds after a 90s round", got)
	}
	// a slower round keeps the record
	f.start(t, 7001, []uint32{70010}, nil)
	manualSQL(t, f.g, "UPDATE commander_boss_rush SET started_at=? WHERE commander_id=?", time.Now().Unix()-600, f.player.ID)
	f.begin(t, e[0], f.surface[0])
	f.finish(t, e[0], scoreS, f.surface[0])
	f.claim(t)
	if got := rushRecords(t, f.g, f.player.ID)[7001]; got > 120 {
		t.Fatalf("a slower round replaced the record: %ds", got)
	}
}

func TestRushAutoRecordIsTheClaimNumber(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	now := time.Now()
	for _, c := range []struct {
		name string
		run  bossRushRun
		want []uint32
	}{
		{"won", bossRushRun{series: 7002, won: true, startedAt: now.Add(-120 * time.Second)}, []uint32{120}},
		{"lost", bossRushRun{series: 7002, startedAt: now.Add(-120 * time.Second)}, nil},
		{"E.X", bossRushRun{series: 7002, won: true, ex: true, startedAt: now.Add(-120 * time.Second)}, nil},
		{"no handover row", bossRushRun{series: 7004, won: true, startedAt: now.Add(-120 * time.Second)}, nil},
	} {
		var got []uint32
		if _, _, err := g.commit(context.Background(), p.ID, func(tx *Tx) (err error) {
			got, err = tx.recordRushAuto(&c.run, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(c.want) || (len(got) == 1 && got[0] != c.want[0]) {
			t.Errorf("%s: number %v, want %v", c.name, got, c.want)
		}
	}
	if got := rushRecords(t, g, p.ID); len(got) != 1 || got[7002] != 120 {
		t.Fatalf("records %v, want only 7002: 120", got)
	}
}

func TestRushAutoStartsAndEnds(t *testing.T) {
	f := newBossRushFixture(t)
	g, id := f.g, f.player.ID
	// 补丁 99: noon of the server day, so now+150s/+200s never crosses
	// midnight, where chapterAutoState starts the day's time used again
	// from 0 (it failed once when the run started at 23:59:51).
	now := startOfDay(time.Now()).Add(12 * time.Hour)
	seedRushRecord(t, g, id, 7001, 100)
	if err := g.DB.Queries.AddChapterAutoTickets(context.Background(), db.AddChapterAutoTicketsParams{
		CommanderID: id, Type: chapterTicketMain, ExpireAt: now.Unix() + 3600, Count: 1,
	}); err != nil {
		t.Fatal(err)
	}
	list, err := rushStart(g, id, 7001, 2, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].GetType() != chapterAutoRush || list[0].GetId() != 7001 || list[0].GetSeconds() != 100 || list[1].GetSeconds() != 100 {
		t.Fatalf("sorties %v", list)
	}
	if _, err := rushStart(g, id, 7001, 1, 0, now); !refused(err) {
		t.Fatalf("a second handover while one runs: %v", err)
	}
	state, err := chapterAutoState(context.Background(), g.DB.Queries, id, now)
	if err != nil || state.TimeUsed != 200 {
		t.Fatalf("time used %d after two 100s sorties (%v)", state.TimeUsed, err)
	}
	// ended after the first sortie: it gives 50; the second, on the permit,
	// gives back its seconds, the permit and its 8 oil
	reply := rushEnd(t, g, id, now.Add(150*time.Second))
	if reply.GetClassExp() != 50 || reply.GetSeconds() != 100 || reply.GetOil() != 0 || len(reply.GetChapterAutoTicketList()) != 0 {
		t.Fatalf("ended after one sortie: %v", reply)
	}
	state, _ = chapterAutoState(context.Background(), g.DB.Queries, id, now)
	if state.TimeUsed != 100 {
		t.Fatalf("time used %d after the refund, want 100", state.TimeUsed)
	}
	// the permit went to the first sortie (soonest first): the second has none.
	// Now a permit sortie ended before it finishes
	if err := g.DB.Queries.AddChapterAutoTickets(context.Background(), db.AddChapterAutoTicketsParams{
		CommanderID: id, Type: chapterTicketMain, ExpireAt: now.Unix() + 3600, Count: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rushStart(g, id, 7001, 1, 1, now); err != nil {
		t.Fatal(err)
	}
	reply = rushEnd(t, g, id, now.Add(10*time.Second))
	if reply.GetClassExp() != 0 || reply.GetSeconds() != 100 || reply.GetOil() != 8 || len(reply.GetChapterAutoTicketList()) != 1 || reply.GetChapterAutoTicketList()[0].GetNum() != 1 {
		t.Fatalf("a permit sortie ended early: %v", reply)
	}
	state, _ = chapterAutoState(context.Background(), g.DB.Queries, id, now)
	if state.Oil != 8 {
		t.Fatalf("stored oil %d, want the permit's 8", state.Oil)
	}
	// the stored oil pays the next permit first
	if _, err := rushStart(g, id, 7001, 1, 1, now); err != nil {
		t.Fatal(err)
	}
	state, _ = chapterAutoState(context.Background(), g.DB.Queries, id, now)
	if state.Oil != 0 {
		t.Fatalf("stored oil %d after a permit sortie, want 0", state.Oil)
	}
	reply = rushEnd(t, g, id, now.Add(200*time.Second))
	if reply.GetClassExp() != 50 || reply.GetSeconds() != 0 || len(reply.GetDropList()) != 0 {
		t.Fatalf("a finished permit sortie: %v", reply)
	}
}

func TestRushAutoRefusals(t *testing.T) {
	f := newBossRushFixture(t)
	g, id := f.g, f.player.ID
	now := time.Now()
	if _, err := rushStart(g, id, 7001, 1, 0, now); !refused(err) {
		t.Fatalf("without a record: %v", err)
	}
	seedRushRecord(t, g, id, 7001, 100)
	seedRushRecord(t, g, id, 7004, 100)
	seedRushRecord(t, g, id, 1001001, 100)
	for name, c := range map[string]struct{ series, num, tickets uint32 }{
		"no handover row":             {7004, 1, 0},
		"no sortie":                   {7001, 0, 0},
		"more permits than sorties":   {7001, 1, 2},
		"a permit not owned":          {7001, 1, 1},
		"its activity is not running": {1001001, 1, 0},
	} {
		if _, err := rushStart(g, id, c.series, c.num, c.tickets, now); !refused(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if list, err := rushStart(g, id, 7001, 1, 0, now); err != nil || len(list) != 1 {
		t.Fatalf("the valid start after the refusals: %v %v", list, err)
	}
	// a campaign stage of the same id is not this handover
	if _, _, err := g.commit(context.Background(), id, func(tx *Tx) error {
		_, err := tx.startChapterAuto(&protobuf.CS_13012{Type: proto.Uint32(chapterAutoCampaign), Id: proto.Uint32(7001), Num: proto.Uint32(1)}, now)
		return err
	}); !refused(err) {
		t.Fatalf("a campaign start of 7001: %v", err)
	}
}
