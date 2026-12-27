package game

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 14 (2026-12-07): ACTIVITY_TYPE_PT_BUFF (74), the old PT pages.
//
// Where the PT comes from (client, static): ActivityPtData reads the activity's
// data1 as the points and its pt as the player_resource that earns them;
// PlayerResChangeCommand adds every *gain* of that resource to the data1 of each
// running type 74 activity whose activity_event_pt type is 1 (type 2 counts
// what is spent). The page claims thresholds with CS_11202 cmd 1 (one) / cmd 4
// (all up to arg1), like the PT_BUFF_MARK2 pages (activitypt.go) whose points
// live in a virtual item. So the server keeps data1 as the sum of the
// resource's gains while the activity runs for the commander, and answers
// the claims against it.
//
// Done: type 1 rows with no buff selection (buff_group empty), a boss link
// (link_id, the world boss contribution resource) included: the page counts the
// resource's gains the same way. Types 2, 3, 4 and 5 (resource spent, sinkings,
// wins, return skins bought) count what the server sees instead:
// activityptcount.go. Type 6 is the fireworks (activityfirework.go). 补丁 102:
// type 7 is the votes cast in the popularity vote (1110, pt 0: the client never
// adds to it, the server does on each vote taken, activityvote.go). Not done
// (refused as before): cmd 2/5 (no page here converts).
//
// 补丁 88 (2026-12-11, D142): the buff pages (IdolV3PtPage 5308, DOAPtPage
// 50806) count and claim their PT like the others, and train their buffs with
// cmd 3 (ActivityNewPtOPCommand / ActivityPtData): data2_list are the
// target_buff levels trained, data3_list each buff_group's current buff (its
// first one at the start, or the page has nothing to train). cmd 3 arg1 is the
// level CanTrain gives (the first target_buff not trained within level+1),
// arg2 the next buff of a group; the client appends arg1 to data2_list and
// puts arg2 in place of the old buff. A group's last buff gives its
// drop_display. Both lists live in str_data1 (ptBuffLists), as the card
// puzzle does. What the buffs do (battle damage, ship exp, skill time, dorm
// exp: benefit_buff_template) is not applied: a buff alone is out of scope
// (D142), it is listed as 待核.

// ptBuffEligible is the activity_event_pt row of a type 74 activity this
// implements.
func ptBuffEligible(config activityConfig) (eventPtConfig, bool) {
	if config.Type != activityTypePTBuff {
		return eventPtConfig{}, false
	}
	pt, ok := eventPtConfigs[config.ConfigID]
	if !ok || len(pt.Target) == 0 || len(pt.Target) != len(pt.DropClient) {
		return eventPtConfig{}, false
	}
	// 补丁 88: a page with buff groups trains them (ptBuffTrain): they must read
	if hasBuffGroup(pt.BuffGroup) && ptBuffGroups(pt) == nil {
		return eventPtConfig{}, false
	}
	switch pt.Type {
	case ptKindResource, ptKindSpend:
		return pt, pt.PT != 0
	case ptKindKills, ptKindWins:
		return pt, true
	case ptKindSkins:
		return pt, len(ptSkinShops(config)) > 0
	case ptKindFireworkCount:
		// the fireworks unlocked on its firework activity (activityfirework.go)
		return pt, fireworkActOfPT(config) != 0
	case ptKindVotes:
		// 补丁 102: the votes cast in the popularity vote (activityvote.go)
		return pt, true
	}
	return eventPtConfig{}, false
}

func hasBuffGroup(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != `""` && s != "[]" && s != "null"
}

// ptBuffGroups are a buff page's buff_group (each group's buffs, lowest
// first), nil when it has none or they don't read.
func ptBuffGroups(pt eventPtConfig) [][]uint32 {
	if !hasBuffGroup(pt.BuffGroup) {
		return nil
	}
	var groups [][]uint32
	if json.Unmarshal(pt.BuffGroup, &groups) != nil || len(groups) == 0 {
		return nil
	}
	for _, group := range groups {
		if len(group) == 0 || slices.Contains(group, 0) {
			return nil
		}
	}
	return groups
}

