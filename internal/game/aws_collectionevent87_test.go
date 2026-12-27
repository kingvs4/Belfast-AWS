package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 87 (2026-12-11): ACTIVITY_TYPE_COLLECTION_EVENT (76), activity 50801:
// one activity commission a day (config_data[day]), sent / finished / given
// up through CS_11202 cmd 1 / 2 / 3, shown in the activity's collection_list.

const ceActivity87 = uint32(50801)

func TestCollectionEventIsServed(t *testing.T) {
	fullManualFixture(t)
	events := collectionEventsOf(activityConfigs[ceActivity87])
	if len(events) != 14 || events[0] != 50001 || events[1] != 50005 {
		t.Fatalf("events %v", events)
	}
	if collectionEventsOf(activityConfigs[cpActivity]) != nil {
		t.Fatal("another type read as a collection event")
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	if got := newActivityStateAt(activityConfigs[ceActivity87], start).Data1; got != uint32(start.Unix()) {
		t.Fatalf("data1 %d", got)
	}
	d1 := uint32(start.Unix())
	for _, c := range []struct {
		data1 uint32
		now   time.Time
		want  uint32
		ok    bool
	}{
		{0, start, 0, false},
		{d1, start.Add(8 * time.Hour), 50001, true},
		{d1, start.Add(24 * time.Hour), 50005, true},
		{d1, start.Add(13 * 24 * time.Hour), 50014, true},
		{d1, start.Add(14 * 24 * time.Hour), 0, false},
		{d1, start.Add(-48 * time.Hour), 0, false},
	} {
		if got, ok := collectionEventToday(events, c.data1, c.now); got != c.want || ok != c.ok {
			t.Fatalf("today(%d, %v) = %d %v, want %d %v", c.data1, c.now, got, ok, c.want, c.ok)
		}
	}
}

// ce87Template is the first ownable ship (by id) a commission takes.
func ce87Template(t *testing.T, id uint32) uint32 {
	t.Helper()
	config := commissionConfigs[id]
	for _, template := range slices.Sorted(maps.Keys(ownableShips)) {
		if ship, ok := ownableShip(template); ok && slices.Contains(config.ShipType, ship.Type) {
			return template
		}
	}
	t.Fatalf("no ship for commission %d", id)
	return 0
}

func TestCollectionEventJoinSubmitGiveUp(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, ceActivity87)
	start := time.Now()
	open.Time.Start = start
	activityConfigs[ceActivity87] = open
	template := ce87Template(t, 50001)
	a, b, c := ll79Ship(t, game, player.ID, template), ll79Ship(t, game, player.ID, template), ll79Ship(t, game, player.ID, template)
	d := ll79Ship(t, game, player.ID, template) // 50005 needs 4 ships: only the day check may refuse it
	op := func(cmd, arg1 uint32, ships []uint32) *protobuf.CS_11202 {
		req := ops(ceActivity87, cmd, arg1, 0)
		req.ArgList = ships
		return req
	}
	apply := func(cmd, arg1 uint32, ships []uint32, now time.Time) (*protobuf.SC_11203, error) {
		t.Helper()
		reply, err := game.collectionEventApply(client, open, op(cmd, arg1, ships), now)
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return reply, err
	}
	mustRefuse := func(cmd, arg1 uint32, ships []uint32, now time.Time, why string) {
		t.Helper()
		if _, err := apply(cmd, arg1, ships, now); !refused(err) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	day1, day2 := start, start.Add(24*time.Hour)
	mustRefuse(1, 50005, []uint32{a, b, c, d}, day1, "join another day's")
	mustRefuse(1, 99999, []uint32{a, b}, day1, "join an unknown id")
	mustRefuse(1, 50001, []uint32{a}, day1, "join with too few ships")
	mustRefuse(1, 50001, []uint32{a, a}, day1, "join with a ship twice")
	mustRefuse(2, 50001, nil, day1, "submit an unsent one")
	mustRefuse(3, 50001, nil, day1, "give up an unsent one")
	mustRefuse(4, 50001, nil, day1, "cmd 4")
	if _, err := apply(1, 50001, []uint32{a, b}, day1); err != nil {
		t.Fatalf("join: %v", err)
	}
	mustRefuse(1, 50001, []uint32{c, a}, day1, "join again")
	// shown in the activity, not in the normal commission list
	info := activityPTInfo(t, game, player, ceActivity87)
	if list := info.GetCollectionList(); len(list) != 1 || list[0].GetId() != 50001 || !slices.Equal(list[0].GetShipIdList(), []uint32{a, b}) || list[0].GetFinishTime() != uint32(day1.Unix())+1800 {
		t.Fatalf("collection_list %v", list)
	}
	normal, err := commissionInfos(ctx, game.DB.Queries, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(normal, func(info *protobuf.COLLECTIONINFO) bool { return info.GetId() == 50001 }) {
		t.Fatal("the activity commission is in the normal list")
	}
	// the normal finish / give up refuse it
	if err := game.handleGiveUpCommission(client, &protobuf.CS_13007{Id: proto.Uint32(50001)}); err != nil {
		t.Fatal(err)
	}
	if info := activityPTInfo(t, game, player, ceActivity87); len(info.GetCollectionList()) != 1 {
		t.Fatal("CS_13007 gave up an activity commission")
	}
	mustRefuse(2, 50001, nil, day1.Add(time.Minute), "submit before the finish time")
	if _, err := apply(3, 50001, nil, day1.Add(time.Minute)); err != nil {
		t.Fatalf("give up: %v", err)
	}
	if info := activityPTInfo(t, game, player, ceActivity87); len(info.GetCollectionList()) != 0 {
		t.Fatalf("given up but listed: %v", info.GetCollectionList())
	}
	// join again after giving up, through the dispatch (now = day 1, a moment later)
	if err := game.handleActivityOperation(client, op(1, 50001, []uint32{a, c})); err != nil {
		t.Fatal(err)
	}
	if info := activityPTInfo(t, game, player, ceActivity87); len(info.GetCollectionList()) != 1 || !slices.Equal(info.GetCollectionList()[0].GetShipIdList(), []uint32{a, c}) {
		t.Fatalf("join after giving up: %v", info.GetCollectionList())
	}
	reply, err := apply(2, 50001, nil, day1.Add(1900*time.Second))
	if err != nil || len(reply.GetNumber()) != 2 || reply.GetNumber()[0] != 60 || len(reply.GetAwardList()) == 0 {
		t.Fatalf("submit: %v %v", reply, err)
	}
	info = activityPTInfo(t, game, player, ceActivity87)
	if !slices.Equal(info.GetData1List(), []uint32{50001}) || len(info.GetCollectionList()) != 0 {
		t.Fatalf("data1_list %v collection_list %v", info.GetData1List(), info.GetCollectionList())
	}
	mustRefuse(1, 50001, []uint32{a, b}, day1.Add(time.Hour), "join a finished one")
	if _, err := apply(1, 50005, []uint32{a, b, c}, day2); !refused(err) {
		t.Fatalf("50005 takes 4 ships: %v", err)
	}
	if _, err := apply(1, 50005, []uint32{a, b, c, d}, day2); err != nil {
		t.Fatalf("day 2: %v", err)
	}
}
