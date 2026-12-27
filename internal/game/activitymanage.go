package game

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ggmolly/belfast/internal/gamedata"
)

// The back-office's global activity management (internal/admin/area_gm.go):
// which activities run for everybody, and the hot reload of the activity
// configs. It is not the per-commander activity editing (admin_activities.go).
//
// A change edits the table the server reads, activity_template.json, in
// place: only the "time" member of the one row, every other member, row and
// byte stays as the file had it (jsonobject.go). The time the activity had
// before the back-office touched it is kept in the state file next to the
// tables (.gm_state.json, in <region>/server), so "restore" gives the real
// rule back and never turns a timer into always or stop for good.
//
// Order of a change, all of it under gmMu: read the file, build the new
// bytes, decode them with the loader the server starts with, build the new
// tables, and only then write the state, the table (both atomically) and
// publish the tables (activitydata.go). A failure before the publish leaves
// the file and the running config as they were.

// writeConfigFile saves a table or the state: atomically, so a failed write
// leaves the old file. A variable for the tests to make it fail.
var writeConfigFile = gamedata.WriteFileAtomic

// gmMu serializes the changes of the activity configs: each reads the files
// again inside it, so two saves at once can't overwrite each other.
var gmMu sync.Mutex

const gmStateName = ".gm_state.json"

// gmState is what the back-office remembers of its changes.
type gmState struct {
	// activityTime is the time member (as JSON) activity ids had before the
	// back-office changed them; "null" for a row that had none
	activityTime map[uint32]json.RawMessage
	// rerunRemoved are the activity_re rows taken out of the table, whole
	rerunRemoved map[uint32]json.RawMessage
	// file is the state file as read, nil when there was none
	file []byte
}

func readGMState() (gmState, error) {
	state := gmState{activityTime: map[uint32]json.RawMessage{}, rerunRemoved: map[uint32]json.RawMessage{}}
	data, err := os.ReadFile(gamedata.ServerStatePath(gmStateName))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	state.file = data
	damaged := adminRefused("后台状态文件 %s 损坏，已拒绝继续修改（避免丢失原始时间规则）；请检查或备份后删除它", gamedata.ServerStatePath(gmStateName))
	top, err := parseJSONObject(data)
	if err != nil {
		return state, damaged
	}
	for name, into := range map[string]map[uint32]json.RawMessage{"activity_time": state.activityTime, "rerun_removed": state.rerunRemoved} {
		raw, ok := top.get(name)
		if !ok {
			continue
		}
		part, err := parseJSONObject(raw)
		if err != nil {
			return state, damaged
		}
		for _, member := range part.members {
			id, err := strconv.ParseUint(member.key, 10, 32)
			if err != nil {
				return state, damaged
			}
			into[uint32(id)] = compactJSON(member.raw)
		}
	}
	return state, nil
}

// bytes is the state as the file holds it: compact, ids ascending.
func (state gmState) bytes() []byte {
	var buffer bytes.Buffer
	write := func(part map[uint32]json.RawMessage) {
		buffer.WriteByte('{')
		for i, id := range sortedIDs(part) {
			if i > 0 {
				buffer.WriteByte(',')
			}
			buffer.WriteString(`"` + idKey(id) + `":`)
			buffer.Write(part[id])
		}
		buffer.WriteByte('}')
	}
	buffer.WriteString(`{"activity_time":`)
	write(state.activityTime)
	buffer.WriteString(`,"rerun_removed":`)
	write(state.rerunRemoved)
	buffer.WriteByte('}')
	return buffer.Bytes()
}

