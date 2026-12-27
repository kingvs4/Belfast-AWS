package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// The back-office's Capsule Rerun management, two layers:
//
//   - the packages (activity_re.json): which activities a package runs, the
//     hours each stays after the period, taking one out of the table and
//     putting it back. A change is saved in the file and reloaded in the
//     running server like the activity windows (activitymanage.go).
//   - what one commander picked (commander_remasters): the pick of the open
//     period can be given up, and the whole history cleared apart.
//
// The client is a fixed build: ActivityRemasterProxy.register builds its
// package list from the client's own activity_re (ids 1-9 in 9.7.461), its
// banners and names from there too, and InActTime reads its own
// activity_re_timer. So the server manages the packages the client has:
// activities in them, taking them out and back. A package number the client
// doesn't have gets no entry, so adding one is refused; and the periods
// (activity_re_timer) are shown, not edited: the client's button follows its
// own copy of them.

// clientRerunPackages is how many packages the client has (activity_re.lua
// of 9.7.461: ids 1 to 9).
const clientRerunPackages = 9

// most activities a package may run, and the hours an act_time may hold
const (
	maxRerunActs  = 64
	maxRerunHours = 24 * 400
)

// AdminRerunAct is an activity of a package.
type AdminRerunAct struct {
	ID    uint32 `json:"id"`
	Type  uint32 `json:"type"`
	Name  string `json:"name"`
	Hours int    `json:"hours"` // how long after the period's end it stays (act_time)
	Known bool   `json:"known"` // activity_template has it
	Mode  string `json:"mode"`
	Open  bool   `json:"open"` // it is listed to everybody now, so the package adds nothing
}

// AdminRerunPackage is a row of activity_re.
type AdminRerunPackage struct {
	ID          uint32          `json:"id"`
	Name        string          `json:"name"`
	Special     bool            `json:"special"`
	Removed     bool            `json:"removed"` // taken out of the table by the back-office, kept to put back
	ClientKnown bool            `json:"client_known"`
	Acts        []AdminRerunAct `json:"acts,omitempty"`
	Picks       int64           `json:"picks"`     // commanders that picked it, ever
	PicksNow    int64           `json:"picks_now"` // ... in the period open now
}

