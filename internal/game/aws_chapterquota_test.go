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
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func TestChapterQuotaRules(t *testing.T) {
	fullManualFixture(t)
	var hard, limited int
	for id, chapter := range chapterTemplates {
		elite := mapChapters[chapter.mapID].kind == mapTypeElite
		if elite {
			hard++
		}
		if chapter.dailyLimit > 0 {
			limited++
			if chapter.dailyLimit != 1 || elite {
				t.Fatalf("unexpected daily rule %d", id)
			}
		}
		if _, auto := chapterAutoConfigs[id]; auto && (elite || chapter.dailyLimit > 0) {
			t.Fatalf("handover needs quota review for %d", id)
		}
	}
	if hard != 56 || limited != 44 || eliteQuota != 3 || dailyLevels[chapterDayID] != nil {
		t.Fatalf("CN rules: hard=%d limited=%d quota=%d", hard, limited, eliteQuota)
	}
}

func TestChapterQuotaLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, player, _ := fullManualFixture(t)
		ctx, id := t.Context(), player.ID
		const hard, sp = 10101, 1450041
		midnight := time.Date(2026, 12, 31, 0, 0, 0, 0, gamedata.Zone())
		time.Sleep(time.Until(midnight.Add(-time.Second)))
		ship := addManualFixtureShip(t, g, id, 30)
		fleet := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: []*protobuf.TEAM_INFO{
			{Id: proto.Uint32(1), ShipList: []uint32{ship.ID}},
		}}
		gr130Set(t, g, id, ResourceOil, 1000)
		manualSQL(t, g, `INSERT INTO chapter_progress(commander_id,chapter_id,defeat_count,today_defeat_count)
			VALUES(?,?,9,9)`, id, sp)
		start := func(chapter uint32, allowed, won bool) {
			t.Helper()
			oil := resourceAmount(t, g, id, ResourceOil)
			client := &connection.Client{CommanderID: id}
			must(t, g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}))
			session, err := loadChapter(ctx, g.DB.Queries, id)
			must(t, err)
			if (session != nil) != allowed {
				t.Fatalf("chapter %d at %v, expected allowed=%v", chapter, time.Now(), allowed)
			}
			if !allowed {
				if resourceAmount(t, g, id, ResourceOil) != oil {
					t.Fatal("refused sortie spent oil")
				}
				return
			}
			if won {
				setCell(session.info.CellList[0], attachBoss, session.template.bosses[0], cellFlagDisabled)
				must(t, session.save(ctx, g.DB.Queries, id))
			}
		}
		retreat := func() *protobuf.SC_13201 {
			t.Helper()
			client := &connection.Client{CommanderID: id}
			must(t, g.handleChapterOp(client, &protobuf.CS_13103{Act: proto.Uint32(opRetreat)}))
			reader := bytes.NewReader(reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes())
			for reader.Len() > 0 {
				frame, err := protocol.ReadFrame(reader)
				must(t, err)
				if protocol.ParseHeader(frame).ID == 13201 {
					msg := new(protobuf.SC_13201)
					must(t, proto.Unmarshal(frame[protocol.HeaderSize:], msg))
					return msg
				}
			}
			return nil
		}
		check := func(elite, count uint32) {
			t.Helper()
			msg, err := dailyLevelState(ctx, g.DB.Queries, id, time.Now())
			must(t, err)
			if msg.GetEliteExpeditionCount() != elite || len(msg.GetCountList()) != 0 || len(msg.GetChapterCountList()) != int(count) {
				t.Fatalf("SC_13201: %v, want elite %d, sp %d", msg, elite, count)
			}
			if count == 1 && (msg.ChapterCountList[0].GetId() != sp || msg.ChapterCountList[0].GetCount() != 1) {
				t.Fatal(msg)
			}
			chapters, err := chapterList(ctx, g.DB.Queries, id, []db.Ship{ship})
			must(t, err)
			for _, row := range chapters.GetChapterList() {
				if row.GetId() == sp && (row.GetTodayDefeatCount() != count || row.GetDefeatCount() < 9) {
					t.Fatalf("SC_13001: %v", row)
				}
			}
		}
		check(0, 0)
		start(sp, true, true)
		time.Sleep(time.Second)
		retreat()
		check(0, 1)
		start(sp, false, false)
		start(hard, true, false)
		retreat()
		check(0, 1)
		start(hard, true, true)
		manualSQL(t, g, `CREATE TRIGGER quota_failure BEFORE UPDATE ON chapter_progress
			WHEN NEW.chapter_id=10101 BEGIN SELECT RAISE(ABORT,'progress interrupted'); END`)
		// Seed a row so the progress upsert takes the UPDATE branch.
		manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id) VALUES(?,?)", id, hard)
		err := g.handleChapterOp(&connection.Client{CommanderID: id}, &protobuf.CS_13103{Act: proto.Uint32(opRetreat)})
		if err == nil || !strings.Contains(err.Error(), "progress interrupted") {
			t.Fatalf("post-quota failure: %v", err)
		}
		manualSQL(t, g, "DROP TRIGGER quota_failure")
		check(0, 1)
		for n := uint32(1); n <= 3; n++ {
			if n > 1 {
				start(hard, true, true)
			}
			refresh := retreat()
			if refresh.GetEliteExpeditionCount() != n || len(refresh.GetChapterCountList()) != 0 {
				t.Fatalf("Hard refresh %d: %v", n, refresh)
			}
			retreat() // A duplicate cannot consume another win.
			check(n, 1)
		}
		start(hard, false, false)
		start(10102, false, false)
		start(101, true, false)
		retreat()
		time.Sleep(24 * time.Hour)
		check(0, 0)
		start(hard, true, true)
		time.Sleep(24 * time.Hour)
		retreat()
		check(0, 0)
		start(sp, true, false)
		retreat()
		check(0, 0)
	})
}
