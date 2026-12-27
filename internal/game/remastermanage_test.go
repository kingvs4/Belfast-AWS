package game

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/region"
)

func gmRerunGame(t *testing.T) (*Game, string, time.Time, context.Context) {
	t.Helper()
	// a commander's change runs through the game's own commit, which needs
	// the task tables of the real data: load them before the fixture points
	// the data dir at its own tables
	previous := region.Current()
	t.Cleanup(func() { region.Set(previous) })
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadTaskData(); err != nil {
		t.Fatal(err)
	}
	dir, now := gmFixture(t)
	store, err := db.Open(filepath.Join(t.TempDir(), "synthetic-only.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return &Game{DB: store}, dir, now, context.Background()
}

func gmCommander(t *testing.T, game *Game, account uint32, name string) db.Commander {
	t.Helper()
	commander, err := game.DB.CreateCommander(context.Background(), db.CreateCommanderParams{AccountID: account, Name: name, StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	return commander
}

func gmPick(t *testing.T, game *Game, commander, remaster, timer uint32, at time.Time) {
	t.Helper()
	if err := game.DB.ActivateRemaster(context.Background(), db.ActivateRemasterParams{CommanderID: commander, RemasterID: remaster, TimerID: timer, ActivatedAt: at.Unix()}); err != nil {
		t.Fatal(err)
	}
}

func gmPicksOf(t *testing.T, game *Game, commander uint32) []db.CommanderRemaster {
	t.Helper()
	rows, err := game.DB.ListRemasters(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestRerunPackageEditKeepsTheRestOfTheRow(t *testing.T) {
	game, dir, _, ctx := gmRerunGame(t)
	path := gmTableFile(dir, "activity_re")
	original := gmRead(t, path)
	before := activitySnapshot().rerunConfigs[9]
	first, rest := before.ActID[0], before.ActID[1:len(before.ActID)-1]
	ids := append([]uint32{first}, rest...)

	pkg, err := game.AdminEditRerunPackage(ctx, 9, AdminRerunEdit{ActIDs: ids, Hours: map[uint32]int{first: 200}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.Acts) != len(ids) || pkg.Acts[0].ID != first || pkg.Acts[0].Hours != 200 {
		t.Errorf("package after the edit: %+v", pkg.Acts)
	}
	edited := gmRead(t, path)
	gmSameExcept(t, original, edited, "9")
	gmSameExcept(t, gmRowOf(t, original, 9), gmRowOf(t, edited, 9), "act_id", "act_time")
	after := activitySnapshot().rerunConfigs[9]
	if !slices.Equal(after.ActID, ids) || after.hours[first] != 200 || len(after.hours) != len(ids) {
		t.Errorf("running package: %v hours %v", after.ActID, after.hours)
	}
	// the stops follow: the period's end moved by the hours
	timer := activitySnapshot().rerunTimers[2].Timer
	if stop := rerunActivityStops(9, 2)[first]; !stop.Equal(timer.End.Add(200 * time.Hour)) {
		t.Errorf("stop of the first activity: %v", stop)
	}
	if _, gone := rerunActivityStops(9, 2)[before.ActID[len(before.ActID)-1]]; gone {
		t.Error("the removed activity still has a stop")
	}

	// the name: kept as UTF-8, nothing else of the row moves
	name := "测试包 <a&b>"
	if _, err := game.AdminEditRerunPackage(ctx, 9, AdminRerunEdit{Name: &name}); err != nil {
		t.Fatal(err)
	}
	renamed := gmRead(t, path)
	if !bytes.Contains(renamed, []byte(`"name":"测试包 <a&b>"`)) {
		t.Error("the name isn't saved as written")
	}
	gmSameExcept(t, gmRowOf(t, edited, 9), gmRowOf(t, renamed, 9), "name")
	if got := activitySnapshot().rerunConfigs[9].Name; got != name {
		t.Errorf("running name %q", got)
	}

	// what is refused leaves the file as it is
	tooMany := make([]uint32, maxRerunActs+1)
	for i := range tooMany {
		tooMany[i] = before.ActID[0] + uint32(i)
	}
	bad := "a\nb"
	for what, edit := range map[string]AdminRerunEdit{
		"unknown activity":  {ActIDs: []uint32{4294967295}},
		"duplicate":         {ActIDs: []uint32{first, first}},
		"empty":             {ActIDs: []uint32{}},
		"zero":              {ActIDs: []uint32{0}},
		"too many":          {ActIDs: tooMany},
		"hours outside":     {Hours: map[uint32]int{4294967295: 1}},
		"huge hours":        {Hours: map[uint32]int{first: maxRerunHours + 1}},
		"a name with lines": {Name: &bad},
	} {
		if _, err := game.AdminEditRerunPackage(ctx, 9, edit); !isRefusal(err) {
			t.Errorf("%s: %v", what, err)
		}
		if !bytes.Equal(gmRead(t, path), renamed) {
			t.Fatalf("%s: the table was written", what)
		}
	}
	if _, err := game.AdminEditRerunPackage(ctx, 77, AdminRerunEdit{Name: &name}); !isRefusal(err) {
		t.Errorf("a package nobody has: %v", err)
	}
}

func TestRerunPackageRemoveAndPutBack(t *testing.T) {
	game, dir, _, ctx := gmRerunGame(t)
	path := gmTableFile(dir, "activity_re")
	original := gmRead(t, path)
	statePath := gamedata.ServerStatePath(gmStateName)

	if _, err := game.AdminRemoveRerunPackage(ctx, 3, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := activitySnapshot().rerunConfigs[3]; ok {
		t.Error("the running server still has the package")
	}
	removed := gmRead(t, path)
	gmSameExcept(t, original, removed, "3")
	if bytes.Contains(removed, []byte(`"3":`)) {
		t.Error("the row is still in the file")
	}
	config, err := game.AdminRerunConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var archived *AdminRerunPackage
	for i, pkg := range config.Packages {
		if pkg.ID == 3 {
			archived = &config.Packages[i]
		}
	}
	if archived == nil || !archived.Removed || len(archived.Acts) == 0 || archived.Name == "" || !archived.ClientKnown {
		t.Fatalf("the removed package isn't listed to put back: %+v", archived)
	}

	// a package number the client doesn't have, or one that is there
	if _, err := game.AdminAddRerunPackage(ctx, 10, AdminRerunEdit{}); !isRefusal(err) || !strings.Contains(err.Error(), "客户端") {
		t.Errorf("a package the client hasn't: %v", err)
	}
	if _, err := game.AdminAddRerunPackage(ctx, 0, AdminRerunEdit{}); !isRefusal(err) {
		t.Errorf("package 0: %v", err)
	}
	if _, err := game.AdminAddRerunPackage(ctx, 4, AdminRerunEdit{}); !isRefusal(err) {
		t.Errorf("a package that is in the table: %v", err)
	}

	// put back: the file is the original, to the byte
	if _, err := game.AdminAddRerunPackage(ctx, 3, AdminRerunEdit{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Fatal("the package didn't come back byte for byte")
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Errorf("the state file stays: %v", err)
	}
	if !slices.Equal(activitySnapshot().rerunConfigs[3].ActID, archived.actIDs()) {
		t.Error("the running package isn't the original")
	}

	// out of order: they come back in id order
	for _, id := range []uint32{5, 2, 8} {
		if _, err := game.AdminRemoveRerunPackage(ctx, id, false); err != nil {
			t.Fatal(id, err)
		}
	}
	for _, id := range []uint32{8, 2, 5} {
		if _, err := game.AdminAddRerunPackage(ctx, id, AdminRerunEdit{}); err != nil {
			t.Fatal(id, err)
		}
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Fatal("packages put back in another order aren't the original")
	}

	// the last one stays
	for id := uint32(1); id <= 8; id++ {
		if _, err := game.AdminRemoveRerunPackage(ctx, id, false); err != nil {
			t.Fatal(id, err)
		}
	}
	if _, err := game.AdminRemoveRerunPackage(ctx, 9, false); !isRefusal(err) {
		t.Errorf("the last package: %v", err)
	}
	for id := uint32(1); id <= 8; id++ {
		if _, err := game.AdminAddRerunPackage(ctx, id, AdminRerunEdit{}); err != nil {
			t.Fatal(id, err)
		}
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Fatal("the table isn't the original after everything came back")
	}

	// a package that was never in the table needs a name and activities
	if _, err := game.AdminRemoveRerunPackage(ctx, 4, false); err != nil {
		t.Fatal(err)
	}
	os.Remove(statePath)
	name, acts := "新包", []uint32{gmPickActivity(t, activityModeStop)}
	if _, err := game.AdminAddRerunPackage(ctx, 4, AdminRerunEdit{}); !isRefusal(err) {
		t.Errorf("a new package without a name: %v", err)
	}
	pkg, err := game.AdminAddRerunPackage(ctx, 4, AdminRerunEdit{Name: &name, ActIDs: acts})
	if err != nil || pkg.Name != name || len(pkg.Acts) != 1 || pkg.Special {
		t.Fatalf("a new package: %+v %v", pkg, err)
	}
	// and a restart reads it the same
	again, err := readActivityData()
	if err != nil || !slices.Equal(again.rerunConfigs[4].ActID, acts) || again.rerunConfigs[4].Name != name {
		t.Errorf("after a restart: %v %v", again.rerunConfigs[4].ActID, err)
	}
}

func (pkg AdminRerunPackage) actIDs() []uint32 {
	ids := make([]uint32, 0, len(pkg.Acts))
	for _, act := range pkg.Acts {
		ids = append(ids, act.ID)
	}
	return ids
}

func TestRerunPackageInUseNeedsForce(t *testing.T) {
	game, _, now, ctx := gmRerunGame(t)
	player := gmCommander(t, game, 41001, "RerunUser")
	gmPick(t, game, player.ID, 2, 2, now)

	using, err := game.AdminRemoveRerunPackage(ctx, 2, false)
	if !isRefusal(err) || using != 1 {
		t.Fatalf("a package in use: %d %v", using, err)
	}
	if _, ok := activitySnapshot().rerunConfigs[2]; !ok {
		t.Fatal("it was removed anyway")
	}
	config, _ := game.AdminRerunConfig(ctx)
	for _, pkg := range config.Packages {
		if pkg.ID == 2 && (pkg.Picks != 1 || pkg.PicksNow != 1) {
			t.Errorf("picks of package 2: %+v", pkg)
		}
	}
	if config.OpenTimer != 2 || len(config.Timers) != 2 || !config.Enabled || config.ClientPackages != 9 {
		t.Errorf("config header: %+v", config)
	}
	if _, err := game.AdminRemoveRerunPackage(ctx, 2, true); err != nil {
		t.Fatal(err)
	}
	// what a commander picked stays in the history, the package is gone
	if rows := gmPicksOf(t, game, player.ID); len(rows) != 1 {
		t.Errorf("history: %v", rows)
	}
	view, err := game.AdminCommanderReruns(ctx, player.ID)
	if err != nil || view.Current == nil || view.Current.Known {
		t.Errorf("a pick of a removed package: %+v %v", view.Current, err)
	}
}

func TestCommanderRerunAbandonKeepsTheOtherPicks(t *testing.T) {
	game, _, now, ctx := gmRerunGame(t)
	player := gmCommander(t, game, 42001, "Abandon")
	other := gmCommander(t, game, 42002, "Bystander")
	gmPick(t, game, player.ID, 5, 1, now.AddDate(0, -2, 0))
	gmPick(t, game, player.ID, 2, 2, now.Add(-time.Hour))
	gmPick(t, game, other.ID, 2, 2, now.Add(-time.Hour))
	gmPick(t, game, other.ID, 4, 1, now.AddDate(0, -2, 0))

	view, err := game.AdminCommanderReruns(ctx, player.ID)
	if err != nil || view.Current == nil || view.Current.RemasterID != 2 || len(view.Picks) != 2 || !view.Picks[1].Latest || len(view.Picks[1].Acts) == 0 || view.OpenTimer != 2 || view.Timer == nil {
		t.Fatalf("view: %+v %v", view, err)
	}
	// the activities the commander runs now are the latest pick's
	own, err := commanderActivities(ctx, game.DB.Queries, player.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	onlyInTwo := activitySnapshot().rerunConfigs[2].ActID
	for _, id := range activitySnapshot().rerunConfigs[5].ActID {
		onlyInTwo = slices.DeleteFunc(slices.Clone(onlyInTwo), func(act uint32) bool { return act == id })
	}
	if len(onlyInTwo) == 0 {
		t.Fatal("the packages share every activity: the test can't tell them apart")
	}
	if _, running := own[onlyInTwo[0]]; !running {
		t.Fatal("the picked package's activities aren't running")
	}

	change, err := game.AdminAbandonRerun(ctx, player.ID)
	if err != nil || change.Removed != 1 || change.RemasterID != 2 || change.TimerID != 2 || change.Online {
		t.Fatalf("abandon: %+v %v", change, err)
	}
	rows := gmPicksOf(t, game, player.ID)
	if len(rows) != 1 || rows[0].RemasterID != 5 || rows[0].TimerID != 1 {
		t.Errorf("the other picks: %v", rows)
	}
	if len(gmPicksOf(t, game, other.ID)) != 2 {
		t.Error("another commander's picks changed")
	}
	own, _ = commanderActivities(ctx, game.DB.Queries, player.ID, now)
	if _, running := own[onlyInTwo[0]]; running {
		t.Error("the activities of the given-up package still run")
	}
	// the state the client is told: the pick left is the earlier one
	state, err := rerunState(ctx, game.DB.Queries, player.ID)
	if err != nil || state.GetActivityReId() != 5 || !slices.Equal(state.GetFinishReId(), []uint32{5}) {
		t.Errorf("SC_11213 after the abandon: %v %v", state, err)
	}
	// nothing left in the open period
	if _, err := game.AdminAbandonRerun(ctx, player.ID); !isRefusal(err) {
		t.Errorf("a second abandon: %v", err)
	}
	// it can be picked again
	gmPick(t, game, player.ID, 2, 2, now)
	if rows := gmPicksOf(t, game, player.ID); len(rows) != 2 {
		t.Errorf("a new pick: %v", rows)
	}

	// no open period
	data := activitySnapshot()
	data.rerunTimers = map[uint32]rerunTimer{1: data.rerunTimers[1]}
	publishActivities(data)
	if _, err := game.AdminAbandonRerun(ctx, player.ID); !isRefusal(err) {
		t.Errorf("abandon without an open period: %v", err)
	}
	if len(gmPicksOf(t, game, player.ID)) != 2 {
		t.Error("a refused abandon deleted something")
	}
}

func TestCommanderRerunClearHistory(t *testing.T) {
	game, _, now, ctx := gmRerunGame(t)
	player := gmCommander(t, game, 43001, "Clear")
	other := gmCommander(t, game, 43002, "Bystander2")
	gmPick(t, game, player.ID, 5, 1, now.AddDate(0, -2, 0))
	gmPick(t, game, player.ID, 2, 2, now)
	gmPick(t, game, other.ID, 2, 2, now)

	change, err := game.AdminClearRerunHistory(ctx, player.ID)
	if err != nil || change.Removed != 2 {
		t.Fatalf("clear: %+v %v", change, err)
	}
	if len(gmPicksOf(t, game, player.ID)) != 0 || len(gmPicksOf(t, game, other.ID)) != 1 {
		t.Error("the history of the wrong commander was cleared")
	}
	if change, err = game.AdminClearRerunHistory(ctx, player.ID); err != nil || change.Removed != 0 {
		t.Errorf("clearing nothing: %+v %v", change, err)
	}
	if _, err := game.AdminCommanderReruns(ctx, 987654); !isRefusal(err) {
		t.Errorf("a commander nobody has: %v", err)
	}
	if _, err := game.AdminAbandonRerun(ctx, 987654); err == nil {
		t.Error("abandon of a commander nobody has")
	}
}
