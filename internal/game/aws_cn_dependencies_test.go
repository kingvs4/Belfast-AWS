package game

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/region"
)

func TestBlackSunStoppedTasks(t *testing.T) {
	g, player, now := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	page := activityConfigs[51695]
	days := taskListDays(page)
	if len(days) != 1 || len(days[0]) != 14 {
		t.Fatalf("unexpected task page %v", days)
	}
	ids := append(slices.Clone(days[0]), 28015)
	for i, id := range ids {
		cfg, ok := taskConfigs[id]
		if !ok || id != 28001+uint32(i) || cfg.Award != 911801+uint32(i) || len(cfg.awards) != 1 {
			t.Fatalf("task %d: award %d, drops %v", id, cfg.Award, cfg.awards)
		}
	}
	story := taskConfigs[28015]
	if story.SubType != taskSubStoryRead || !slices.Equal(story.target.ids, []uint32{8237}) ||
		!slices.Equal(story.awards[0], []uint32{dropTypeEquipSkin, 3101, 1}) ||
		!slices.Equal(equipSkins[3101].EquipType, []uint32{10}) {
		t.Fatal("missing story target or equipment skin")
	}
	added, err := acceptTasks(ctx, g.DB.Queries, player.ID, ids, uint32(now.Unix()))
	must(t, err)
	if added != nil {
		t.Fatalf("closed tasks accepted: %v", added)
	}

	// Restore a partially completed battle task and two claimable tasks
	// directly in the fixture, as if the activity ended before login.
	for _, id := range []uint32{28001, 28002, 28015} {
		progress := taskConfigs[id].TargetNum
		if id == 28001 {
			progress--
		}
		_, err := g.DB.CreateTask(ctx, db.CreateTaskParams{
			CommanderID: player.ID, TaskID: id, Progress: progress, AcceptTime: uint32(now.Unix()),
		})
		must(t, err)
	}
	list, err := taskList(ctx, g.DB.Queries, player.ID)
	must(t, err)
	for _, task := range list.GetInfo() {
		if slices.Contains(ids, task.GetId()) {
			t.Fatalf("closed task %d in login", task.GetId())
		}
	}
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: taskConfigs[28001].SubType, Count: 1})
		return nil
	}))
	if got := fixtureTask(t, g, player.ID, 28001).Progress; got != taskConfigs[28001].TargetNum-1 {
		t.Fatalf("closed task progressed to %d", got)
	}
	must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(28015)}))
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{28002, 28015}}))
	for _, id := range []uint32{28002, 28015} {
		if _, eligible, err := g.taskClaim(ctx, player.ID, id); err != nil || eligible {
			t.Fatalf("closed task %d eligible=%v err=%v", id, eligible, err)
		}
		if fixtureTask(t, g, player.ID, id).SubmitTime != 0 {
			t.Fatalf("closed task %d consumed", id)
		}
	}
	// A claim prepared before closure must also be refused under the write lock.
	claim := taskClaimed{task: fixtureTask(t, g, player.ID, 28015), config: story, drops: story.awards}
	awards, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil)
	if !refused(err) || len(awards) != 0 || fixtureTask(t, g, player.ID, 28015).SubmitTime != 0 {
		t.Fatalf("stale claim paid %v, err=%v", awards, err)
	}
	skins, err := g.DB.ListEquipSkins(ctx, player.ID)
	must(t, err)
	if len(skins) != 0 || walletPT(t, g, player.ID, 54049) != 0 {
		t.Fatal("closed tasks changed inventory")
	}
}

// Exercise the configured drops in a synthetic transaction without opening
// the activity. This covers storage and rollback, not random pack contents.
func TestBlackSunDropRollback(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	var drops []*protobuf.DROPINFO
	for id := uint32(28001); id <= 28015; id++ {
		drops = append(drops, configDrops(taskConfigs[id].awards)...)
	}
	if len(drops) != 15 {
		t.Fatalf("loaded %d drops", len(drops))
	}
	rollback := errors.New("rollback after last drop")
	_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
		if err := tx.grantDrops(drops); err != nil {
			return err
		}
		skins, err := tx.ListEquipSkins(ctx, player.ID)
		if err != nil {
			return err
		}
		if len(skins) != 1 || skins[0].SkinID != 3101 || skins[0].Count != 1 {
			t.Errorf("final drop: %v", skins)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("rollback: %v", err)
	}
	skins, err := g.DB.ListEquipSkins(ctx, player.ID)
	must(t, err)
	if len(skins) != 0 || voteResource(t, g, player.ID, 1) != 0 || mgItem(t, g, player.ID, 17003) != 0 || mgItem(t, g, player.ID, 20013) != 0 {
		t.Fatal("a skin, resource or item survived rollback")
	}
	for _, id := range []uint32{54049, 54015, 54033, 54006} {
		if walletPT(t, g, player.ID, id) != 0 {
			t.Fatalf("virtual item %d survived rollback", id)
		}
	}
}

