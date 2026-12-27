package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// A pending battle pins the map/fleet state until settlement or whole-sortie
// cancellation. Even an expired receipt is not permission to silently replace
// the map; begin can renew an expired receipt, or the player can retreat.
func refusePendingCampaignBattle(ctx context.Context, q *db.Queries, commander uint32) error {
	_, err := q.CampaignBattleBeginning(ctx, commander)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return errRefused
}

func (tx *Tx) beginCampaignBattle(req *protobuf.CS_40001, ships map[uint32]db.Ship) error {
	session, err := loadChapter(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return err
	}
	if session == nil {
		return errRefused
	}
	active := session.groupForShips(req.GetShipIdList())
	if active == nil || session.cellForGroup(active, req.GetData()) == nil {
		return errRefused
	}
	seen := map[uint32]bool{}
	for _, id := range req.GetShipIdList() {
		ship, owned := ships[id]
		if !owned || seen[id] || shipTeam(ship) == teamSubmarine || !slices.ContainsFunc(active.ShipList,
			func(s *protobuf.SHIPINCHAPTER_P13) bool { return s.GetId() == id && s.GetHpRant() > 0 }) {
			return errRefused
		}
		seen[id] = true
	}
	previous, err := tx.CampaignBattleBeginning(tx.ctx, tx.commanderID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := time.Now().Unix()
	if err == nil && previous.ChapterID == session.info.GetId() && previous.StartedAt >= now-1800 {
		// Quitting from pause sends no finish. A new start for the same
		// enemy and surface fleet implies a retry. cellForGroup checked the
		// fleet's current position, and moving would have cleared the receipt.
		if previous.ExpeditionID != req.GetData() {
			return errRefused
		}
		var previousShips []uint32
		if err := json.Unmarshal(previous.ShipIDs, &previousShips); err != nil || len(previousShips) != len(seen) {
			return errRefused
		}
		for _, id := range previousShips {
			if !seen[id] {
				return errRefused
			}
			delete(seen, id)
		}
	}
	ids, err := json.Marshal(req.GetShipIdList())
	if err != nil {
		return err
	}
	return tx.SaveCampaignBattleBeginning(tx.ctx, tx.commanderID, db.CampaignBattleBeginning{
		ChapterID: session.info.GetId(), ExpeditionID: req.GetData(), StartedAt: now, ShipIDs: ids})
}

func validateCampaignFinish(session *chapterSession, active *protobuf.GROUPINCHAPTER_P13, begun db.CampaignBattleBeginning, ids []uint32, req *protobuf.CS_40003) error {
	if session == nil || active == nil || begun.ChapterID != session.info.GetId() ||
		begun.ExpeditionID != req.GetData() || begun.StartedAt < time.Now().Unix()-1800 {
		return errRefused
	}
	seen := make(map[uint32]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return errRefused
		}
		seen[id] = true
	}
	for _, stat := range req.GetStatistics() {
		if slices.ContainsFunc(active.ShipList, func(s *protobuf.SHIPINCHAPTER_P13) bool { return s.GetId() == stat.GetShipId() }) &&
			!seen[stat.GetShipId()] {
			return errRefused
		}
	}
	return nil
}