// ptBuffTargets are a buff page's target_buff levels, nil when "".
func ptBuffTargets(pt eventPtConfig) []uint32 {
	var levels []uint32
	if json.Unmarshal(pt.TargetBuff, &levels) != nil {
		return nil
	}
	return levels
}

// ptBuffLists are a buff page's data2_list / data3_list, kept in str_data1.
type ptBuffLists struct {
	Trained []uint32 `json:"t,omitempty"` // data2_list: the target_buff levels trained
	Buffs   []uint32 `json:"b,omitempty"` // data3_list: each group's current buff
}

// ptBuffListsOf reads the lists; each group starts at its first buff.
func ptBuffListsOf(groups [][]uint32, state db.CommanderActivity) ptBuffLists {
	var lists ptBuffLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	if len(lists.Buffs) != len(groups) {
		lists.Buffs = make([]uint32, len(groups))
		for i, group := range groups {
			lists.Buffs[i] = group[0]
		}
	}
	return lists
}

func (lists ptBuffLists) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(lists)
	state.StrData1 = string(raw)
}

// ptBuffInfo shows a buff page's lists on the wire instead of the str_data1
// they are kept in.
func ptBuffInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	pt, ok := ptBuffEligible(config)
	groups := ptBuffGroups(pt)
	if !ok || groups == nil {
		return
	}
	lists := ptBuffListsOf(groups, state)
	info.StrData1 = nil
	info.Data2List, info.Data3List = lists.Trained, lists.Buffs
}

// ptBuffLevel is ActivityPtData.level: how many targets, in order, were
// claimed.
func ptBuffLevel(pt eventPtConfig, state db.CommanderActivity) int {
	claimed := slices.Sorted(slices.Values(state.Data1List))
	level := 0
	for level < len(claimed) && level < len(pt.Target) && claimed[level] == pt.Target[level] {
		level++
	}
	return level
}

// ptBuffInTime is ActivityPtData:isInBuffTime: before the buff_time table
// (server time zone), always for "always", never otherwise ("stop", "").
func ptBuffInTime(raw json.RawMessage, now time.Time) bool {
	var word string
	if json.Unmarshal(raw, &word) == nil {
		return word == "always"
	}
	var at [][]int
	if json.Unmarshal(raw, &at) != nil || len(at) != 2 || len(at[0]) != 3 || len(at[1]) != 3 {
		return false
	}
	end := time.Date(at[0][0], time.Month(at[0][1]), at[0][2], at[1][0], at[1][1], at[1][2], 0, gamedata.Zone())
	return now.Before(end)
}

// ptBuffLastDrop is the drop_display of a group's last buff, if any.
func ptBuffLastDrop(pt eventPtConfig, buff uint32) (*protobuf.DROPINFO, bool) {
	var rows []json.RawMessage
	if json.Unmarshal(pt.DropDisplay, &rows) != nil {
		return nil, false
	}
	for _, row := range rows {
		var pair []json.RawMessage
		var id uint32
		var drop []uint32
		if json.Unmarshal(row, &pair) != nil || len(pair) != 2 || json.Unmarshal(pair[0], &id) != nil || json.Unmarshal(pair[1], &drop) != nil {
			continue
		}
		if id == buff && len(drop) == 3 && drop[0] != 0 && drop[1] != 0 && drop[2] != 0 {
			return dropInfo(drop[0], drop[1], drop[2]), true
		}
	}
	return nil, false
}