func TestTrainingPointsFrameClaim(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	page := activityConfigs[51698]
	frame, tasks, ok := avatarFrameOf(page)
	if !ok || frame.PtID != 67021 || frame.Target != 2800 || frame.IconFrame != 345 || len(tasks.level) != 5 || len(tasks.ship) != 5 {
		t.Fatalf("unexpected frame: %+v", frame)
	}
	if link, ok := vitemLinks[frame.PtID]; !ok || link.VirtualType != 0 || link.LinkID != 0 {
		t.Fatalf("training points: %+v", link)
	}
	// Test the transaction below the activity gate. TestCandidateStoppedActivities
	// covers the closed public handlers even with sufficient points.
	claim := func() error {
		_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
			_, err := tx.ptOtherClaim(page, ops(page.ID, 1, 0, 0))
			return err
		})
		return err
	}
	cr128Give(t, g, player.ID, frame.PtID, frame.Target-1)
	if err := claim(); !refused(err) {
		t.Fatalf("below threshold: %v", err)
	}
	cr128Give(t, g, player.ID, frame.PtID, frame.Target)
	must(t, claim())
	if err := claim(); !refused(err) {
		t.Fatalf("duplicate frame claim: %v", err)
	}
	owned, err := ownsAttire(ctx, g.DB.Queries, player.ID, dropTypeIconFrame, frame.IconFrame)
	must(t, err)
	state, err := activityState(ctx, g.DB.Queries, player.ID, page)
	must(t, err)
	if !owned || state.Data2 != 1 || walletPT(t, g, player.ID, frame.PtID) != frame.Target+1 {
		t.Fatal("frame, claim marker or training point balance mismatch")
	}
}

func TestFleetTechArchiveRecount(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	groups := []uint32{70213, 70510, 70511, 970115}
	for _, id := range groups {
		last, ok := ownableShip(id*10 + 4)
		if !ok || !archiveGroups[id] || last.Star != fleetTechShips[id].MaxStar {
			t.Fatalf("missing archive or last star for group %d", id)
		}
		if id == 70511 {
			// This group used to lack an archive entry even when owned.
			ship := NewShip(player.ID, id*10+1)
			ship.Level = 70
			_, err := g.DB.CreateShip(ctx, ship)
			must(t, err)
			continue
		}
		_, err := g.DB.AddShipGroup(ctx, db.AddShipGroupParams{
			CommanderID: player.ID, GroupID: id, Star: shipTemplates[id*10+1].Star, LvMax: 70,
		})
		must(t, err)
	}
	check := func(north, meta uint32) {
		t.Helper()
		must(t, g.syncTechPoints(ctx, player.ID))
		for nation, want := range map[uint32]uint32{7: north, 97: meta, 0: north + meta} {
			got, err := taskCounter(ctx, g.DB.Queries, player.ID, TaskSubTechPoints, nation)
			must(t, err)
			if got != want {
				t.Fatalf("nation %d: %d points, want %d", nation, got, want)
			}
		}
	}
	check(92, 13)
	// A stronger copy raises the maxima without paying the acquisition points twice.
	copyShip := NewShip(player.ID, 705114)
	copyShip.Level, copyShip.MaxLevel = 119, 120
	_, err := g.DB.CreateShip(ctx, copyShip)
	must(t, err)
	for _, id := range []uint32{70213, 70510, 970115} {
		_, err := g.DB.RaiseShipGroup(ctx, db.RaiseShipGroupParams{
			CommanderID: player.ID, GroupID: id, Star: fleetTechShips[id].MaxStar, LvMax: 119,
		})
		must(t, err)
	}
	check(278, 39)
	manualSQL(t, g, "UPDATE ships SET level=120 WHERE commander_id=? AND template_id=705114", player.ID)
	manualSQL(t, g, "UPDATE commander_ship_groups SET lv_max=120 WHERE commander_id=? AND group_id<>70511", player.ID)
	check(418, 58)
	check(418, 58)
	owned, err := techShipGroups(ctx, g.DB.Queries, player.ID)
	must(t, err)
	if len(owned) != 4 || owned[70511].star != 5 || owned[70511].level != 120 {
		t.Fatalf("recounted archive: %v", owned)
	}
	bonuses := fleetTechMaxBonuses(owned, nil)
	if len(bonuses) != 7 || !maps.Equal(bonuses[2], map[uint32]uint32{1: 1, 2: 2}) {
		t.Fatalf("fleet bonuses: %v", bonuses)
	}
	for _, kind := range []uint32{4, 5, 10} {
		if !maps.Equal(bonuses[kind], map[uint32]uint32{1: 3, 2: 2}) {
			t.Fatalf("type %d: %v", kind, bonuses[kind])
		}
	}
	for _, kind := range []uint32{1, 20, 21} {
		if !maps.Equal(bonuses[kind], map[uint32]uint32{9: 1, 2: 1}) {
			t.Fatalf("type %d: %v", kind, bonuses[kind])
		}
	}
}

// New CN groups can be inserted between existing groups. Appending only
// the new rows leaves two groups sharing one position in the archive.
func TestCNArchiveOrder(t *testing.T) {
	previous := region.Current()
	must(t, region.Set("CN"))
	t.Cleanup(func() { must(t, region.Set(previous)) })
	groups, err := gamedata.Table[struct {
		Code  uint32 `json:"code"`
		Group uint32 `json:"group_type"`
		Index uint32 `json:"index_id"`
	}]("ship_data_group")
	must(t, err)
	positions := make(map[uint32]uint32, len(groups))
	for code, row := range groups {
		if code != row.Code || row.Index == 0 {
			t.Fatalf("invalid archive row %d: %+v", code, row)
		}
		if other, ok := positions[row.Index]; ok {
			t.Fatalf("index %d shared by codes %d and %d", row.Index, other, code)
		}
		positions[row.Index] = code
	}
	for _, want := range []struct{ code, group, index uint32 }{
		{765, 70213, 613}, {436, 70203, 614}, {685, 70509, 626},
		{766, 70510, 627}, {767, 70511, 628}, {538, 70701, 629},
		{539, 71801, 630}, {348, 80102, 631}, {637, 80109, 636},
	} {
		row := groups[want.code]
		if row.Group != want.group || row.Index != want.index {
			t.Fatalf("code %d: got %+v, want group %d at %d", want.code, row, want.group, want.index)
		}
	}
}
