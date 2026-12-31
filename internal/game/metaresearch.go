package game

import (
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// task_meta_data_template subtypes that have their own research conditions.
const (
	metaShipWin       = 180
	metaWorldKill     = 300
	metaWorldWin      = 302
	metaAnalyzeBeacon = 305
	metaFightBeacon   = 306
	metaPortTask      = 308
)

type metaMission struct {
	subType uint32
	level   uint32 // minimum enemy level, exclusive
	group   uint32 // required participating ship group, 0 for any
}

var (
	metaMissions     map[uint32]metaMission
	metaDayExpMax    uint32
	metaDoubleExpMax uint32
)

func loadMetaMissions() error {
	rows, err := gamedata.Table[struct {
		SubType   uint32 `json:"sub_type"`
		TargetID  string `json:"target_id"`
		TargetID2 string `json:"target_id_2"`
	}]("task_meta_data_template")
	if err != nil {
		return err
	}
	gameset, err := gamedata.Gameset()
	if err != nil {
		return err
	}
	metaDayExpMax, metaDoubleExpMax = gameset["meta_skill_exp_max"], gameset["meta_skill_exp_double"]
	if metaDayExpMax == 0 || metaDoubleExpMax == 0 {
		return gamedata.Missing("gameset", "meta_skill_exp_max or meta_skill_exp_double")
	}
	// The CN data uses both "" and "0" for unrestricted targets.
	parse := func(text string) (uint32, error) {
		if text == "" {
			return 0, nil
		}
		value, err := strconv.ParseUint(text, 10, 32)
		return uint32(value), err
	}
	metaMissions = make(map[uint32]metaMission, len(rows))
	for id, row := range rows {
		level, err := parse(row.TargetID)
		if err != nil {
			return gamedata.Missing("task_meta_data_template", "target_id of %d", id)
		}
		group, err := parse(row.TargetID2)
		if err != nil {
			return gamedata.Missing("task_meta_data_template", "target_id_2 of %d", id)
		}
		metaMissions[id] = metaMission{subType: row.SubType, level: level, group: group}
	}
	return nil
}

// Keep research-only events out of the ordinary mission counters. Target is
// the defeated expedition's level for the two group-specific win subtypes.
func (tx *Tx) recordMetaResearch() error {
	events := tx.metaEvents
	for _, event := range tx.events {
		switch event.SubType {
		case TaskSubExercise, TaskSubCommission, TaskSubWin, TaskSubDefeatEnemy:
			if event.TaskID != 0 {
				continue
			}
		case taskSubCurrentBeacon:
			if event.TaskID == currentBeaconAnalysisTask {
				event.SubType = metaAnalyzeBeacon
			} else if event.TaskID == 0 {
				event.SubType = metaFightBeacon
			} else {
				continue
			}
		case 309: // beginOtherWorldBoss: helping with a current beacon
			event.SubType = metaFightBeacon
		default:
			continue
		}
		events = append(events, event)
	}
	if len(events) == 0 {
		return nil
	}
	ids, err := tx.ListStudyingMetaShips(tx.ctx, tx.commanderID)
	if err != nil || len(ids) == 0 {
		return err
	}
	ships, err := tx.loadMetaTactics(ids, metaDay(time.Now()))
	if err != nil {
		return err
	}
	push := &protobuf.SC_63316{}
	for _, ship := range ships {
		info, err := tx.researchMissions(ship, events)
		if err != nil {
			return err
		}
		if info != nil {
			push.SkillInfoList = append(push.SkillInfoList, info)
		}
	}
	if len(push.SkillInfoList) > 0 {
		tx.push(push)
	}
	return nil
}

type metaStudy struct {
	state db.ShipMetaTactic
	skill db.ShipSkill
	done  map[uint32]uint32 // counts are per skill level, not per day
}

// Count one occurrence. A win can match several missions at the same level.
// meta_help: double efficiency requires two completions left. A zero limit
// is repeatable. DoubleExp tracks the bonus half of the doubled experience.
func (s *metaStudy) count(event TaskEvent) bool {
	row, ok := metaSkillTasksByLevel[s.skill.SkillID][s.skill.Level]
	if !ok || s.state.DayExp >= metaDayExpMax {
		return false
	}
	before := s.state.DayExp
	for _, entry := range row.Missions {
		id, limit, gain := entry[0], entry[1], entry[2]
		m := metaMissions[id]
		if m.subType != event.SubType || m.level != 0 && event.Target <= m.level ||
			m.group != 0 && !slices.Contains(event.ShipGroups, m.group) {
			continue
		}
		done := s.done[id]
		if limit != 0 && done >= limit {
			continue
		}
		count := uint32(1)
		if s.state.DoubleExp < metaDoubleExpMax && (limit == 0 || limit-done >= 2) {
			bonus := min(gain, metaDoubleExpMax-s.state.DoubleExp)
			s.state.DoubleExp += bonus
			gain += bonus
			count++
		}
		s.done[id] = done + count
		s.state.DayExp += min(gain, metaDayExpMax-s.state.DayExp)
		if s.state.DayExp == metaDayExpMax {
			break
		}
	}
	if s.state.DayExp == before {
		return false
	}
	level, exp := advanceMetaSkill(s.skill.SkillID, s.skill.Level, s.skill.Exp+(s.state.DayExp-before))
	if level != s.skill.Level {
		clear(s.done)
	}
	s.skill.Level, s.skill.Exp = level, exp
	return true
}

func (tx *Tx) researchMissions(t metaTactics, events []TaskEvent) (*protobuf.SKILL_INFO, error) {
	id := t.state.SkillID
	level := t.skillLevel(id)
	if !t.isResearchSkill(id) || level == 0 || level >= metaSkillMaxLevel(id) || t.state.DayExp >= metaDayExpMax {
		return nil, nil
	}
	rows, err := tx.ListMetaTasks(tx.ctx, t.ship.ID)
	if err != nil {
		return nil, err
	}
	s := metaStudy{state: t.state, done: make(map[uint32]uint32)}
	for _, skill := range t.skills {
		if skill.SkillID == id {
			s.skill = skill
			break
		}
	}
	for _, row := range rows {
		if row.SkillID == id && row.Level == level {
			s.done[row.TaskID] = row.Finished
		}
	}
	for _, event := range events {
		for range event.Count {
			if !s.count(event) {
				break
			}
		}
	}
	added := s.state.DayExp - t.state.DayExp
	if added == 0 {
		return nil, nil
	}
	if err := tx.saveMetaTactics(s.state); err != nil {
		return nil, err
	}
	if err := tx.SetShipSkillExp(tx.ctx, db.SetShipSkillExpParams{
		ShipID: t.ship.ID, SkillID: id, Level: s.skill.Level, Exp: s.skill.Exp,
	}); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.SkillID == id && row.Level == s.skill.Level && row.Finished == s.done[row.TaskID] {
			delete(s.done, row.TaskID)
		}
	}
	for task, finished := range s.done {
		if err := tx.SetMetaTask(tx.ctx, db.SetMetaTaskParams{
			ShipID: t.ship.ID, SkillID: id, TaskID: task, Level: s.skill.Level, Finished: finished,
		}); err != nil {
			return nil, err
		}
	}
	return &protobuf.SKILL_INFO{
		ShipId: proto.Uint32(t.ship.ID), SkillId: proto.Uint32(id), SkillLevel: proto.Uint32(s.skill.Level),
		SkillExp: proto.Uint32(s.skill.Exp), DayExp: proto.Uint32(s.state.DayExp), AddExp: proto.Uint32(added),
	}, nil
}

// The client groups FINISH_TASK by skill, including skills switched away
// from. An older level's rows are obsolete even after a book level-up.
func (tx *Tx) metaTaskProgress(t metaTactics) ([]*protobuf.FINISH_TASK, error) {
	rows, err := tx.ListMetaTasks(tx.ctx, t.ship.ID)
	if err != nil {
		return nil, err
	}
	var out []*protobuf.FINISH_TASK
	for _, row := range rows {
		if !t.isResearchSkill(row.SkillID) || row.Level != t.skillLevel(row.SkillID) {
			continue
		}
		missions := metaSkillTasksByLevel[row.SkillID][row.Level].Missions
		if !slices.ContainsFunc(missions, func(entry [3]uint32) bool { return entry[0] == row.TaskID }) {
			continue
		}
		out = append(out, &protobuf.FINISH_TASK{
			SkillId: proto.Uint32(row.SkillID), TaskId: proto.Uint32(row.TaskID), FinishCnt: proto.Uint32(row.Finished),
		})
	}
	return out, nil
}
