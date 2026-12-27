package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

const helenaLoginActivityID = 1000149

func activityListEntry(reply *protobuf.SC_11200, id uint32) *protobuf.ACTIVITYINFO {
	for _, info := range reply.GetActivityList() {
		if info.GetId() == id {
			return info
		}
	}
	return nil
}

func TestActivityListVirtualBagFallback(t *testing.T) {
	gmFixture(t)
	game, players := plainFixture(t, 41601)
	player, ctx := players[0], context.Background()
	data := activitySnapshot()
	const fallbackID, configuredID, otherID = 4966, 5884, 990018
	fallback, configured := data.configs[fallbackID], data.configs[configuredID]
	if fallback.Type != activityTypeVirtualBag || configured.Type != activityTypeVirtualBag || fallback.Time.Open(time.Now()) {
		t.Fatal("CN fixture must provide the dormant fallback and the alternate virtual bag")
	}
	data.configs = map[uint32]activityConfig{
		fallbackID:   fallback,
		configuredID: configured,
		otherID:      {ID: otherID, Type: 1, Time: gamedata.Window{Always: true}},
	}
	publishActivities(data)
	for _, state := range []db.SaveActivityParams{
		{CommanderID: player.ID, ActivityID: otherID, Data1: 2, Data2: 3, Data3: 4, Data4: 5},
		{CommanderID: player.ID, ActivityID: fallbackID, Data1: 99, Data3: 99},
	} {
		if err := game.DB.SaveActivity(ctx, state); err != nil {
			t.Fatal(err)
		}
	}

	check := func(t *testing.T, wantID uint32) {
		t.Helper()
		reply, err := game.activityList(ctx, player)
		if err != nil {
			t.Fatal(err)
		}
		var bags []uint32
		for _, info := range reply.GetActivityList() {
			if data.configs[info.GetId()].Type == activityTypeVirtualBag {
				bags = append(bags, info.GetId())
				lists := info.GetDate1KeyValueList()
				if len(lists) != 1 || lists[0].GetKey() != 1 || len(lists[0].GetValueList()) != 0 {
					t.Errorf("virtual bag key/value lists = %v, want empty list with key 1", lists)
				}
				if info.GetStopTime() != 0 || info.GetData1() != 0 || info.GetData2() != 0 ||
					info.GetData3() != 0 || info.GetData4() != 0 || info.GetStrData1() != "" ||
					len(info.GetData1List()) != 0 || len(info.GetGroupList()) != 0 {
					t.Errorf("virtual bag = %v, want a timeless zero state", info)
				}
			}
		}
		if !slices.Equal(bags, []uint32{wantID}) {
			t.Errorf("SC_11200 type 41 IDs = %v, want [%d]", bags, wantID)
		}
		other := activityListEntry(reply, otherID)
		if other == nil || other.GetData1() != 2 || other.GetData2() != 3 || other.GetData3() != 4 || other.GetData4() != 5 {
			t.Errorf("unrelated activity state = %v", other)
		}
	}
	t.Run("fallback", func(t *testing.T) {
		check(t, fallbackID)
	})
	t.Run("already open globally", func(t *testing.T) {
		data.configs = gmCloneRows(data.configs)
		configured.Time = gamedata.Window{Always: true}
		data.configs[configuredID] = configured
		publishActivities(data)
		check(t, configuredID)
	})
	t.Run("already running for commander", func(t *testing.T) {
		data.configs = gmCloneRows(data.configs)
		configured.Time = gamedata.Window{}
		data.configs[configuredID] = configured
		publishActivities(data)
		if err := game.DB.StartPermanentActivity(ctx, db.StartPermanentActivityParams{
			CommanderID: player.ID, ActivityID: configuredID,
		}); err != nil {
			t.Fatal(err)
		}
		check(t, configuredID)
	})
}

func TestActivityListTaskListDisplayDay(t *testing.T) {
	gmFixture(t)
	data := activitySnapshot()
	config := data.configs[helenaLoginActivityID]
	days := taskListDays(config)
	if config.Type != activityTypeTaskList || len(days) != 7 || len(days[0]) != 2 || len(days[1]) != 2 || len(days[2]) != 2 {
		t.Fatalf("Helena fixture has invalid days: %v", days)
	}
	data.configs = map[uint32]activityConfig{config.ID: config}
	publishActivities(data)

	ctx, now := context.Background(), startOfDay(time.Now())
	for _, tc := range []struct {
		name      string
		start     time.Time
		unclaimed []uint32
		claimed   []uint32
		want      uint32
	}{
		{name: "fresh account", want: 7},
		{name: "first held unclaimed day", start: now.AddDate(0, 0, -2), unclaimed: []uint32{days[2][1], days[1][1]}, claimed: days[0], want: 2},
		{name: "held task on closed day", start: now.AddDate(0, 0, -1), unclaimed: days[2], claimed: days[0], want: 2},
		{name: "all open tasks submitted", start: now.AddDate(0, 0, -1), claimed: append(slices.Clone(days[0]), days[1]...), want: 2},
		{name: "no tasks held", start: now.AddDate(0, 0, -3), want: 4},
		{name: "before start", start: now.AddDate(0, 0, 2), want: 1},
		{name: "beyond total days", start: now.AddDate(0, 0, -30), want: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			game, players := plainFixture(t, 41602)
			player := players[0]
			var stored db.SaveActivityParams
			if !tc.start.IsZero() {
				stored = db.SaveActivityParams{CommanderID: player.ID, ActivityID: config.ID, Data1: uint32(tc.start.Unix())}
				if err := game.DB.SaveActivity(ctx, stored); err != nil {
					t.Fatal(err)
				}
			}
			seedTaskListTasks(t, game, player.ID, tc.unclaimed, tc.claimed)
			for login := 1; login <= 2; login++ {
				reply, err := game.activityList(ctx, player)
				if err != nil {
					t.Fatal(err)
				}
				entry := activityListEntry(reply, config.ID)
				if entry == nil || entry.GetData3() != tc.want || entry.GetData3() < 1 || entry.GetData3() > uint32(len(days)) {
					t.Errorf("login %d SC_11200 activity %d data3 = %d, want %d", login, config.ID, entry.GetData3(), tc.want)
				}
			}
			state, err := game.DB.GetActivity(ctx, db.GetActivityParams{CommanderID: player.ID, ActivityID: config.ID})
			if tc.start.IsZero() {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("login inserted activity state: %+v, %v", state, err)
				}
			} else if err != nil || state.Data3 != stored.Data3 {
				t.Fatalf("login changed stored data3 to %d: %v", state.Data3, err)
			}
		})
	}
}

