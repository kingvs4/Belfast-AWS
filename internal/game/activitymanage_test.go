package game

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/region"
)

// These tests change the activity configs the back-office manages, in a
// temporary data dir (the three tables copied from $BELFAST_DATA, which no
// test writes to) and a temporary database. What they published is put back
// when each one ends.

// timerJSON is a time field of a timer between two moments, in server time.
func gmTimerJSON(start, end time.Time) string {
	clock := func(at time.Time) string {
		at = at.In(gamedata.Zone())
		return fmt.Sprintf("[[%d,%d,%d],[%d,%d,%d]]", at.Year(), int(at.Month()), at.Day(), at.Hour(), at.Minute(), at.Second())
	}
	return `["timer",` + clock(start) + `,` + clock(end) + `]`
}

// gmFixture is a temporary data dir with the activity tables, and the
// activity configs loaded from it. The rerun periods are rewritten: period 1
// ended a month ago, period 2 is running around now.
func gmFixture(t *testing.T) (dir string, now time.Time) {
	t.Helper()
	real := gamedata.Dir()
	if _, err := os.Stat(filepath.Join(real, "CN", "ShareCfg", "activity_template.json")); err != nil {
		t.Fatalf("the CN data (set BELFAST_DATA): %v", err)
	}
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "CN", "ShareCfg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"activity_template", "activity_re"} {
		data, err := os.ReadFile(filepath.Join(real, "CN", "ShareCfg", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "CN", "ShareCfg", name+".json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now = time.Now()
	timers := fmt.Sprintf(`{"1":{"id":1,"is_maintain":1,"timer":%s},"2":{"id":2,"is_maintain":1,"timer":%s}}`,
		gmTimerJSON(now.AddDate(0, -2, 0), now.AddDate(0, -1, 0)), gmTimerJSON(now.Add(-24*time.Hour), now.Add(24*time.Hour)))
	if err := os.WriteFile(filepath.Join(dir, "CN", "ShareCfg", "activity_re_timer.json"), []byte(timers), 0o644); err != nil {
		t.Fatal(err)
	}
	previousRegion := region.Current()
	t.Setenv("BELFAST_DATA", dir)
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	original := activitySnapshot()
	t.Cleanup(func() {
		publishActivities(original)
		region.Set(previousRegion)
	})
	data, err := readActivityData()
	if err != nil {
		t.Fatal(err)
	}
	publishActivities(data)
	return dir, now
}

func gmTableFile(dir, name string) string {
	return filepath.Join(dir, "CN", "ShareCfg", name+".json")
}

func gmRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sameExcept checks two JSON objects have the same members, byte for byte,
// but the ones named by skip.
func gmSameExcept(t *testing.T, before, after []byte, skip ...string) {
	t.Helper()
	a, err := parseJSONObject(before)
	if err != nil {
		t.Fatal(err)
	}
	b, err := parseJSONObject(after)
	if err != nil {
		t.Fatal(err)
	}
	keep := func(object *jsonObject) []jsonMember {
		var members []jsonMember
		for _, member := range object.members {
			if !slices.Contains(skip, member.key) {
				members = append(members, member)
			}
		}
		return members
	}
	left, right := keep(a), keep(b)
	if len(left) != len(right) {
		t.Fatalf("%d members, then %d", len(left), len(right))
	}
	for i := range left {
		if left[i].key != right[i].key || !bytes.Equal(left[i].raw, right[i].raw) {
			t.Fatalf("member %q changed", left[i].key)
		}
	}
}

// rowOf is the row of an activity in a table as bytes.
func gmRowOf(t *testing.T, table []byte, id uint32) []byte {
	t.Helper()
	object, err := parseJSONObject(table)
	if err != nil {
		t.Fatal(err)
	}
	row, ok := object.get(idKey(id))
	if !ok {
		t.Fatalf("no row %d", id)
	}
	return row
}

// pickActivity is the first activity, by id, that has the mode.
func gmPickActivity(t *testing.T, mode string) uint32 {
	t.Helper()
	data := activitySnapshot()
	for _, id := range sortedIDs(data.configs) {
		if windowMode(data.configs[id].Time) == mode && activityNotes[id] == "" && len(activityRerunPackages(data)[id]) == 0 {
			return id
		}
	}
	t.Fatalf("no %s activity in the data", mode)
	return 0
}

func TestTablesComeBackByteForByte(t *testing.T) {
	dir, _ := gmFixture(t)
	for _, name := range []string{"activity_template", "activity_re"} {
		data := gmRead(t, gmTableFile(dir, name))
		object, err := parseJSONObject(data)
		if err != nil {
			t.Fatal(name, err)
		}
		if !bytes.Equal(object.bytes(), data) {
			t.Errorf("%s isn't written back as it was read", name)
		}
	}
	// a trailing newline and the whitespace of a table stay as they are
	object, err := parseJSONObject([]byte("\n{\"1\": {\"a\":1},\"2\":[1, 2]}\n"))
	if err != nil || string(object.bytes()) != "\n{\"1\":{\"a\":1},\"2\":[1, 2]}\n" {
		t.Errorf("whitespace around the object: %q %v", object.bytes(), err)
	}
	if _, err := parseJSONObject([]byte(`{"1":{}} trailing`)); err == nil {
		t.Error("data after the object was accepted")
	}
}

func TestActivityWindowOpenCloseRestore(t *testing.T) {
	dir, _ := gmFixture(t)
	path := gmTableFile(dir, "activity_template")
	original := gmRead(t, path)
	statePath := gamedata.ServerStatePath(gmStateName)
	game := &Game{}

	stopped, timed := gmPickActivity(t, activityModeStop), gmPickActivity(t, activityModeTimer)
	generation := ActivityGeneration()

	// closing what is closed changes nothing, not even the state
	if _, changed, err := game.AdminSetActivityWindow(stopped, ActivityClose); err != nil || changed {
		t.Fatalf("close of a closed one: %v changed=%v", err, changed)
	}
	if ActivityGeneration() != generation || !bytes.Equal(gmRead(t, path), original) {
		t.Fatal("a no-op published or wrote")
	}

	// open: the file, the running tables and the original all follow
	row, changed, err := game.AdminSetActivityWindow(stopped, ActivityOpen)
	if err != nil || !changed || row.Mode != activityModeAlways || !row.Overridden || row.OriginalMode != activityModeStop || !row.Open {
		t.Fatalf("open: %+v changed=%v err=%v", row, changed, err)
	}
	opened := gmRead(t, path)
	gmSameExcept(t, original, opened, idKey(stopped))
	gmSameExcept(t, gmRowOf(t, original, stopped), gmRowOf(t, opened, stopped), "time")
	if string(gmTimeOf(t, opened, stopped)) != `"always"` {
		t.Fatalf("time of the file: %s", gmTimeOf(t, opened, stopped))
	}
	if _, ok := openActivity(stopped, time.Now()); !ok {
		t.Error("the running server doesn't have it open")
	}
	if !slices.ContainsFunc(openActivities(time.Now()), func(c activityConfig) bool { return c.ID == stopped }) {
		t.Error("openActivities doesn't list it")
	}
	if got := string(gmRead(t, statePath)); got != fmt.Sprintf(`{"activity_time":{"%d":"stop"},"rerun_removed":{}}`, stopped) {
		t.Errorf("state file: %s", got)
	}

	// open, close, open again: the original stays the first one
	for _, op := range []string{ActivityClose, ActivityOpen, ActivityClose} {
		if _, _, err := game.AdminSetActivityWindow(stopped, op); err != nil {
			t.Fatal(op, err)
		}
	}
	// a timer: opened, then restored to its own bytes
	if _, _, err := game.AdminSetActivityWindow(timed, ActivityOpen); err != nil {
		t.Fatal(err)
	}
	row, _, err = game.AdminSetActivityWindow(timed, ActivityClose)
	if err != nil || row.OriginalMode != activityModeTimer || !strings.HasPrefix(row.Original, `["timer"`) {
		t.Fatalf("original of a timer: %+v %v", row, err)
	}
	for _, id := range []uint32{timed, stopped} {
		if _, changed, err := game.AdminSetActivityWindow(id, ActivityRestore); err != nil || !changed {
			t.Fatalf("restore %d: %v changed=%v", id, err, changed)
		}
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Fatal("restoring both doesn't give the file back byte for byte")
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an empty state keeps its file: %v", err)
	}
	if activitySnapshot().configs[timed].Time.Raw != string(compactJSON(gmTimeOf(t, original, timed))) {
		t.Error("the running server isn't back on the original rule")
	}
	if _, _, err := game.AdminSetActivityWindow(stopped, ActivityRestore); !isRefusal(err) {
		t.Errorf("restore of one nobody changed: %v", err)
	}

	// a new commander window can be closed and restored, not opened
	newcomer := gmPickActivity(t, activityModeNewUser)
	if _, _, err := game.AdminSetActivityWindow(newcomer, ActivityOpen); !isRefusal(err) {
		t.Errorf("open of a newuser window: %v", err)
	}
	if _, _, err := game.AdminSetActivityWindow(newcomer, ActivityClose); err != nil {
		t.Fatal(err)
	}
	if _, _, err := game.AdminSetActivityWindow(newcomer, ActivityRestore); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Fatal("the newuser window didn't come back")
	}
	if _, _, err := game.AdminSetActivityWindow(4294967295, ActivityOpen); !isRefusal(err) {
		t.Errorf("an activity nobody has: %v", err)
	}
	if _, _, err := game.AdminSetActivityWindow(stopped, "toggle"); !isRefusal(err) {
		t.Errorf("an operation nobody knows: %v", err)
	}
}

func gmTimeOf(t *testing.T, table []byte, id uint32) []byte {
	t.Helper()
	row, err := parseJSONObject(gmRowOf(t, table, id))
	if err != nil {
		t.Fatal(err)
	}
	value, _ := row.get("time")
	return value
}

func isRefusal(err error) bool {
	_, ok := AdminRefusal(err)
	return ok
}

func TestActivityWindowFailuresChangeNothing(t *testing.T) {
	dir, _ := gmFixture(t)
	path := gmTableFile(dir, "activity_template")
	statePath := gamedata.ServerStatePath(gmStateName)
	original := gmRead(t, path)
	game := &Game{}
	stopped := gmPickActivity(t, activityModeStop)
	before := activitySnapshot()
	generation := ActivityGeneration()

	unchanged := func(what string) {
		t.Helper()
		if !bytes.Equal(gmRead(t, path), original) {
			t.Errorf("%s: the table was written", what)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: a state file was left (%v)", what, err)
		}
		if ActivityGeneration() != generation || len(activitySnapshot().configs) != len(before.configs) || activitySnapshot().configs[stopped].Time.Raw != before.configs[stopped].Time.Raw {
			t.Errorf("%s: the running config changed", what)
		}
	}

	// the table can't be written
	realWrite := writeConfigFile
	t.Cleanup(func() { writeConfigFile = realWrite })
	writeConfigFile = func(path string, data []byte) error {
		if strings.HasSuffix(path, "activity_template.json") {
			return errors.New("disk full")
		}
		return realWrite(path, data)
	}
	if _, _, err := game.AdminSetActivityWindow(stopped, ActivityOpen); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("a failed write: %v", err)
	}
	unchanged("failed table write")
	writeConfigFile = realWrite

	// a damaged state file is never overwritten
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte(`{"activity_time": nope`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := game.AdminSetActivityWindow(stopped, ActivityOpen); !isRefusal(err) {
		t.Fatalf("damaged state: %v", err)
	}
	if got := gmRead(t, statePath); string(got) != `{"activity_time": nope` {
		t.Errorf("the damaged state was rewritten: %s", got)
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Error("the table was written with a damaged state")
	}
	os.Remove(statePath)

	// a table that doesn't read is refused whole
	if err := os.WriteFile(path, []byte(`{"1":{"id":1,"time":"always"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := game.AdminSetActivityWindow(stopped, ActivityOpen); !isRefusal(err) {
		t.Fatalf("a damaged table: %v", err)
	}
	if string(gmRead(t, path)) != `{"1":{"id":1,"time":"always"` {
		t.Error("the damaged table was rewritten")
	}
	if _, err := game.AdminReloadActivities(); err == nil {
		t.Fatal("a damaged table was reloaded")
	}
	if ActivityGeneration() != generation || activitySnapshot().configs[stopped].Time.Raw != before.configs[stopped].Time.Raw {
		t.Error("a reload that failed changed the running config")
	}
}

func TestReloadTakesWhatTheFilesHold(t *testing.T) {
	dir, now := gmFixture(t)
	game := &Game{}
	stopped := gmPickActivity(t, activityModeStop)
	if _, ok := openActivity(stopped, now); ok {
		t.Fatal("already open")
	}
	// a hand edit of the file, then a reload
	path := gmTableFile(dir, "activity_template")
	table, err := parseJSONObject(gmRead(t, path))
	if err != nil {
		t.Fatal(err)
	}
	at := table.index(idKey(stopped))
	row, _ := parseJSONObject(table.members[at].raw)
	row.set("time", json.RawMessage(`"always"`))
	table.members[at].raw = row.bytes()
	if err := os.WriteFile(path, table.bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := openActivity(stopped, now); ok {
		t.Fatal("open before the reload")
	}
	before := ActivityGeneration()
	result, err := game.AdminReloadActivities()
	if err != nil {
		t.Fatal(err)
	}
	if result.ChangedWindows != 1 || result.Generation != before+1 || result.Activities != len(activitySnapshot().configs) {
		t.Errorf("reload result: %+v", result)
	}
	if _, ok := openActivity(stopped, now); !ok {
		t.Error("open after the reload")
	}
	// the tasks derived from the table are the table's: one set
	data := activitySnapshot()
	rebuilt, tasks, _ := buildActivityTable(gmCloneRows(data.configs))
	if len(tasks) != len(data.taskActivities) || len(rebuilt) != len(data.configs) {
		t.Error("the derived task activities aren't the table's")
	}
	// the schedule screen's cache follows the generation
	if ActivityGeneration() == before {
		t.Error("no generation published")
	}
}

func gmCloneRows(rows map[uint32]activityConfig) map[uint32]activityConfig {
	out := make(map[uint32]activityConfig, len(rows))
	for id, row := range rows {
		out[id] = row
	}
	return out
}

func TestGlobalActivityList(t *testing.T) {
	gmFixture(t)
	store, err := db.Open(filepath.Join(t.TempDir(), "synthetic-only.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	game := &Game{DB: store}
	ctx := context.Background()

	all, err := game.AdminActivities(ctx, AdminActivityQuery{Limit: maxActivityPage})
	if err != nil {
		t.Fatal(err)
	}
	data := activitySnapshot()
	if all.All != len(data.configs) || all.Total != len(data.configs) || len(all.Items) != min(maxActivityPage, len(data.configs)) {
		t.Fatalf("list sizes: all=%d total=%d items=%d table=%d", all.All, all.Total, len(all.Items), len(data.configs))
	}
	if !slices.IsSortedFunc(all.Items, func(a, b AdminActivityRow) int { return int(a.ID) - int(b.ID) }) {
		t.Error("not sorted by id")
	}
	// the pages tile the whole table
	var seen int
	for offset := 0; offset < all.Total; offset += 100 {
		page, err := game.AdminActivities(ctx, AdminActivityQuery{Offset: offset, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		seen += len(page.Items)
	}
	if seen != all.Total {
		t.Errorf("pages hold %d of %d", seen, all.Total)
	}
	// filters
	stopped := gmPickActivity(t, activityModeStop)
	kind := data.configs[stopped].Type
	byType, _ := game.AdminActivities(ctx, AdminActivityQuery{Type: &kind, Limit: maxActivityPage})
	for _, row := range byType.Items {
		if row.Type != kind {
			t.Fatalf("type filter: %+v", row)
		}
	}
	byID, _ := game.AdminActivities(ctx, AdminActivityQuery{Search: idKey(stopped)})
	if !slices.ContainsFunc(byID.Items, func(row AdminActivityRow) bool { return row.ID == stopped }) {
		t.Error("search by id")
	}
	open, _ := game.AdminActivities(ctx, AdminActivityQuery{OpenOnly: true, Limit: maxActivityPage})
	for _, row := range open.Items {
		if !row.Open {
			t.Fatalf("open filter: %+v", row)
		}
	}
	if open.Total != all.OpenNow {
		t.Errorf("open count %d, filter %d", all.OpenNow, open.Total)
	}
	reruns, _ := game.AdminActivities(ctx, AdminActivityQuery{RerunOnly: true, Limit: maxActivityPage})
	if reruns.Total == 0 {
		t.Error("no activity in a rerun package")
	}
	for _, row := range reruns.Items {
		if len(row.Reruns) == 0 {
			t.Fatalf("rerun filter: %+v", row)
		}
	}
	// a change shows as changed, with the rule it had
	if _, _, err := game.AdminSetActivityWindow(stopped, ActivityOpen); err != nil {
		t.Fatal(err)
	}
	changed, _ := game.AdminActivities(ctx, AdminActivityQuery{ChangedOnly: true})
	if changed.Total != 1 || changed.Items[0].ID != stopped || changed.Items[0].Original != `"stop"` || changed.Changed != 1 {
		t.Errorf("changed filter: %+v", changed)
	}
	if limited, _ := game.AdminActivities(ctx, AdminActivityQuery{Limit: 100000}); len(limited.Items) > maxActivityPage {
		t.Error("the page limit isn't kept")
	}
	// per commander
	commander, err := store.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 33333, Name: "ListTest", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	mine, err := game.AdminActivities(ctx, AdminActivityQuery{Search: idKey(stopped), Commander: commander.ID})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range mine.Items {
		if row.ID == stopped {
			found = true
			if row.Player == nil || !row.Player.Running || row.Player.Source != "global" {
				t.Errorf("per commander: %+v", row)
			}
		}
	}
	if !found {
		t.Error("the activity isn't in a commander's list")
	}
	if _, err := game.AdminActivities(ctx, AdminActivityQuery{Commander: 987654}); !isRefusal(err) {
		t.Errorf("a commander nobody has: %v", err)
	}
}

// TestSnapshotsAreConsistentWhileReloading reads the activity tables from
// many goroutines while others publish and reload: every snapshot is one
// publication (a request never sees a new activity table with the old
// reruns) and the published tables are never written (no concurrent map
// access, which the runtime would stop on).
func TestSnapshotsAreConsistentWhileReloading(t *testing.T) {
	dir, _ := gmFixture(t)
	game := &Game{}
	stopped := gmPickActivity(t, activityModeStop)
	path := gmTableFile(dir, "activity_template")
	original := gmRead(t, path)

	// publications that tell which one they are
	mark := func(n uint32) activityData {
		data := activitySnapshot()
		configs := gmCloneRows(data.configs)
		config := configs[stopped]
		config.Type = n
		configs[stopped] = config
		reruns := map[uint32]rerunConfig{}
		for id, pkg := range data.rerunConfigs {
			reruns[id] = pkg
		}
		pkg := reruns[2]
		pkg.IsSpecial = n
		reruns[2] = pkg
		data.configs, data.rerunConfigs = configs, reruns
		return data
	}
	versions := []activityData{mark(7001), mark(7002), mark(7003)}

	var stop atomic.Bool
	var wg sync.WaitGroup
	var torn, reads atomic.Int64
	for range 8 {
		wg.Go(func() {
			for !stop.Load() {
				data := activitySnapshot()
				if data.configs[stopped].Type > 7000 && data.configs[stopped].Type != data.rerunConfigs[2].IsSpecial {
					torn.Add(1)
				}
				// the readers the server runs
				openActivities(time.Now())
				data.openRerunTimer(time.Now())
				rerunActivityStops(2, 2)
				isNewServerTask(1)
				openTaskActivities(time.Now())
				reads.Add(1)
			}
		})
	}
	// publications and reloads from the files meanwhile
	wg.Go(func() {
		for i := 0; !stop.Load(); i++ {
			publishActivities(versions[i%len(versions)])
		}
	})
	for round := range 40 {
		if _, err := game.AdminReloadActivities(); err != nil {
			t.Fatal(err)
		}
		op := ActivityOpen
		if round%2 == 1 {
			op = ActivityClose
		}
		if _, _, err := game.AdminSetActivityWindow(stopped, op); err != nil {
			t.Fatal(err)
		}
	}
	stop.Store(true)
	wg.Wait()
	if torn.Load() != 0 {
		t.Fatalf("%d snapshots mixed two publications (of %d reads)", torn.Load(), reads.Load())
	}
	if reads.Load() == 0 {
		t.Fatal("nothing was read")
	}
	// settle: the file decides
	if _, _, err := game.AdminSetActivityWindow(stopped, ActivityRestore); err != nil && !isRefusal(err) {
		t.Fatal(err)
	}
	if !bytes.Equal(gmRead(t, path), original) {
		t.Error("the table doesn't come back after the concurrent changes")
	}
}

// TestConcurrentSavesDontOverwriteEachOther changes many activities at once:
// each save reads the file inside the lock, so every change is in the file.
func TestConcurrentSavesDontOverwriteEachOther(t *testing.T) {
	dir, _ := gmFixture(t)
	game := &Game{}
	data := activitySnapshot()
	var ids []uint32
	for _, id := range sortedIDs(data.configs) {
		if windowMode(data.configs[id].Time) == activityModeStop && len(ids) < 24 {
			ids = append(ids, id)
		}
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			if _, _, err := game.AdminSetActivityWindow(id, ActivityOpen); err != nil {
				t.Error(id, err)
			}
		})
	}
	wg.Wait()
	table := gmRead(t, gmTableFile(dir, "activity_template"))
	for _, id := range ids {
		if string(gmTimeOf(t, table, id)) != `"always"` {
			t.Errorf("activity %d lost its change", id)
		}
		if activitySnapshot().configs[id].Time.Raw != `"always"` {
			t.Errorf("activity %d isn't open in the running server", id)
		}
	}
	state, err := readGMState()
	if err != nil || len(state.activityTime) != len(ids) {
		t.Errorf("state: %d of %d (%v)", len(state.activityTime), len(ids), err)
	}
	// and a restart reads the same
	again, err := readActivityData()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if again.configs[id].Time.Raw != `"always"` {
			t.Errorf("a restart loses %d", id)
		}
	}
}

// TestReloadMovesTheDerivedTaskTablesWithTheTable: the list of the task
// activities the tasks read is part of the same publication as the table, so
// opening a task activity from the back-office is what the task code sees at
// once, not only the activity list.
func TestReloadMovesTheDerivedTaskTablesWithTheTable(t *testing.T) {
	gmFixture(t)
	game := &Game{}
	now := time.Now()
	var id uint32
	data := activitySnapshot()
	for _, key := range sortedIDs(data.configs) {
		config := data.configs[key]
		if taskActivityTypes[config.Type] && windowMode(config.Time) == activityModeStop && len(config.tasks) > 0 && activityNotes[key] == "" {
			id = key
			break
		}
	}
	if id == 0 {
		t.Fatal("no stopped task activity in the data")
	}
	seen := func() (inTasks, inList bool) {
		snapshot := activitySnapshot()
		for _, config := range snapshot.taskActivities {
			if config.ID == id {
				inTasks = config.Time.Always
			}
		}
		for _, activity := range openTaskActivities(now) {
			inList = inList || activity.id == id
		}
		return inTasks, inList
	}
	if inTasks, inList := seen(); inTasks || inList {
		t.Fatalf("already running: %v %v", inTasks, inList)
	}
	if _, _, err := game.AdminSetActivityWindow(id, ActivityOpen); err != nil {
		t.Fatal(err)
	}
	if inTasks, inList := seen(); !inTasks || !inList {
		t.Errorf("after opening, the task tables have it: copy %v, running list %v", inTasks, inList)
	}
	if got := activitySnapshot().configs[id].tasks; len(got) == 0 {
		t.Error("the task list of the row is lost")
	}
	if _, _, err := game.AdminSetActivityWindow(id, ActivityRestore); err != nil {
		t.Fatal(err)
	}
	if inTasks, inList := seen(); inTasks || inList {
		t.Errorf("after restoring, the task tables still have it: %v %v", inTasks, inList)
	}
	// a reload takes the same path
	if _, err := game.AdminReloadActivities(); err != nil {
		t.Fatal(err)
	}
	if inTasks, inList := seen(); inTasks || inList {
		t.Errorf("after a reload: %v %v", inTasks, inList)
	}
}