func sortedIDs[V any](m map[uint32]V) []uint32 {
	ids := make([]uint32, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// writeGMState saves next, over prev (what readGMState gave). An empty
// state removes the file.
func writeGMState(prev, next gmState) error {
	path := gamedata.ServerStatePath(gmStateName)
	if len(next.activityTime) == 0 && len(next.rerunRemoved) == 0 {
		if prev.file == nil {
			return nil
		}
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data := next.bytes()
	if bytes.Equal(data, prev.file) {
		return nil
	}
	return writeConfigFile(path, data)
}

// restoreGMState puts prev back after a write that followed it failed.
func restoreGMState(prev gmState) {
	path := gamedata.ServerStatePath(gmStateName)
	if prev.file == nil {
		os.Remove(path)
		return
	}
	writeConfigFile(path, prev.file)
}

// --- the activity list

// What a window's rule is, AdminActivityRow.Mode.
const (
	activityModeAlways  = "always"  // open for everybody
	activityModeStop    = "stop"    // closed for everybody
	activityModeTimer   = "timer"   // open between two dates
	activityModeNewUser = "newuser" // open for each commander from their registration
	activityModeOther   = "other"   // a rule the server doesn't open (olduser...)
)

func windowMode(window gamedata.Window) string {
	switch {
	case window.NewUser != nil:
		return activityModeNewUser
	case window.Always:
		return activityModeAlways
	case !window.Start.IsZero():
		return activityModeTimer
	case window.Raw == `"stop"`:
		return activityModeStop
	}
	return activityModeOther
}

// activityNotes are what the pages say of the activities that don't work
// when opened: opening an activity only lists it, it doesn't add what it
// plays with.
var activityNotes = map[uint32]string{
	51401: "建造池：服务端没有实现 type 1，开启会让建造页的按钮全部失效",
	51406: "任务 23888 客户端和服务端都没有配置，开启后登录会弹“缺少任务配置，id:23888”",
	51407: "PT 排行：开着也不显示内容",
}

// AdminActivityPlayer is what an activity is for one commander: the global
// window isn't all of it, a rerun, a permanent activity or a new commander
// window runs activities of their own.
type AdminActivityPlayer struct {
	Running bool   `json:"running"`
	Stop    uint32 `json:"stop"`   // 0 never
	Source  string `json:"source"` // global, own
}

// AdminActivityRow is one activity_template row as the activity management
// lists it.
type AdminActivityRow struct {
	ID           uint32               `json:"id"`
	Type         uint32               `json:"type"`
	Name         string               `json:"name"`
	Mark         string               `json:"mark"`
	Shown        bool                 `json:"shown"`
	Mode         string               `json:"mode"`     // activityMode*
	Time         string               `json:"time"`     // the time member, compact JSON
	Original     string               `json:"original"` // the time before the back-office changed it, Time when it didn't
	OriginalMode string               `json:"original_mode"`
	Overridden   bool                 `json:"overridden"`
	Start        int64                `json:"start"`     // the timer, 0 without one
	End          int64                `json:"end"`       // the timer, 0 without one
	Open         bool                 `json:"open"`      // it is listed to everybody now
	TypeOpen     bool                 `json:"type_open"` // it is listed whatever its window says (the exercise)
	Reruns       []uint32             `json:"reruns"`
	Note         string               `json:"note"`
	Player       *AdminActivityPlayer `json:"player,omitempty"`
}

// AdminActivityType is how many activities a type has.
type AdminActivityType struct {
	Type  uint32 `json:"type"`
	Count int    `json:"count"`
}

// AdminActivityQuery filters the list.
type AdminActivityQuery struct {
	Search      string
	Type        *uint32
	Mode        string
	OpenOnly    bool
	RerunOnly   bool
	ChangedOnly bool
	Offset      int
	Limit       int
	Commander   uint32 // 0: no commander
}

// AdminActivityList is a page of the activities and what the whole table has.
type AdminActivityList struct {
	Now        int64               `json:"now"`
	Generation uint64              `json:"generation"`
	Total      int                 `json:"total"` // the rows of the filter
	All        int                 `json:"all"`   // every row
	OpenNow    int                 `json:"open_now"`
	Changed    int                 `json:"changed"` // the rows the back-office changed
	Types      []AdminActivityType `json:"types"`
	Reruns     bool                `json:"reruns"`
	Items      []AdminActivityRow  `json:"items"`
}

// maxActivityPage is the most rows one request lists.
const maxActivityPage = 500

type activityLabelCache struct {
	sync.Mutex
	generation uint64
	dir        string
	names      map[uint32]string
}

var activityLabels activityLabelCache

// activityConstNames are the names activity_const gives the activities (its
// first key by name), read once per publication.
func activityConstNames() map[uint32]string {
	activityLabels.Lock()
	defer activityLabels.Unlock()
	generation, dir := ActivityGeneration(), gamedata.RegionDir()
	if activityLabels.names != nil && activityLabels.generation == generation && activityLabels.dir == dir {
		return activityLabels.names
	}
	names := map[uint32]string{}
	if raw, _, err := gamedata.RawTable("activity_const"); err == nil {
		var consts map[string]struct {
			ActID uint32 `json:"act_id"`
		}
		if json.Unmarshal(raw, &consts) == nil {
			for name, row := range consts {
				if row.ActID != 0 && (names[row.ActID] == "" || name < names[row.ActID]) {
					names[row.ActID] = name
				}
			}
		}
	}
	activityLabels.generation, activityLabels.dir, activityLabels.names = generation, dir, names
	return names
}

// rawText is a table value as text: a string as it is, a number or any
// other JSON as written, "" for null or nothing.
func rawText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	text = string(compactJSON(raw))
	if text == "null" {
		return ""
	}
	return text
}

// activityName is what the pages call an activity: its activity_const key,
// else its page's class, else its title image.
func activityName(config activityConfig, consts map[uint32]string) string {
	var page struct {
		ClassName string `json:"class_name"`
	}
	json.Unmarshal(config.PageInfo, &page)
	return cmp.Or(consts[config.ID], page.ClassName, rawText(config.TitleResTag))
}

// activityRerunPackages are the Capsule Rerun packages each activity is in.
func activityRerunPackages(data activityData) map[uint32][]uint32 {
	packages := map[uint32][]uint32{}
	for _, id := range sortedIDs(data.rerunConfigs) {
		for _, act := range data.rerunConfigs[id].ActID {
			packages[act] = append(packages[act], id)
		}
	}
	return packages
}

func buildActivityRow(config activityConfig, state gmState, consts map[uint32]string, packages map[uint32][]uint32, now time.Time) AdminActivityRow {
	row := AdminActivityRow{
		ID: config.ID, Type: config.Type, Name: activityName(config, consts), Mark: rawText(config.Mark),
		Shown: rawText(config.IsShow) != "" && rawText(config.IsShow) != "0",
		Mode:  windowMode(config.Time), Time: config.Time.Raw,
		Reruns: packages[config.ID], Note: activityNotes[config.ID],
	}
	row.Original, row.OriginalMode = row.Time, row.Mode
	if original, ok := state.activityTime[config.ID]; ok {
		var window gamedata.Window
		window.UnmarshalJSON(original)
		row.Overridden, row.Original, row.OriginalMode = true, rawOriginal(original), windowMode(window)
	}
	if !config.Time.Start.IsZero() {
		row.Start, row.End = config.Time.Start.Unix(), config.Time.End.Unix()
	}
	if row.Reruns == nil {
		row.Reruns = []uint32{}
	}
	row.TypeOpen = config.Type == activityTypeMilitaryExercise
	row.Open = config.Time.Open(now) || row.TypeOpen
	return row
}

func rawOriginal(raw json.RawMessage) string {
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// AdminActivities lists the activity_template rows the filter keeps, a page
// of them, with what the whole table has.
func (game *Game) AdminActivities(ctx context.Context, query AdminActivityQuery) (AdminActivityList, error) {
	now := time.Now()
	data := activitySnapshot()
	state, err := readGMState()
	if err != nil {
		return AdminActivityList{}, err
	}
	var own map[uint32]uint32
	if query.Commander != 0 {
		if _, err := game.DB.Queries.GetCommander(ctx, query.Commander); errors.Is(err, sql.ErrNoRows) {
			return AdminActivityList{}, adminMissing("no commander %d", query.Commander)
		} else if err != nil {
			return AdminActivityList{}, err
		}
		if own, err = commanderActivities(ctx, game.DB.Queries, query.Commander, now); err != nil {
			return AdminActivityList{}, err
		}
	}
	consts, packages := activityConstNames(), activityRerunPackages(data)
	list := AdminActivityList{Now: now.Unix(), Generation: ActivityGeneration(), All: len(data.configs), Reruns: data.reruns, Items: []AdminActivityRow{}}
	types := map[uint32]int{}
	search := strings.ToLower(strings.TrimSpace(query.Search))
	var matched []AdminActivityRow
	for _, id := range sortedIDs(data.configs) {
		row := buildActivityRow(data.configs[id], state, consts, packages, now)
		types[row.Type]++
		if row.Open {
			list.OpenNow++
		}
		if row.Overridden {
			list.Changed++
		}
		switch {
		case query.Type != nil && row.Type != *query.Type,
			query.Mode != "" && row.Mode != query.Mode,
			query.OpenOnly && !row.Open,
			query.RerunOnly && len(row.Reruns) == 0,
			query.ChangedOnly && !row.Overridden:
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(strings.Join([]string{idKey(row.ID), row.Name, row.Mark, idKey(row.Type)}, "\n")), search) {
			continue
		}
		if query.Commander != 0 {
			player := &AdminActivityPlayer{Running: row.Open, Source: "global"}
			if stop, mine := own[row.ID]; mine && !row.Open {
				player.Running, player.Stop, player.Source = true, stop, "own"
			}
			row.Player = player
		}
		matched = append(matched, row)
	}
	for _, kind := range sortedIDs(types) {
		list.Types = append(list.Types, AdminActivityType{Type: kind, Count: types[kind]})
	}
	list.Total = len(matched)
	limit := query.Limit
	if limit <= 0 || limit > maxActivityPage {
		limit = 100
	}
	offset := min(max(query.Offset, 0), len(matched))
	list.Items = append(list.Items, matched[offset:min(offset+limit, len(matched))]...)
	return list, nil
}

// --- changing a window

// The operations of AdminSetActivityWindow.
const (
	ActivityOpen    = "open"    // always
	ActivityClose   = "close"   // stop
	ActivityRestore = "restore" // the rule it had before the back-office
)

// readActivityFile is activity_template's file as it is on disk (its
// whitespace stays), parsed member by member.
func readActivityFile() (*jsonObject, string, error) {
	_, path, err := gamedata.RawTable("activity_template")
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	table, err := parseJSONObject(data)
	if err != nil {
		return nil, "", adminRefused("activity_template.json 不是有效的 JSON 对象，拒绝修改：%v", err)
	}
	return table, path, nil
}

// AdminSetActivityWindow opens (always), closes (stop) or restores the
// global time rule of an activity, saves it in activity_template.json and
// has the running server use it. The bool is whether anything changed.
func (game *Game) AdminSetActivityWindow(id uint32, op string) (AdminActivityRow, bool, error) {
	gmMu.Lock()
	defer gmMu.Unlock()
	table, path, err := readActivityFile()
	if err != nil {
		return AdminActivityRow{}, false, err
	}
	// the file as it is, which has to load before and after the change
	before, err := gamedata.DecodeTable[activityConfig]("activity_template", table.bytes())
	if err != nil {
		return AdminActivityRow{}, false, adminRefused("当前的 activity_template 读不出来，拒绝修改：%v", err)
	}
	at := table.index(idKey(id))
	if at < 0 {
		return AdminActivityRow{}, false, adminMissing("没有活动 %d", id)
	}
	row, err := parseJSONObject(table.members[at].raw)
	if err != nil {
		return AdminActivityRow{}, false, adminRefused("活动 %d 的配置行不是 JSON 对象", id)
	}
	state, err := readGMState()
	if err != nil {
		return AdminActivityRow{}, false, err
	}
	next := gmState{activityTime: maps.Clone(state.activityTime), rerunRemoved: maps.Clone(state.rerunRemoved)}
	currentRaw, hasTime := row.get("time")
	current := string(compactJSON(currentRaw))
	if !hasTime {
		current = "null"
	}
	var window gamedata.Window
	window.UnmarshalJSON([]byte(current))

	var target string // the new time member
	switch op {
	case ActivityOpen:
		if window.NewUser != nil {
			return AdminActivityRow{}, false, adminRefused("活动 %d 是新服/新玩家专属窗口（newuser），按每个玩家的注册时间生效；全局开启会破坏它的规则。要关闭请用“关闭”，要还原请用“恢复原规则”", id)
		}
		target = `"always"`
	case ActivityClose:
		target = `"stop"`
	case ActivityRestore:
		original, ok := state.activityTime[id]
		if !ok {
			return AdminActivityRow{}, false, adminRefused("活动 %d 的时间规则没有被后台改过，无需恢复", id)
		}
		target = string(original)
		delete(next.activityTime, id)
	default:
		return AdminActivityRow{}, false, badOp(op)
	}
	if op != ActivityRestore {
		if _, kept := next.activityTime[id]; !kept && current != target {
			next.activityTime[id] = json.RawMessage(current)
		}
	}
	if current == target && len(next.activityTime) == len(state.activityTime) {
		return buildActivityRow(activitySnapshot().configs[id], state, activityConstNames(), activityRerunPackages(activitySnapshot()), time.Now()), false, nil
	}

	if target == "null" {
		row.remove("time")
	} else {
		row.set("time", json.RawMessage(target))
	}
	table.members[at].raw = row.bytes()
	newData := table.bytes()

	// the new file must load the way the server's own loader reads it, with
	// every row it had and the row as asked
	rows, err := gamedata.DecodeTable[activityConfig]("activity_template", newData)
	if err != nil {
		return AdminActivityRow{}, false, adminRefused("改后的 activity_template 读不出来，已放弃：%v", err)
	}
	if len(rows) != len(before) {
		return AdminActivityRow{}, false, adminRefused("改后的 activity_template 会丢掉 %d 行，已放弃", len(before)-len(rows))
	}
	if err := checkWindow(rows[id], op, target); err != nil {
		return AdminActivityRow{}, false, err
	}
	published := activitySnapshot()
	published.configs, published.taskActivities, published.newServerOwners = buildActivityTable(rows)

	if err := writeGMState(state, next); err != nil {
		return AdminActivityRow{}, false, err
	}
	if err := writeConfigFile(path, newData); err != nil {
		restoreGMState(state)
		return AdminActivityRow{}, false, err
	}
	publishActivities(published)
	return buildActivityRow(published.configs[id], next, activityConstNames(), activityRerunPackages(published), time.Now()), true, nil
}

func badOp(op string) error {
	return adminRefused("不认识的操作 %q（open、close、restore）", op)
}

// checkWindow is whether the decoded row has the rule the operation means.
func checkWindow(config activityConfig, op, target string) error {
	window := config.Time
	switch {
	case op == ActivityOpen && !window.Always,
		op == ActivityClose && windowMode(window) != activityModeStop:
		return adminRefused("活动 %d 改后的时间规则读成了 %s，已放弃", config.ID, window.Raw)
	}
	if op == ActivityRestore && window.Raw != string(compactJSON([]byte(target))) && target != "null" {
		return adminRefused("活动 %d 恢复后的时间规则读成了 %s，已放弃", config.ID, window.Raw)
	}
	return nil
}

// --- the hot reload

// AdminReload is what a reload found.
type AdminReload struct {
	Generation uint64 `json:"generation"`
	Activities int    `json:"activities"`
	TaskActs   int    `json:"task_activities"`
	Packages   int    `json:"packages"`
	Timers     int    `json:"timers"`
	Reruns     bool   `json:"reruns"`
	// what differs from the tables that were running
	ChangedWindows  int `json:"changed_windows"`
	ChangedPackages int `json:"changed_packages"`
}

// readActivityData reads and builds every activity table from the files, as
// loadTaskData and loadRerunData do at startup.
func readActivityData() (activityData, error) {
	rows, err := gamedata.Table[activityConfig]("activity_template")
	if err != nil {
		return activityData{}, err
	}
	var data activityData
	data.configs, data.taskActivities, data.newServerOwners = buildActivityTable(rows)
	var configs map[uint32]rerunConfig
	var timers map[uint32]rerunTimer
	on, err := gamedata.Feature(
		gamedata.Load("activity_re", &configs),
		gamedata.Load("activity_re_timer", &timers),
	)
	if err != nil {
		return activityData{}, err
	}
	data.reruns = on
	if on {
		if len(configs) == 0 || len(timers) == 0 {
			return activityData{}, adminRefused("activity_re / activity_re_timer 没有可用的行，已放弃重载")
		}
		data.rerunConfigs, data.rerunTimers = buildRerunConfigs(configs), timers
	}
	return data, nil
}

// AdminReloadActivities reads activity_template, activity_re and
// activity_re_timer again and has the server use them without a restart.
// What is read is checked before anything is replaced: a table that doesn't
// read leaves the config running as it was.
func (game *Game) AdminReloadActivities() (AdminReload, error) {
	gmMu.Lock()
	defer gmMu.Unlock()
	before := activitySnapshot()
	data, err := readActivityData()
	if err != nil {
		if refusal, ok := AdminRefusal(err); ok {
			return AdminReload{}, refusal
		}
		return AdminReload{}, adminRefused("重载失败，服务端继续用原来的配置：%v", err)
	}
	result := AdminReload{Activities: len(data.configs), TaskActs: len(data.taskActivities), Packages: len(data.rerunConfigs), Timers: len(data.rerunTimers), Reruns: data.reruns}
	for id, config := range data.configs {
		if old, ok := before.configs[id]; !ok || old.Time.Raw != config.Time.Raw || old.Type != config.Type {
			result.ChangedWindows++
		}
	}
	for id, config := range data.rerunConfigs {
		old, ok := before.rerunConfigs[id]
		if !ok || !slices.Equal(old.ActID, config.ActID) || string(old.ActTime) != string(config.ActTime) {
			result.ChangedPackages++
		}
	}
	publishActivities(data)
	result.Generation = ActivityGeneration()
	return result, nil
}