func seedTaskListTasks(t *testing.T, game *Game, commanderID uint32, unclaimed, claimed []uint32) {
	t.Helper()
	ctx := context.Background()
	for _, id := range append(slices.Clone(unclaimed), claimed...) {
		if _, err := game.DB.CreateTask(ctx, db.CreateTaskParams{CommanderID: commanderID, TaskID: id, AcceptTime: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range claimed {
		if _, err := game.DB.SubmitTask(ctx, db.SubmitTaskParams{CommanderID: commanderID, TaskID: id, SubmitTime: 2}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRerunActivateTaskListDisplayDay(t *testing.T) {
	gmFixture(t)
	game, players := plainFixture(t, 41603)
	player, ctx := players[0], context.Background()
	data := activitySnapshot()
	config := data.configs[helenaLoginActivityID]
	data.configs = map[uint32]activityConfig{config.ID: config}
	publishActivities(data)
	const rerunID = 9
	if !slices.Contains(data.rerunConfigs[rerunID].ActID, config.ID) {
		t.Fatal("CN fixture: rerun package 9 must contain HelenaLoginRePage")
	}
	key := db.GetActivityParams{CommanderID: player.ID, ActivityID: config.ID}
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams{
		CommanderID: key.CommanderID, ActivityID: key.ActivityID, Data3: 7,
	}); err != nil {
		t.Fatal(err)
	}
	seedTaskListTasks(t, game, player.ID, taskListDays(config)[0], nil)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.handleRerunActivate(client, &protobuf.CS_11214{ActivityReId: proto.Uint32(rerunID)}); err != nil {
		t.Fatal(err)
	}
	state, err := game.DB.GetActivity(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if state.Data1 == 0 || state.Data3 != 1 {
		t.Errorf("rerun state used for SC_11201 = start %d, data3 %d, want nonzero start and day 1", state.Data1, state.Data3)
	}
	reply, err := game.activityList(ctx, player)
	if err != nil {
		t.Fatal(err)
	}
	if got := activityListEntry(reply, config.ID).GetData3(); got != 1 {
		t.Errorf("relogin SC_11200 data3 = %d, want 1", got)
	}
}

func TestPermanentTaskListStartsOnDayOne(t *testing.T) {
	config := activityConfig{ID: 900018, Type: activityTypeTaskList, ConfigData: []byte("[1,[2,3]]")}
	now := time.Now()
	state := newActivityStateAt(config, now)
	if got := activityInfo(config, state, 0, nil).GetData3(); got != 1 {
		t.Errorf("new permanent activity SC_11201 data3 = %d, want 1", got)
	}
	config.ConfigData = []byte("[]")
	if got := activityInfo(config, newActivityStateAt(config, now), 0, nil).GetData3(); got != 0 {
		t.Errorf("empty permanent activity SC_11201 data3 = %d, want 0", got)
	}
}

func TestOpenTaskListDaysKeepsLastOpenDayAfterAllSubmitted(t *testing.T) {
	game, players := plainFixture(t, 41604)
	player, ctx := players[0], context.Background()
	config := activityConfig{
		ID: 900018, Type: activityTypeTaskList,
		ConfigData: []byte("[900019,[900020,900021],900022]"),
	}
	now := startOfDay(time.Now())
	key := db.GetActivityParams{CommanderID: player.ID, ActivityID: config.ID}
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams{
		CommanderID: key.CommanderID, ActivityID: key.ActivityID, Data1: uint32(now.AddDate(0, 0, -1).Unix()),
	}); err != nil {
		t.Fatal(err)
	}
	seedTaskListTasks(t, game, player.ID, nil, []uint32{900019, 900020, 900021})
	if err := newTx(ctx, game.DB.Queries, player.ID).openTaskListDays(config, now); err != nil {
		t.Fatal(err)
	}
	state, err := game.DB.GetActivity(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if state.Data3 != 2 {
		t.Errorf("stored data3 = %d after all open tasks submitted, want 2", state.Data3)
	}
}