// AdminRerunTimer is a row of activity_re_timer.
type AdminRerunTimer struct {
	ID    uint32 `json:"id"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Open  bool   `json:"open"`
}

// AdminRerunConfig is the Capsule Rerun config the server runs.
type AdminRerunConfig struct {
	Enabled        bool                `json:"enabled"` // the region has Capsule Reruns
	Now            int64               `json:"now"`
	Generation     uint64              `json:"generation"`
	OpenTimer      uint32              `json:"open_timer"` // 0 none
	ClientPackages uint32              `json:"client_packages"`
	Timers         []AdminRerunTimer   `json:"timers"`
	Packages       []AdminRerunPackage `json:"packages"`
}

// rerunHours reads act_time's [activity, hours, banner] entries.
func rerunHours(raw json.RawMessage) map[uint32]int {
	var times [][]int
	json.Unmarshal(raw, &times) // "" for the special one
	hours := map[uint32]int{}
	for _, entry := range times {
		if len(entry) >= 2 && entry[0] > 0 {
			hours[uint32(entry[0])] = entry[1]
		}
	}
	return hours
}

func rerunActs(data activityData, ids []uint32, hours map[uint32]int, consts map[uint32]string, now time.Time) []AdminRerunAct {
	acts := make([]AdminRerunAct, 0, len(ids))
	for _, id := range ids {
		act := AdminRerunAct{ID: id, Hours: hours[id]}
		if config, ok := data.configs[id]; ok {
			act.Known, act.Type, act.Name, act.Mode = true, config.Type, activityName(config, consts), windowMode(config.Time)
			act.Open = config.Time.Open(now) || config.Type == activityTypeMilitaryExercise
		}
		acts = append(acts, act)
	}
	return acts
}

// AdminRerunConfig lists the packages (those taken out last), the periods
// and how many commanders picked each package.
func (game *Game) AdminRerunConfig(ctx context.Context) (AdminRerunConfig, error) {
	now := time.Now()
	data := activitySnapshot()
	state, err := readGMState()
	if err != nil {
		return AdminRerunConfig{}, err
	}
	config := AdminRerunConfig{Enabled: data.reruns, Now: now.Unix(), Generation: ActivityGeneration(), ClientPackages: clientRerunPackages, Timers: []AdminRerunTimer{}, Packages: []AdminRerunPackage{}}
	if !data.reruns {
		return config, nil
	}
	config.OpenTimer = data.openRerunTimer(now)
	for _, id := range sortedIDs(data.rerunTimers) {
		window := data.rerunTimers[id].Timer
		config.Timers = append(config.Timers, AdminRerunTimer{ID: id, Start: window.Start.Unix(), End: window.End.Unix(), Open: window.Open(now)})
	}
	consts := activityConstNames()
	picks := func(id uint32) (int64, int64, error) {
		all, err := game.DB.Queries.GMCountRemasterPicks(ctx, id)
		if err != nil {
			return 0, 0, err
		}
		if config.OpenTimer == 0 {
			return all, 0, nil
		}
		current, err := game.DB.Queries.GMCountRemasterPicksAt(ctx, db.GMCountRemasterPicksAtParams{RemasterID: id, TimerID: config.OpenTimer})
		return all, current, err
	}
	for _, id := range sortedIDs(data.rerunConfigs) {
		row := data.rerunConfigs[id]
		pkg := AdminRerunPackage{ID: id, Name: row.Name, Special: row.IsSpecial == 1, ClientKnown: id >= 1 && id <= clientRerunPackages}
		pkg.Acts = rerunActs(data, row.ActID, row.hours, consts, now)
		if pkg.Picks, pkg.PicksNow, err = picks(id); err != nil {
			return config, err
		}
		config.Packages = append(config.Packages, pkg)
	}
	for _, id := range sortedIDs(state.rerunRemoved) {
		var row struct {
			ActID     []uint32        `json:"act_id"`
			ActTime   json.RawMessage `json:"act_time"`
			Name      string          `json:"name"`
			IsSpecial uint32          `json:"is_special"`
		}
		if json.Unmarshal(state.rerunRemoved[id], &row) != nil {
			continue
		}
		pkg := AdminRerunPackage{ID: id, Name: row.Name, Special: row.IsSpecial == 1, Removed: true, ClientKnown: id >= 1 && id <= clientRerunPackages}
		pkg.Acts = rerunActs(data, row.ActID, rerunHours(row.ActTime), consts, now)
		if pkg.Picks, pkg.PicksNow, err = picks(id); err != nil {
			return config, err
		}
		config.Packages = append(config.Packages, pkg)
	}
	return config, nil
}

// AdminRerunEdit is what a change of a package sets: a nil field stays as it is.
type AdminRerunEdit struct {
	Name   *string
	ActIDs []uint32       // the activities it runs
	Hours  map[uint32]int // hours after the period's end, by activity
}

func jsonString(text string) json.RawMessage {
	return json.RawMessage(jsonKey(text))
}

// applyRerunEdit changes a package's row: the members the edit names, the
// rest of the row as it is.
func applyRerunEdit(row *jsonObject, edit AdminRerunEdit, data activityData) error {
	if edit.Name != nil {
		name := strings.TrimSpace(*edit.Name)
		if utf8.RuneCountInString(name) > 60 || strings.ContainsAny(name, "\r\n\t") {
			return adminRefused("名字太长（最多 60 个字）或含换行")
		}
		row.set("name", jsonString(name))
	}
	ids := edit.ActIDs
	if ids == nil && len(edit.Hours) > 0 {
		current, _ := row.get("act_id")
		ids = gamedata.IDs(current)
	}
	if ids == nil {
		return nil
	}
	if len(ids) == 0 || len(ids) > maxRerunActs {
		return adminRefused("一个复刻包要有 1 到 %d 个活动", maxRerunActs)
	}
	seen := map[uint32]bool{}
	for _, id := range ids {
		switch {
		case id == 0:
			return adminRefused("活动 id 不能是 0")
		case seen[id]:
			return adminRefused("活动 %d 重复了", id)
		}
		if _, ok := data.configs[id]; !ok {
			return adminRefused("activity_template 没有活动 %d", id)
		}
		seen[id] = true
	}
	for id, hours := range edit.Hours {
		if !seen[id] {
			return adminRefused("活动 %d 不在这个包里，不能设它的小时数", id)
		}
		if hours < -maxRerunHours || hours > maxRerunHours {
			return adminRefused("活动 %d 的小时数要在 ±%d 之内", id, maxRerunHours)
		}
	}
	idsJSON, _ := json.Marshal(ids)
	timesRaw, _ := row.get("act_time")
	var entries [][]int
	json.Unmarshal(timesRaw, &entries)
	if len(entries) > 0 || len(edit.Hours) > 0 {
		byAct := map[uint32][]int{}
		for _, entry := range entries {
			if len(entry) >= 1 && entry[0] > 0 {
				byAct[uint32(entry[0])] = slices.Clone(entry)
			}
		}
		times := make([][]int, 0, len(ids))
		for _, id := range ids {
			entry := byAct[id]
			if entry == nil {
				entry = []int{int(id), 0, 0}
			}
			for len(entry) < 3 {
				entry = append(entry, 0)
			}
			if hours, ok := edit.Hours[id]; ok {
				entry[1] = hours
			}
			times = append(times, entry)
		}
		timesJSON, _ := json.Marshal(times)
		row.set("act_time", timesJSON)
	}
	row.set("act_id", idsJSON)
	return nil
}

// readRerunFile is activity_re's file as it is on disk, parsed member by member.
func readRerunFile() (*jsonObject, string, error) {
	if !activitySnapshot().reruns {
		return nil, "", adminRefused("这个地区没有复刻（Capsule Rerun）")
	}
	_, path, err := gamedata.RawTable("activity_re")
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	table, err := parseJSONObject(data)
	if err != nil {
		return nil, "", adminRefused("activity_re.json 不是有效的 JSON 对象，拒绝修改：%v", err)
	}
	return table, path, nil
}

// commitRerunTable checks the changed activity_re, writes it with the state
// and has the server use it: the rows must read the way the server's loader
// reads them, none may be lost and one at least is left.
func commitRerunTable(path string, table *jsonObject, prev, next gmState, check func(map[uint32]rerunConfig) error) (map[uint32]rerunConfig, error) {
	data := table.bytes()
	rows, err := gamedata.DecodeTable[rerunConfig]("activity_re", data)
	if err != nil {
		return nil, adminRefused("改后的 activity_re 读不出来，已放弃：%v", err)
	}
	if len(rows) != len(table.members) {
		return nil, adminRefused("改后的 activity_re 有 %d 行读不出来，已放弃", len(table.members)-len(rows))
	}
	if len(rows) == 0 {
		return nil, adminRefused("复刻至少要留一个包")
	}
	if err := check(rows); err != nil {
		return nil, err
	}
	published := activitySnapshot()
	published.rerunConfigs = buildRerunConfigs(rows)
	if err := writeGMState(prev, next); err != nil {
		return nil, err
	}
	if err := writeConfigFile(path, data); err != nil {
		restoreGMState(prev)
		return nil, err
	}
	publishActivities(published)
	return published.rerunConfigs, nil
}

func (game *Game) rerunPackage(ctx context.Context, id uint32) (AdminRerunPackage, error) {
	config, err := game.AdminRerunConfig(ctx)
	if err != nil {
		return AdminRerunPackage{}, err
	}
	for _, pkg := range config.Packages {
		if pkg.ID == id {
			return pkg, nil
		}
	}
	return AdminRerunPackage{}, adminMissing("没有复刻包 %d", id)
}

// AdminEditRerunPackage changes the name and the activities of a package in
// activity_re.json and has the server use it.
func (game *Game) AdminEditRerunPackage(ctx context.Context, id uint32, edit AdminRerunEdit) (AdminRerunPackage, error) {
	gmMu.Lock()
	table, path, err := readRerunFile()
	if err == nil {
		err = game.editRerunPackage(table, path, id, edit)
	}
	gmMu.Unlock()
	if err != nil {
		return AdminRerunPackage{}, err
	}
	return game.rerunPackage(ctx, id)
}

func (game *Game) editRerunPackage(table *jsonObject, path string, id uint32, edit AdminRerunEdit) error {
	at := table.index(idKey(id))
	if at < 0 {
		return adminMissing("复刻包 %d 不在表里（已被移除的请用“恢复”）", id)
	}
	row, err := parseJSONObject(table.members[at].raw)
	if err != nil {
		return adminRefused("复刻包 %d 的配置行不是 JSON 对象", id)
	}
	if err := applyRerunEdit(row, edit, activitySnapshot()); err != nil {
		return err
	}
	table.members[at].raw = row.bytes()
	state, err := readGMState()
	if err != nil {
		return err
	}
	_, err = commitRerunTable(path, table, state, state, func(rows map[uint32]rerunConfig) error {
		if edit.ActIDs != nil && !slices.Equal(rows[id].ActID, edit.ActIDs) {
			return adminRefused("复刻包 %d 改后的活动读成了 %v，已放弃", id, rows[id].ActID)
		}
		return nil
	})
	return err
}

// AdminAddRerunPackage puts a package into the table: one the back-office
// took out (with what the edit sets over it) or, for a package number the
// client has, a new one made from the edit. A package number the client
// doesn't have is refused: it would get no entry.
func (game *Game) AdminAddRerunPackage(ctx context.Context, id uint32, edit AdminRerunEdit) (AdminRerunPackage, error) {
	gmMu.Lock()
	err := game.addRerunPackage(id, edit)
	gmMu.Unlock()
	if err != nil {
		return AdminRerunPackage{}, err
	}
	return game.rerunPackage(ctx, id)
}

func (game *Game) addRerunPackage(id uint32, edit AdminRerunEdit) error {
	if id < 1 || id > clientRerunPackages {
		return adminRefused("客户端 9.7.461 只有 1 到 %d 号复刻包，包号 %d 客户端没有入口也没有名字，新增它不会出现在游戏里；本后台只管理客户端已有的包号", clientRerunPackages, id)
	}
	table, path, err := readRerunFile()
	if err != nil {
		return err
	}
	if table.index(idKey(id)) >= 0 {
		return adminRefused("复刻包 %d 已经在表里（要改活动请用“编辑”）", id)
	}
	state, err := readGMState()
	if err != nil {
		return err
	}
	next := gmState{activityTime: state.activityTime, rerunRemoved: maps.Clone(state.rerunRemoved)}
	var row *jsonObject
	if archived, ok := state.rerunRemoved[id]; ok {
		if row, err = parseJSONObject(archived); err != nil {
			return adminRefused("被移除的复刻包 %d 的备份损坏", id)
		}
		delete(next.rerunRemoved, id)
	} else {
		if edit.Name == nil || len(edit.ActIDs) == 0 {
			return adminRefused("新建复刻包 %d 需要名字和至少一个活动", id)
		}
		row = &jsonObject{}
		for _, member := range [][2]string{{"act_id", "[]"}, {"act_time", `""`}, {"banner", `""`}, {"id", idKey(id)}, {"is_special", "0"}, {"limit_item_id", `""`}, {"link_button_pic", `""`}, {"link_button_text", `""`}, {"name", `""`}} {
			row.members = append(row.members, jsonMember{key: member[0], raw: json.RawMessage(member[1])})
		}
	}
	if err := applyRerunEdit(row, edit, activitySnapshot()); err != nil {
		return err
	}
	// ids ascending, like the table
	at := len(table.members)
	for i, member := range table.members {
		if key, err := strconv.ParseUint(member.key, 10, 32); err == nil && uint32(key) > id {
			at = i
			break
		}
	}
	table.members = slices.Insert(table.members, at, jsonMember{key: idKey(id), raw: row.bytes()})
	_, err = commitRerunTable(path, table, state, next, func(rows map[uint32]rerunConfig) error {
		if _, ok := rows[id]; !ok || len(rows[id].ActID) == 0 {
			return adminRefused("复刻包 %d 加入后读不出来，已放弃", id)
		}
		return nil
	})
	return err
}

// AdminRemoveRerunPackage takes a package out of the table, keeping its row
// to put back. Commanders that picked it in the open period would lose its
// activities, so that takes force.
func (game *Game) AdminRemoveRerunPackage(ctx context.Context, id uint32, force bool) (int64, error) {
	gmMu.Lock()
	defer gmMu.Unlock()
	table, path, err := readRerunFile()
	if err != nil {
		return 0, err
	}
	at := table.index(idKey(id))
	if at < 0 {
		return 0, adminMissing("复刻包 %d 不在表里", id)
	}
	if len(table.members) == 1 {
		return 0, adminRefused("复刻至少要留一个包")
	}
	var using int64
	if timer := activitySnapshot().openRerunTimer(time.Now()); timer != 0 {
		if using, err = game.DB.Queries.GMCountRemasterPicksAt(ctx, db.GMCountRemasterPicksAtParams{RemasterID: id, TimerID: timer}); err != nil {
			return 0, err
		}
	}
	if using > 0 && !force {
		return using, adminRefused("%d 个玩家在当前复刻期选了复刻包 %d，移除后他们下次登录会失去它的活动；确认要移除请带 force", using, id)
	}
	state, err := readGMState()
	if err != nil {
		return 0, err
	}
	next := gmState{activityTime: state.activityTime, rerunRemoved: maps.Clone(state.rerunRemoved)}
	next.rerunRemoved[id] = compactJSON(table.members[at].raw)
	table.members = slices.Delete(table.members, at, at+1)
	_, err = commitRerunTable(path, table, state, next, func(rows map[uint32]rerunConfig) error {
		if _, ok := rows[id]; ok {
			return adminRefused("复刻包 %d 移除后仍在表里，已放弃", id)
		}
		return nil
	})
	return using, err
}

// --- what a commander picked

// AdminRerunPick is a package a commander picked.
type AdminRerunPick struct {
	RemasterID  uint32              `json:"remaster_id"`
	TimerID     uint32              `json:"timer_id"`
	Name        string              `json:"name"`
	ActivatedAt int64               `json:"activated_at"`
	Known       bool                `json:"known"` // the package is in the table now
	Special     bool                `json:"special"`
	Current     bool                `json:"current,omitempty"` // picked in the period open now: what the client shows as running
	Latest      bool                `json:"latest"`            // the last pick: its activities are the ones the commander runs
	Acts        []AdminRerunPickAct `json:"acts,omitempty"`
}

// AdminRerunPickAct is an activity of the latest pick and until when it runs.
type AdminRerunPickAct struct {
	ID      uint32 `json:"id"`
	Name    string `json:"name"`
	Stop    int64  `json:"stop"`
	Running bool   `json:"running"`
}

// AdminCommanderRerun is the Capsule Reruns of a commander.
type AdminCommanderRerun struct {
	Enabled   bool             `json:"enabled"`
	OpenTimer uint32           `json:"open_timer"`
	Timer     *AdminRerunTimer `json:"timer,omitempty"`
	Current   *AdminRerunPick  `json:"current,omitempty"`
	Picks     []AdminRerunPick `json:"picks"`
}

// AdminCommanderReruns is what the commander picked, the open period and the
// pick that is running now.
func (game *Game) AdminCommanderReruns(ctx context.Context, commanderID uint32) (AdminCommanderRerun, error) {
	if _, err := game.DB.Queries.GetCommander(ctx, commanderID); errors.Is(err, sql.ErrNoRows) {
		return AdminCommanderRerun{}, adminMissing("no commander %d", commanderID)
	} else if err != nil {
		return AdminCommanderRerun{}, err
	}
	now := time.Now()
	data := activitySnapshot()
	view := AdminCommanderRerun{Enabled: data.reruns, Picks: []AdminRerunPick{}}
	if !data.reruns {
		return view, nil
	}
	view.OpenTimer = data.openRerunTimer(now)
	if view.OpenTimer != 0 {
		window := data.rerunTimers[view.OpenTimer].Timer
		view.Timer = &AdminRerunTimer{ID: view.OpenTimer, Start: window.Start.Unix(), End: window.End.Unix(), Open: true}
	}
	rows, err := game.DB.Queries.ListRemasters(ctx, commanderID)
	if err != nil {
		return view, err
	}
	consts := activityConstNames()
	for i, row := range rows {
		config, known := data.rerunConfigs[row.RemasterID]
		pick := AdminRerunPick{RemasterID: row.RemasterID, TimerID: row.TimerID, Name: config.Name, ActivatedAt: row.ActivatedAt, Known: known, Special: config.IsSpecial == 1}
		pick.Current = view.OpenTimer != 0 && row.TimerID == view.OpenTimer
		if pick.Latest = i == len(rows)-1; pick.Latest {
			for _, act := range config.ActID {
				stop := data.rerunActivityStops(row.RemasterID, row.TimerID)[act]
				entry := AdminRerunPickAct{ID: act, Stop: lifeUnix(stop), Running: stop.After(now)}
				if activity, ok := data.configs[act]; ok {
					entry.Name = activityName(activity, consts)
				}
				pick.Acts = append(pick.Acts, entry)
			}
		}
		view.Picks = append(view.Picks, pick)
	}
	for i := range view.Picks {
		if view.Picks[i].Current {
			view.Current = &view.Picks[i]
		}
	}
	return view, nil
}

// AdminRerunChange is what a change of a commander's picks did.
type AdminRerunChange struct {
	Removed    int    `json:"removed"`
	RemasterID uint32 `json:"remaster_id"` // abandon: the package given up
	TimerID    uint32 `json:"timer_id"`
	Online     bool   `json:"online"` // the commander was playing: the client got the new state (SC_11213)
}

// AdminAbandonRerun gives up the pick of the period open now: its row is
// deleted, every other pick stays, and the commander playing is told
// (SC_11213) without being kicked. What the activities of the pick stored
// (progress, claims) isn't touched.
func (game *Game) AdminAbandonRerun(ctx context.Context, commanderID uint32) (AdminRerunChange, error) {
	var change AdminRerunChange
	now := time.Now()
	_, err := game.AdminWrite(ctx, commanderID, func(tx *Tx) error {
		data := activitySnapshot()
		if !data.reruns {
			return adminRefused("这个地区没有复刻（Capsule Rerun）")
		}
		timerID := data.openRerunTimer(now)
		if timerID == 0 {
			return adminRefused("现在不在复刻选择期内，没有“当前复刻”可放弃（要清历史请用“清空全部复刻历史”）")
		}
		rows, err := tx.ListRemasters(ctx, commanderID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.TimerID == timerID {
				change.RemasterID = row.RemasterID
			}
		}
		if change.RemasterID == 0 {
			return adminRefused("该玩家在当前复刻期（%d）没有选择复刻", timerID)
		}
		removed, err := tx.GMDeleteCommanderRemasterAtTimer(ctx, db.GMDeleteCommanderRemasterAtTimerParams{CommanderID: commanderID, TimerID: timerID})
		if err != nil {
			return err
		}
		change.Removed, change.TimerID = int(removed), timerID
		state, err := rerunState(ctx, tx.Queries, commanderID)
		if err != nil {
			return err
		}
		tx.push(state)
		return nil
	})
	change.Online = err == nil && game.onlineClient(commanderID) != nil
	return change, err
}

// AdminClearRerunHistory deletes every pick of the commander (not the other
// state of the Remaster system) and tells the commander playing.
func (game *Game) AdminClearRerunHistory(ctx context.Context, commanderID uint32) (AdminRerunChange, error) {
	var change AdminRerunChange
	_, err := game.AdminWrite(ctx, commanderID, func(tx *Tx) error {
		rows, err := tx.ListRemasters(ctx, commanderID)
		if err != nil {
			return err
		}
		change.Removed = len(rows)
		if err := tx.LifeDeleteCommanderRemasters(ctx, commanderID); err != nil {
			return err
		}
		if activitySnapshot().reruns {
			state, err := rerunState(ctx, tx.Queries, commanderID)
			if err != nil {
				return err
			}
			tx.push(state)
		}
		return nil
	})
	change.Online = err == nil && game.onlineClient(commanderID) != nil
	return change, err
}
