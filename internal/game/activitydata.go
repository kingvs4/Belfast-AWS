package game

import (
	"cmp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ggmolly/belfast/internal/gamedata"
)

// The activity configs (activity_template, activity_re, activity_re_timer and
// what is derived from them) can be reloaded while the server runs, from the
// back-office (see activitymanage.go). They are published, not mutated: a
// reload reads, parses, checks and builds the new tables outside the lock, and
// then swaps every variable below in one critical section. Nothing writes
// into a published table. A request reads them through activitySnapshot, once
// per operation, so it sees one consistent set (never a new activity_template
// with the old reruns), and reads the tables without holding a lock.
//
// The variables keep their names and types (taskdata.go, rerun.go,
// newserver_tasks.go): the tests that pin an activity's window write them
// directly, which is fine while nothing else runs.

var (
	activityMu  sync.RWMutex
	activityGen atomic.Uint64
)

// activityData is one consistent set of the activity configs.
type activityData struct {
	configs         map[uint32]activityConfig // activity_template, by id
	taskActivities  []activityConfig          // the rows of taskActivityTypes
	newServerOwners map[uint32]bool           // the tasks of the new server task activities
	rerunConfigs    map[uint32]rerunConfig    // activity_re
	rerunTimers     map[uint32]rerunTimer     // activity_re_timer
	reruns          bool                      // the region has Capsule Reruns
}

// activitySnapshot is the activity configs now. The tables it holds are never
// written again: a reload publishes new ones.
func activitySnapshot() activityData {
	activityMu.RLock()
	defer activityMu.RUnlock()
	return activityData{
		configs:         activityConfigs,
		taskActivities:  taskActivities,
		newServerOwners: newServerTaskOwners,
		rerunConfigs:    rerunConfigs,
		rerunTimers:     rerunTimers,
		reruns:          reruns,
	}
}

// publishActivities replaces every activity table at once.
func publishActivities(data activityData) {
	activityMu.Lock()
	defer activityMu.Unlock()
	activityConfigs, taskActivities, newServerTaskOwners = data.configs, data.taskActivities, data.newServerOwners
	rerunConfigs, rerunTimers, reruns = data.rerunConfigs, data.rerunTimers, data.reruns
	activityGen.Add(1)
}

// publishActivityTable replaces the tables of activity_template.
func publishActivityTable(configs map[uint32]activityConfig, tasks []activityConfig, owners map[uint32]bool) {
	activityMu.Lock()
	defer activityMu.Unlock()
	activityConfigs, taskActivities, newServerTaskOwners = configs, tasks, owners
	activityGen.Add(1)
}

// publishRerunTable replaces the tables of the Capsule Reruns.
func publishRerunTable(configs map[uint32]rerunConfig, timers map[uint32]rerunTimer, on bool) {
	activityMu.Lock()
	defer activityMu.Unlock()
	rerunConfigs, rerunTimers, reruns = configs, timers, on
	activityGen.Add(1)
}

// ActivityGeneration counts the publications of the activity configs, for
// what caches something read from them.
func ActivityGeneration() uint64 {
	return activityGen.Load()
}

// buildActivityTable reads what the rows of activity_template give besides
// themselves: their task lists, the task activities and the tasks of the new
// server activities. It owns rows (it is the table just read) and returns it.
func buildActivityTable(rows map[uint32]activityConfig) (map[uint32]activityConfig, []activityConfig, map[uint32]bool) {
	var tasks []activityConfig
	owners := map[uint32]bool{}
	for id, config := range rows {
		if config.Type == activityTypeNewServerTasks {
			config.tasks = gamedata.IDs(config.ConfigData)
			rows[id] = config
			for _, task := range config.tasks {
				owners[task] = true
			}
		}
		if !taskActivityTypes[config.Type] && config.Type != activityTypeTaskList {
			continue
		}
		config.tasks = gamedata.IDs(config.ConfigData)
		if config.Type == activityTypeHotspring2 {
			config.tasks = springTaskIDs(config) // activityspring.go
		}
		rows[id] = config
		if taskActivityTypes[config.Type] {
			tasks = append(tasks, config)
		}
	}
	slices.SortFunc(tasks, func(a, b activityConfig) int { return cmp.Compare(a.ID, b.ID) })
	return rows, tasks, owners
}

// openRerunTimer is ActivityRemasterProxy:InActTime: the period running at
// now, 0 when none.
func (data activityData) openRerunTimer(now time.Time) uint32 {
	var open uint32
	for id, timer := range data.rerunTimers {
		if timer.Timer.Open(now) && (open == 0 || id < open) {
			open = id
		}
	}
	return open
}

// rerunActivityStops are rerun id's activities picked in period timerID and
// when each ends: the period's end, moved by its act_time hours.
func (data activityData) rerunActivityStops(id, timerID uint32) map[uint32]time.Time {
	config, ok := data.rerunConfigs[id]
	timer, okTimer := data.rerunTimers[timerID]
	if !ok || !okTimer || timer.Timer.End.IsZero() {
		return nil
	}
	stops := make(map[uint32]time.Time, len(config.ActID))
	for _, act := range config.ActID {
		if rerunWithheld[act] {
			continue
		}
		stops[act] = timer.Timer.End.Add(time.Duration(config.hours[act]) * time.Hour)
	}
	return stops
}