// checkSortieSubmarines validates regular-fleet submarine teams separately
// from checkEliteFleet, which deliberately drops SelectFleet teams when saving
// the hard-mode formation cache. These are deployed teams, not that cache.
func checkSortieSubmarines(ctx context.Context, q *db.Queries, commander uint32, template *chapterTemplate, fleet *protobuf.FLEET_INFO) ([]*protobuf.TEAM_INFO, error) {
	var ids []uint32
	for _, teams := range [][]*protobuf.TEAM_INFO{fleet.GetMainTeam(), fleet.GetSubmarineTeam()} {
		for _, team := range teams {
			ids = append(ids, team.GetShipList()...)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) {
		return nil, errRefused
	}
	ships, err := shipsByID(ctx, q, commander, ids)
	if err != nil {
		return nil, err
	}
	for _, team := range fleet.GetMainTeam() {
		counts := map[string]int{}
		for _, id := range team.GetShipList() {
			ship, ok := ships[id]
			if !ok || ship.State != 0 || shipTeam(ship) == teamSubmarine || shipTeam(ship) == "" {
				return nil, errRefused
			}
			counts[shipTeam(ship)]++
		}
		if counts[teamMain] > teamShipMax || counts[teamVanguard] > teamShipMax {
			return nil, errRefused
		}
	}
	if uint32(len(slices.DeleteFunc(slices.Clone(fleet.GetMainTeam()), func(t *protobuf.TEAM_INFO) bool { return len(t.GetShipList()) == 0 }))) > template.groupNum {
		return nil, errRefused
	}
	var teams []*protobuf.TEAM_INFO
	seen := map[uint32]bool{}
	for _, team := range fleet.GetSubmarineTeam() {
		if len(team.GetShipList()) == 0 {
			continue
		}
		if uint32(len(teams)) >= template.submarineNum || len(team.GetShipList()) > teamShipMax ||
			seen[team.GetId()] || template.fleetType == chapterSelectFleet && (team.GetId() < 11 || team.GetId() > 14) {
			return nil, errRefused
		}
		seen[team.GetId()] = true
		if template.fleetType == chapterSelectFleet {
			rows, err := q.ListFleetShips(ctx, commander)
			if err != nil {
				return nil, err
			}
			var saved []uint32
			for _, row := range rows {
				if row.FleetID == team.GetId() {
					saved = append(saved, row.ShipID)
				}
			}
			if !slices.Equal(saved, team.GetShipList()) {
				return nil, errRefused
			}
		}
		for _, id := range team.GetShipList() {
			ship, ok := ships[id]
			if !ok || shipTeam(ship) != teamSubmarine || ship.State != 0 {
				return nil, errRefused
			}
		}
		teams = append(teams, team)
	}
	if err := checkTeamMeowfficers(ctx, q, commander, append(slices.Clone(fleet.GetMainTeam()), teams...), false); err != nil {
		return nil, err
	}
	return teams, nil
}

// addChapterSubmarines supplies every required GROUPINCHAPTER_P13 field. The
// submarine start cell is chapter_template's AttachBorn_Sub (16), not (0,0).
// Fleet ammo is the sum of the submarines' ship_data_statistics.ammo.
func addChapterSubmarines(info *protobuf.CURRENTCHAPTERINFO, template *chapterTemplate, teams []*protobuf.TEAM_INFO, ships map[uint32]db.Ship, bonuses map[uint32]submarineEquipmentBonus) error {
	var starts []chapterGrid
	for _, cell := range template.grids {
		if cell.kind == 16 && cell.walkable {
			starts = append(starts, cell)
		}
	}
	if len(teams) > 0 && len(starts) == 0 {
		return errRefused
	}
	for i, team := range teams {
		cell := starts[min(i, len(starts)-1)]
		id := team.GetId()
		if id == 0 {
			id = uint32(11 + i)
		}
		ammo := template.ammoSubmarine
		group := &protobuf.GROUPINCHAPTER_P13{
			Id: proto.Uint32(id), Pos: cellPos(cell.row, cell.column),
			StepCount: proto.Uint32(0), StartPos: cellPos(cell.row, cell.column),
			MoveStepDown: proto.Uint32(0), KillCount: proto.Uint32(0),
			FleetId: proto.Uint32(team.GetId()), VisionLv: proto.Uint32(0),
			CommanderList: teamMeowfficers(team),
		}
		for _, id := range team.GetShipList() {
			ship := ships[id]
			ammo = uint32(min(uint64(ammo)+uint64(shipStatistics[ship.TemplateID].Ammo)+uint64(bonuses[id].Ammo),uint64(^uint32(0))))
			group.ShipList = append(group.ShipList, &protobuf.SHIPINCHAPTER_P13{Id: proto.Uint32(id), HpRant: proto.Uint32(fullHP)})
		}
		group.Bullet = proto.Uint32(ammo)
		info.SubmarineGroupList = append(info.SubmarineGroupList, group)
		info.InitShipCount = proto.Uint32(info.GetInitShipCount() + uint32(len(group.ShipList)))
	}
	return nil
}

// scenarioStatGroups only accepts live deployed ships: the active surface
// group plus a deployed submarine group when its ammo and hunting range allow
// support. It also rejects duplicate stats (otherwise EXP could be doubled).
func (session *chapterSession) scenarioStatGroups(active *protobuf.GROUPINCHAPTER_P13, stats []*protobuf.STATISTICSINFO, ships map[uint32]db.Ship, bonuses map[uint32]submarineEquipmentBonus) ([]*protobuf.GROUPINCHAPTER_P13, map[uint32]db.Ship, error) {
	if active == nil || len(stats) == 0 {
		return nil, nil, errRefused
	}
	allowed := map[uint32]*protobuf.GROUPINCHAPTER_P13{}
	for _, ship := range active.ShipList {
		if ship.GetHpRant() > 0 {
			allowed[ship.GetId()] = active
		}
	}
	for _, group := range session.info.SubmarineGroupList {
		if group.GetBullet() == 0 || !submarineInRange(group, active.GetPos(), ships, bonuses) {
			continue
		}
		for _, ship := range group.ShipList {
			if ship.GetHpRant() > 0 {
				allowed[ship.GetId()] = group
			}
		}
	}
	seen := map[uint32]bool{}
	participated := map[uint32]db.Ship{}
	var subs []*protobuf.GROUPINCHAPTER_P13
	surface := false
	for _, stat := range stats {
		id := stat.GetShipId()
		group, ok := allowed[id]
		ship, owned := ships[id]
		if !ok || !owned || seen[id] || stat.GetHpRest() > fullHP {
			return nil, nil, errRefused
		}
		seen[id] = true
		if group == active {
			surface = true
		} else {
			participated[id] = ship
			if !slices.Contains(subs, group) {
				subs = append(subs, group)
			}
		}
	}
	if !surface {
		return nil, nil, errRefused
	}
	return subs, participated, nil
}

func submarineInRange(group *protobuf.GROUPINCHAPTER_P13, pos *protobuf.CHAPTERCELLPOS_P13, ships map[uint32]db.Ship, bonuses map[uint32]submarineEquipmentBonus) bool {
	for _, deployed := range group.ShipList {
		if deployed.GetHpRant() == 0 {
			continue
		}
		ship, ok := ships[deployed.GetId()]
		if !ok {
			continue
		}
		stat := shipStatistics[ship.TemplateID]
		levelCount:=min(uint64(max(stat.HuntingRangeLevel,1))+uint64(bonuses[ship.ID].HuntingLevel),uint64(len(stat.HuntingRange)))
		for _, level := range stat.HuntingRange[:int(levelCount)] {
			for _, offset := range level {
				if int64(group.GetStartPos().GetRow())+int64(offset[0]) == int64(pos.GetRow()) &&
					int64(group.GetStartPos().GetColumn())+int64(offset[1]) == int64(pos.GetColumn()) {
					return true
				}
			}
		}
		// Hunting range is determined by the first living submarine (flagship).
		return false
	}
	return false
}

// Only proven equip_parameters ammo/hunting_lv are included here. Skill
// benefits and fleet-cat tactic skills require their own reviewed tables.
type submarineEquipmentBonus struct {
	Ammo,HuntingLevel uint32
}

var equipSubmarineBonuses map[uint32]submarineEquipmentBonus

func chapterSubmarineEquipment(ctx context.Context,q *db.Queries,commander uint32,ships map[uint32]db.Ship) (map[uint32]submarineEquipmentBonus,error) {
	bonuses:=map[uint32]submarineEquipmentBonus{}
	for id,ship:=range ships {
		if shipTeam(ship)!=teamSubmarine{continue}
		equips,err:=shipEquipments(ctx,q,commander,id)
		if err!=nil{return nil,err}
		slots:=make([]uint32,shipEquipSlots)
		for index,equip:=range equips {
			row,ok:=equipTemplates[equip.EquipID]
			if !ok{continue}
			if row.Type==0 && row.Base!=0{row=equipTemplates[row.Base]}
			template:=ownableShips[ship.TemplateID]
			if !slices.Contains(template.slotTypes(uint32(index+1)),row.Type) || slices.Contains(row.ShipTypeForbidden,template.Type){continue}
			slots[index]=equip.EquipID
		}
		var total submarineEquipmentBonus
		for _,equip:=range activeEquipments(slots) {
			bonus:=equipSubmarineBonuses[equip]
			total.Ammo=uint32(min(uint64(total.Ammo)+uint64(bonus.Ammo),uint64(^uint32(0))))
			total.HuntingLevel=uint32(min(uint64(total.HuntingLevel)+uint64(bonus.HuntingLevel),uint64(^uint32(0))))
		}
		bonuses[id]=total
	}
	return bonuses,nil
}