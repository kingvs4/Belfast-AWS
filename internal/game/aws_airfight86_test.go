package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 86 (2026-12-11): ACTIVITY_TYPE_AIRFIGHT_BATTLE (75), activity 5636. A
// won fight sends cmd 1 arg1 = the level, a full level cmd 2 arg1 = the level
// (config_client.awards[level] given); the lists come back as
// date1_key_value_list 1 (progress) and 2 (claimed).

const airFightActivity86 = uint32(5636)

func TestAirFightIsServed(t *testing.T) {
	fullManualFixture(t)
	af, ok := airFightOf(activityConfigs[airFightActivity86])
	if !ok || af.max != 10 || af.perDay != 2 || af.perLevel != 2 || af.levels() != 5 {
		t.Fatalf("config %+v %v", af, ok)
	}
	if len(af.awards) != 5 || af.awards[0][0] != dropTypeFurniture || af.awards[0][1] != 30 || af.awards[4][1] != 20 {
		t.Fatalf("awards %v", af.awards)
	}
	if _, ok := airFightOf(activityConfigs[cpActivity]); ok {
		t.Fatal("another type read as an air fight")
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	if got := newActivityStateAt(activityConfigs[airFightActivity86], start).Data1; got != uint32(start.Unix()) {
		t.Fatalf("data1 %d", got)
	}
	d1 := uint32(start.Unix())
	for _, c := range []struct {
		data1 uint32
		now   time.Time
		want  uint32
	}{
		{0, start, 10},                           // no start: the client's day count is huge
		{d1, start.Add(8 * time.Hour), 2},        // day 1
		{d1, start.Add(48 * time.Hour), 6},       // day 3
		{d1, start.Add(20 * 24 * time.Hour), 10}, // capped at max
		{d1, start.Add(-48 * time.Hour), 0},      // before the start
	} {
		if got := airFightCap(af, c.data1, c.now); got != c.want {
			t.Fatalf("cap(%d, %v) = %d, want %d", c.data1, c.now, got, c.want)
		}
	}
}

func airFightLists86(t *testing.T, info *protobuf.ACTIVITYINFO) (map[uint32]uint32, map[uint32]uint32) {
	t.Helper()
	lists := map[uint32]map[uint32]uint32{}
	for _, list := range info.GetDate1KeyValueList() {
		lists[list.GetKey()] = map[uint32]uint32{}
		for _, kv := range list.GetValueList() {
			lists[list.GetKey()][kv.GetKey()] = kv.GetValue()
		}
	}
	return lists[1], lists[2]
}

func TestAirFightCountsAndClaims(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	// closed: the operation is not stored
	if err := game.handleActivityOperation(client, ops(airFightActivity86, 1, 1, 0)); err != nil {
		t.Fatal(err)
	}
	open := openForTest(t, airFightActivity86)
	start := time.Now()
	open.Time.Start = start
	activityConfigs[airFightActivity86] = open
	if progress, claimed := airFightLists86(t, activityPTInfo(t, game, player, airFightActivity86)); len(progress) != 5 || progress[1] != 0 || len(claimed) != 0 {
		t.Fatalf("stored while closed: %v %v", progress, claimed)
	}
	day1, day4 := start, start.Add(72*time.Hour)
	apply := func(cmd, arg1 uint32, now time.Time) ([]*protobuf.DROPINFO, error) {
		t.Helper()
		drops, err := game.airFightApply(client, open, ops(airFightActivity86, cmd, arg1, 0), now)
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return drops, err
	}
	mustRefuse := func(cmd, arg1 uint32, now time.Time, why string) {
		t.Helper()
		if _, err := apply(cmd, arg1, now); !refused(err) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	mustRefuse(1, 0, day1, "level 0")
	mustRefuse(1, 6, day1, "level 6")
	mustRefuse(3, 1, day1, "cmd 3")
	mustRefuse(2, 1, day1, "claim an empty level")
	// through the dispatch (now = day 1)
	if err := game.handleActivityOperation(client, ops(airFightActivity86, 1, 1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(1, 2, day1); err != nil {
		t.Fatalf("level 2: %v", err)
	}
	mustRefuse(1, 3, day1, "third fight on day 1")
	if _, err := apply(1, 1, day4); err != nil {
		t.Fatalf("level 1 on day 4: %v", err)
	}
	mustRefuse(1, 1, day4, "level 1 full")
	mustRefuse(2, 2, day4, "claim level 2 at 1/2")
	drops, err := apply(2, 1, day4)
	if err != nil || len(drops) != 1 || drops[0].GetType() != dropTypeFurniture || drops[0].GetId() != 30 || drops[0].GetNumber() != 1 {
		t.Fatalf("claim level 1: %v %v", drops, err)
	}
	furniture, err := game.DB.ListFurniture(ctx, player.ID)
	if got := countOf(t, furniture, err, 30, func(r db.ListFurnitureRow) (uint32, uint32) { return r.FurnitureID, r.Count }); got != 1 {
		t.Fatalf("furniture 30: %d", got)
	}
	mustRefuse(2, 1, day4, "claim level 1 again")
	mustRefuse(1, 1, day4, "fight a claimed level")
	info := activityPTInfo(t, game, player, airFightActivity86)
	progress, claimed := airFightLists86(t, info)
	if progress[1] != 2 || progress[2] != 1 || progress[3] != 0 || len(progress) != 5 || len(claimed) != 1 || claimed[1] != 1 || info.StrData1 != nil {
		t.Fatalf("progress %v claimed %v str %v", progress, claimed, info.StrData1)
	}
	if info.GetData1() != uint32(start.Unix()) {
		t.Fatalf("data1 %d, want the start %d", info.GetData1(), start.Unix())
	}
}
