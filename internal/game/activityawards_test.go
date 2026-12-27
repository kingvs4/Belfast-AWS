package game

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/region"
	"google.golang.org/protobuf/proto"
)

func awardFixture(t *testing.T) (*Game, db.Commander) {
	t.Helper()
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadTaskData(); err != nil {
		t.Fatal(err)
	}
	if err := loadActivityAwardData(); err != nil {
		t.Fatal(err)
	}
	if !activityAwardsOn {
		t.Fatal("CN has the level and stage award tables")
	}
	store, err := db.Open(filepath.Join(t.TempDir(), "synthetic-only.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	commander, err := store.CreateCommander(context.Background(), db.CreateCommanderParams{
		AccountID: 22222, Name: "AwardTest", StarterShip: 101171, RegisteredAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Game{DB: store}, commander
}

func awardReq(activity, cmd, arg1 uint32) *protobuf.CS_11202 {
	return &protobuf.CS_11202{ActivityId: proto.Uint32(activity), Cmd: proto.Uint32(cmd), Arg1: proto.Uint32(arg1)}
}

// claim runs one of the award operations in a transaction, as the handler does.
func claim(t *testing.T, game *Game, commander uint32, run func(tx *Tx) ([]*protobuf.DROPINFO, error)) ([]*protobuf.DROPINFO, error) {
	t.Helper()
	var drops []*protobuf.DROPINFO
	_, _, err := game.commit(context.Background(), commander, func(tx *Tx) error {
		var err error
		drops, err = run(tx)
		return err
	})
	return drops, err
}

func state(t *testing.T, game *Game, commander, activity uint32) db.CommanderActivity {
	t.Helper()
	row, err := game.DB.GetActivity(context.Background(), db.GetActivityParams{CommanderID: commander, ActivityID: activity})
	if err != nil {
		return db.CommanderActivity{}
	}
	return row
}

func dropsOf(drops []*protobuf.DROPINFO) [][3]uint32 {
	var out [][3]uint32
	for _, drop := range drops {
		out = append(out, [3]uint32{drop.GetType(), drop.GetId(), drop.GetNumber()})
	}
	return out
}

func TestLevelAwardNeedsTheLevelAndIsClaimedOnce(t *testing.T) {
	game, player := awardFixture(t)
	config := activityConfigs[4]
	if config.Type != activityTypeLevelAward {
		t.Fatalf("activity 4 is type %d", config.Type)
	}
	run := func(level uint32) ([]*protobuf.DROPINFO, error) {
		return claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
			return tx.levelAward(config, awardReq(4, 1, level))
		})
	}
	// a new commander is level 1: step 5 isn't reached
	if _, err := run(5); !errors.Is(err, errRefused) {
		t.Fatalf("level 1 claimed step 5: %v", err)
	}
	if err := game.DB.SetCommanderExp(context.Background(), db.SetCommanderExpParams{Level: 12, ID: player.ID}); err != nil {
		t.Fatal(err)
	}
	drops, err := run(5)
	if err != nil {
		t.Fatal(err)
	}
	want := [][3]uint32{{2, 15003, 2}, {2, 54032, 2}}
	if got := dropsOf(drops); !slices.Equal(got, want) {
		t.Fatalf("step 5 drops %v want %v", got, want)
	}
	if got := state(t, game, player.ID, 4).Data1List; !slices.Equal(got, db.IDList{5}) {
		t.Fatalf("data1_list %v", got)
	}
	if _, err := run(5); !errors.Is(err, errRefused) {
		t.Fatalf("step 5 claimed twice: %v", err)
	}
	// step 10 is reached at level 12, step 20 isn't; 7 isn't a step at all
	if _, err := run(20); !errors.Is(err, errRefused) {
		t.Fatalf("level 12 claimed step 20: %v", err)
	}
	if _, err := run(7); !errors.Is(err, errRefused) {
		t.Fatalf("a level that is no step: %v", err)
	}
	if drops, err = run(10); err != nil || len(drops) != 3 {
		t.Fatalf("step 10: %v %v", dropsOf(drops), err)
	}
	if got := state(t, game, player.ID, 4).Data1List; !slices.Equal(got, db.IDList{5, 10}) {
		t.Fatalf("data1_list %v", got)
	}
	// only cmd 1 exists
	if _, err := claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
		return tx.levelAward(config, awardReq(4, 2, 30))
	}); !errors.Is(err, errRefused) {
		t.Fatalf("cmd 2: %v", err)
	}
}

