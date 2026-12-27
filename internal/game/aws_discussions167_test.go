package game

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 167: ship discussions (fetch, post, review, like, report).
type disc167 struct {
	g     *Game
	c     *connection.Client
	group uint32
}

func disc167Fixture(t *testing.T) *disc167 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	f := &disc167{g: g, c: &connection.Client{CommanderID: player.ID}, group: shipGroup(player.StarterShip)}
	manualSQL(t, g, `INSERT INTO commander_ship_groups (commander_id, group_id, intimacy_max, lv_max, marry_flag, heart_flag, star, trans) VALUES (?, ?, 0, 0, 0, 0, 0, 0)`, player.ID, f.group)
	return f
}

func (f *disc167) info(t *testing.T, group uint32) *protobuf.SHIP_DISCUSS_INFO {
	t.Helper()
	info, err := shipDiscussion(t.Context(), f.g.DB.Queries, f.c.CommanderID, group)
	must(t, err)
	return info
}

func TestDisc167PostFetch(t *testing.T) {
	f := disc167Fixture(t)
	must(t, f.g.handleFetchDiscussion(f.c, &protobuf.CS_17101{ShipGroupId: proto.Uint32(f.group)}))
	post := func(group uint32, text string) {
		t.Helper()
		must(t, f.g.handlePostDiscussion(f.c, &protobuf.CS_17103{
			ShipGroupId: proto.Uint32(group), Context: proto.String(text),
		}))
	}
	post(f.group, "   ")
	post(f.group, strings.Repeat("x", maxDiscussionLength+1))
	post(999999, "hello")
	if got := f.info(t, f.group).GetDiscussCount(); got != 0 {
		t.Fatalf("refused posts stored, count %d", got)
	}
	post(f.group, strings.Repeat("好", maxDiscussionLength))
	info := f.info(t, f.group)
	if info.GetDiscussCount() != 1 || info.GetDailyDiscussCount() != 1 {
		t.Fatalf("after post %+v", info)
	}
	if len(info.GetDiscussList()) != 1 || info.GetDiscussList()[0].GetContext() != strings.Repeat("好", maxDiscussionLength) {
		t.Fatalf("discuss list %+v", info.GetDiscussList())
	}
	post(f.group, "second today")
	if got := f.info(t, f.group).GetDiscussCount(); got != 1 {
		t.Fatalf("daily limit not enforced, count %d", got)
	}
	daily, err := dailyDiscussions(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if daily != 1 {
		t.Fatalf("daily discussions %d", daily)
	}
}

func TestDisc167ReviewLike(t *testing.T) {
	f := disc167Fixture(t)
	must(t, f.g.handlePostDiscussion(f.c, &protobuf.CS_17103{
		ShipGroupId: proto.Uint32(f.group), Context: proto.String("nice ship"),
	}))
	info := f.info(t, f.group)
	if len(info.GetDiscussList()) != 1 {
		t.Fatalf("discuss list %+v", info.GetDiscussList())
	}
	id := info.GetDiscussList()[0].GetId()
	review := func(group, id, goodOrBad uint32) {
		t.Helper()
		must(t, f.g.handleReviewDiscussion(f.c, &protobuf.CS_17105{
			ShipGroupId: proto.Uint32(group), DiscussId: proto.Uint32(id), GoodOrBad: proto.Uint32(goodOrBad),
		}))
	}
	review(f.group, id, discussionBad)
	review(999999, id, discussionGood)
	review(f.group, 999999, discussionGood)
	if got := f.info(t, f.group).GetDiscussList()[0].GetGoodCount(); got != 0 {
		t.Fatalf("refused reviews counted, good %d", got)
	}
	review(f.group, id, discussionGood)
	if got := f.info(t, f.group).GetDiscussList()[0].GetGoodCount(); got != 1 {
		t.Fatalf("good count %d", got)
	}
	review(f.group, id, discussionGood)
	if got := f.info(t, f.group).GetDiscussList()[0].GetGoodCount(); got != 1 {
		t.Fatalf("duplicate review counted, good %d", got)
	}
	like := func(group uint32) {
		t.Helper()
		must(t, f.g.handleLikeShip(f.c, &protobuf.CS_17107{ShipGroupId: proto.Uint32(group)}))
	}
	like(999999)
	if got := f.info(t, f.group).GetHeartCount(); got != 0 {
		t.Fatalf("refused like counted, hearts %d", got)
	}
	like(f.group)
	if got := f.info(t, f.group).GetHeartCount(); got != 1 {
		t.Fatalf("heart count %d", got)
	}
	like(f.group)
	if got := f.info(t, f.group).GetHeartCount(); got != 1 {
		t.Fatalf("duplicate like counted, hearts %d", got)
	}
}

func TestDisc167Report(t *testing.T) {
	f := disc167Fixture(t)
	must(t, f.g.handlePostDiscussion(f.c, &protobuf.CS_17103{
		ShipGroupId: proto.Uint32(f.group), Context: proto.String("report me"),
	}))
	id := f.info(t, f.group).GetDiscussList()[0].GetId()
	report := func(group, id uint32, reason string) {
		t.Helper()
		must(t, f.g.handleReportDiscussion(f.c, &protobuf.CS_17109{
			ShipGroupId: proto.Uint32(group), DiscussId: proto.Uint32(id), Reason: proto.String(reason),
		}))
	}
	// Below the report level limit nothing is stored; the observable check
	// is that raising the level afterwards still accepts a fresh report.
	reports := func() int64 {
		t.Helper()
		exported, err := f.g.DB.AdminExportShipDiscussionReports(t.Context(), f.c.CommanderID)
		must(t, err)
		return int64(strings.Count(exported, "report_type_1"))
	}
	manualSQL(t, f.g, `UPDATE commanders SET level = 1 WHERE id = ?`, f.c.CommanderID)
	report(f.group, id, "report_type_1")
	if reports() != 0 {
		t.Fatal("report below level limit stored")
	}
	manualSQL(t, f.g, `UPDATE commanders SET level = ? WHERE id = ?`, reportLevelLimit, f.c.CommanderID)
	report(f.group, id, "   ")
	report(f.group, id, strings.Repeat("x", maxReportLength+1))
	report(999999, id, "report_type_1")
	report(f.group, 999999, "report_type_1")
	if reports() != 0 {
		t.Fatal("refused report stored")
	}
	report(f.group, id, "report_type_1")
	if reports() != 1 {
		t.Fatalf("reports %d", reports())
	}
	report(f.group, id, strings.Repeat("x", maxReportLength))
	exported, err := f.g.DB.AdminExportShipDiscussionReports(t.Context(), f.c.CommanderID)
	must(t, err)
	if !strings.Contains(exported, strings.Repeat("x", maxReportLength)) {
		t.Fatal("max-length report not stored")
	}
}