// ptBuffTrain is cmd 3 of a buff page: within buff_time, arg1 must be the
// level CanTrain gives and arg2 the next buff of one of the groups; it records
// both as the client does and gives the drop of a group's last buff.
func (tx *Tx) ptBuffTrain(config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	pt, ok := ptBuffEligible(config)
	groups := ptBuffGroups(pt)
	level, buff := req.GetArg1(), req.GetArg2()
	if !ok || groups == nil || level == 0 || buff == 0 || !ptBuffInTime(pt.BuffTime, now) {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	lists := ptBuffListsOf(groups, state)
	// CanTrain: the first target_buff not trained yet that is within level+1
	reached, next := ptBuffLevel(pt, state), uint32(0)
	for _, at := range ptBuffTargets(pt) {
		if !slices.Contains(lists.Trained, at) && int(at) <= reached+1 {
			next = at
			break
		}
	}
	if next == 0 || level != next {
		return nil, errRefused
	}
	index, last := -1, false
	for i, group := range groups {
		at := slices.Index(group, lists.Buffs[i])
		if at >= 0 && at+1 < len(group) && group[at+1] == buff {
			index, last = i, at+2 == len(group)
			break
		}
	}
	if index < 0 {
		return nil, errRefused
	}
	lists.Trained = append(lists.Trained, level)
	lists.Buffs[index] = buff
	var awards []*protobuf.DROPINFO
	if drop, ok := ptBuffLastDrop(pt, buff); ok && last {
		awards = append(awards, drop)
	}
	lists.store(&state)
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return nil, err
	}
	if len(awards) > 0 {
		if err := tx.grantDrops(awards); err != nil {
			return nil, err
		}
	}
	return awards, nil
}

// recordPTBuff adds amount of a player_resource gain to the data1 of the type 74
// activities that count it and run for the commander, as the client does
// (PlayerResChangeCommand.UpdateActivity). Called by Tx.AddResource.
func (tx *Tx) recordPTBuff(resourceID, amount uint32) error {
	if amount == 0 {
		return nil
	}
	var ids []uint32
	for id, config := range activitySnapshot().configs {
		if pt, ok := ptBuffEligible(config); ok && pt.Type == ptKindResource && pt.PT == resourceID {
			ids = append(ids, id)
		} else if res, ok := rankResource(config); ok && res == resourceID {
			// a PT / boss ranking counts its resource too (activityrank.go)
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return tx.addActivityPoints(ids, amount)
}

// ptBuffClaim is cmd 1 / cmd 4 of a type 74 PT page: the drop of the threshold
// arg1 (cmd 1) or of every threshold up to it not taken yet (cmd 4), once the
// accumulated points reach it, in one transaction. A locked threshold in the
// range fails the whole request, as the client marks them all taken.
func (tx *Tx) ptBuffClaim(config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	pt, ok := ptBuffEligible(config)
	cmd, limit := req.GetCmd(), req.GetArg1()
	if !ok || (cmd != 1 && cmd != 4) || limit == 0 || !slices.Contains(pt.Target, limit) {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	if state.Data1 < limit {
		return nil, errRefused
	}
	var awards []*protobuf.DROPINFO
	for i, target := range pt.Target {
		if target > limit || (cmd == 1 && target != limit) || slices.Contains(state.Data1List, target) {
			continue
		}
		if i < len(pt.DayUnlock) && pt.DayUnlock[i] > 1 {
			start := time.Unix(int64(state.Data2), 0).In(gamedata.Zone())
			day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
			if state.Data2 == 0 || day.AddDate(0, 0, int(pt.DayUnlock[i])-1).After(now) {
				return nil, errRefused
			}
		}
		drop := pt.DropClient[i]
		if len(drop) != 3 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0 {
			return nil, errRefused
		}
		awards = append(awards, dropInfo(drop[0], drop[1], drop[2]))
		state.Data1List = append(state.Data1List, target)
	}
	if len(awards) == 0 {
		return nil, errRefused
	}
	slices.Sort(state.Data1List)
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return nil, err
	}
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	return awards, nil
}

func (game *Game) ptBuffOperation(ctx context.Context, client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) (err error) {
		if req.GetCmd() == 3 { // 补丁 88: a buff page's training
			reply.AwardList, err = tx.ptBuffTrain(config, req, now)
			return err
		}
		reply.AwardList, err = tx.ptBuffClaim(config, req, now)
		return err
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