func TestStoryAwardNeedsAClearedChapterOfTheList(t *testing.T) {
	game, player := awardFixture(t)
	config := activityConfigs[368]
	if config.Type != activityTypeStoryAward {
		t.Fatalf("activity 368 is type %d", config.Type)
	}
	run := func(chapter uint32) ([]*protobuf.DROPINFO, error) {
		return claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
			return tx.storyAward(config, awardReq(368, 1, chapter))
		})
	}
	if _, err := run(102); !errors.Is(err, errRefused) {
		t.Fatalf("an unplayed chapter: %v", err)
	}
	save := func(chapter, progress uint32) {
		if err := game.DB.SaveChapterProgress(context.Background(), db.SaveChapterProgressParams{CommanderID: player.ID, ChapterID: chapter, Progress: progress}); err != nil {
			t.Fatal(err)
		}
	}
	save(102, 99)
	if _, err := run(102); !errors.Is(err, errRefused) {
		t.Fatalf("progress 99 is not cleared: %v", err)
	}
	save(102, 100)
	save(999, 100) // cleared, but not in the activity's list
	if _, err := run(999); !errors.Is(err, errRefused) {
		t.Fatalf("a chapter of another list: %v", err)
	}
	drops, err := run(102)
	if err != nil {
		t.Fatal(err)
	}
	// award_display[0], the first chapter's
	want := [][3]uint32{{3, 2246, 1}, {2, 16013, 1}}
	if got := dropsOf(drops); !slices.Equal(got, want) {
		t.Fatalf("chapter 102 drops %v want %v", got, want)
	}
	if _, err := run(102); !errors.Is(err, errRefused) {
		t.Fatalf("chapter 102 claimed twice: %v", err)
	}
	// the last chapter takes the last award_display
	save(604, 100)
	drops, err = run(604)
	if err != nil {
		t.Fatal(err)
	}
	want = [][3]uint32{{3, 2446, 1}, {2, 16003, 1}}
	if got := dropsOf(drops); !slices.Equal(got, want) {
		t.Fatalf("chapter 604 drops %v want %v", got, want)
	}
	if got := state(t, game, player.ID, 368).Data1List; !slices.Equal(got, db.IDList{102, 604}) {
		t.Fatalf("data1_list %v", got)
	}
}

func cruiseSetup(t *testing.T, game *Game, commander, pt uint32, paid bool) activityConfig {
	t.Helper()
	config := activityConfigs[7032]
	if config.Type != activityTypeCruise {
		t.Fatalf("activity 7032 is type %d", config.Type)
	}
	fixtureCounter(t, game, commander, TaskSubCruisePt, 0, pt)
	if paid {
		if err := game.DB.SaveActivity(context.Background(), db.SaveActivityParams{CommanderID: commander, ActivityID: 7032, Data2: 1}); err != nil {
			t.Fatal(err)
		}
	}
	return config
}

func cruiseClaim(t *testing.T, game *Game, commander uint32, config activityConfig, cmd, arg1 uint32) ([]*protobuf.DROPINFO, error) {
	t.Helper()
	return claim(t, game, commander, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
		return tx.cruiseAward(config, awardReq(config.ID, cmd, arg1))
	})
}

func TestCruiseClaimAllGivesTheReachedBaseLevelsOnce(t *testing.T) {
	game, player := awardFixture(t)
	pass := cruisePass[7032]
	config := cruiseSetup(t, game, player.ID, pass.Target[1], false) // levels 1 and 2 reached
	drops, err := cruiseClaim(t, game, player.ID, config, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	var want []*protobuf.DROPINFO
	for i := 0; i < 2; i++ {
		want = append(want, cruiseAwardDrop(pass.Award[i])...)
	}
	if got, exp := dropsOf(drops), dropsOf(want); !slices.Equal(got, exp) || len(exp) == 0 {
		t.Fatalf("drops %v want %v", got, exp)
	}
	if got := state(t, game, player.ID, 7032).Data1List; !slices.Equal(got, db.IDList{pass.Target[0], pass.Target[1]}) {
		t.Fatalf("data1_list %v", got)
	}
	// nothing is bought: no bonus track claim is stored
	if lists, err := activityKeyValues(context.Background(), game.DB.Queries, player.ID); err != nil || len(lists[7032][cruisePayClaimList]) != 0 {
		t.Fatalf("bonus claims of an unpaid pass: %v %v", lists, err)
	}
	if _, err := cruiseClaim(t, game, player.ID, config, 4, 0); !errors.Is(err, errRefused) {
		t.Fatalf("claimed twice: %v", err)
	}
	// more pt, one more level
	fixtureCounter(t, game, player.ID, TaskSubCruisePt, 0, pass.Target[2])
	drops, err = cruiseClaim(t, game, player.ID, config, 4, 0)
	if err != nil || !slices.Equal(dropsOf(drops), dropsOf(cruiseAwardDrop(pass.Award[2]))) {
		t.Fatalf("level 3: %v %v", dropsOf(drops), err)
	}
}

func TestCruiseBonusTrackNeedsThePassAndIsStored(t *testing.T) {
	game, player := awardFixture(t)
	pass := cruisePass[7032]
	config := cruiseSetup(t, game, player.ID, pass.Target[0], false)
	// the bonus level alone, unpaid
	if _, err := cruiseClaim(t, game, player.ID, config, 3, pass.Target[0]); !errors.Is(err, errRefused) {
		t.Fatalf("bonus level of an unpaid pass: %v", err)
	}
	// a level whose pt aren't reached
	if _, err := cruiseClaim(t, game, player.ID, config, 2, pass.Target[1]); !errors.Is(err, errRefused) {
		t.Fatalf("level 2 at the pt of level 1: %v", err)
	}
	if err := game.DB.SaveActivity(context.Background(), db.SaveActivityParams{CommanderID: player.ID, ActivityID: 7032, Data2: 1}); err != nil {
		t.Fatal(err)
	}
	drops, err := cruiseClaim(t, game, player.ID, config, 3, pass.Target[0])
	if err != nil || !slices.Equal(dropsOf(drops), dropsOf(cruiseAwardDrop(pass.AwardPay[0]))) {
		t.Fatalf("bonus level 1: %v %v", dropsOf(drops), err)
	}
	if _, err := cruiseClaim(t, game, player.ID, config, 3, pass.Target[0]); !errors.Is(err, errRefused) {
		t.Fatalf("bonus level claimed twice: %v", err)
	}
	// the base level wasn't taken: claim-all gives it, and not the bonus again
	drops, err = cruiseClaim(t, game, player.ID, config, 4, 0)
	if err != nil || !slices.Equal(dropsOf(drops), dropsOf(cruiseAwardDrop(pass.Award[0]))) {
		t.Fatalf("claim all after the bonus level: %v %v", dropsOf(drops), err)
	}
	lists, err := activityKeyValues(context.Background(), game.DB.Queries, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := cruisePayClaims(lists[7032]); !slices.Equal(got, []uint32{pass.Target[0]}) {
		t.Fatalf("data2_list %v", got)
	}
	// the stored data1 is kept by the claim
	if state(t, game, player.ID, 7032).Data2 != 1 {
		t.Fatal("the bought pass was reset")
	}
}

func TestCruiseDataOfTheOpenPassIsComplete(t *testing.T) {
	awardFixture(t)
	pass, ok := cruisePass[7032]
	if !ok || len(pass.Target) != 100 || len(pass.Award) != 100 || len(pass.AwardPay) != 100 {
		t.Fatalf("7032 row: %+v", pass)
	}
	for i, id := range append(slices.Clone(pass.Award), pass.AwardPay...) {
		if len(cruiseAwards[id].Drop) < 3 {
			t.Fatalf("award %d of level %d has no drop", id, i%100+1)
		}
	}
}
