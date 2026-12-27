package game

import (
	"context"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// dropTypeMetaPt is DROP_TYPE_META_PT (const.lua): Sync Points, id a META
// ship group (ship_strengthen_meta), added to its MetaPTData by the client
// (Drop's DROP_TYPE_META_PT case, model/vo/drop.lua).
const dropTypeMetaPt = 22

// metaTypePt is MetaCharacterConst.Meta_Type_Act_PT: a META ship recruited
// with Sync Points from the META Showdown (MetaProgress:isPtType).
const metaTypePt = 1

// ship_strengthen_meta row: target is the Sync Point ladder (MetaPTData
// targets), award_display the reward of each step ([type, id, count]),
// repair_<attr> the ship_meta_repair rows of each Rigging Fortification
// attribute in order (MetaCharacterAttr items).
type metaShipConfig struct {
	Type          uint32     `json:"type"`
	Target        []uint32   `json:"target"`
	AwardDisplay  [][]uint32 `json:"award_display"`
	RepairCannon  []uint32   `json:"repair_cannon"`
	RepairTorpedo []uint32   `json:"repair_torpedo"`
	RepairAir     []uint32   `json:"repair_air"`
	RepairReload  []uint32   `json:"repair_reload"`
}

// repairs are the repair_<attr> lists of MetaCharacterConst.REPAIR_ATTRS.
func (config metaShipConfig) repairs() [4][]uint32 {
	return [4][]uint32{config.RepairCannon, config.RepairTorpedo, config.RepairAir, config.RepairReload}
}

var metaShips map[uint32]metaShipConfig

// addMetaPt gives count Sync Points of a META ship group.
func (tx *Tx) addMetaPt(group, count uint32) error {
	return tx.AddMetaPt(tx.ctx, db.AddMetaPtParams{CommanderID: tx.commanderID, GroupID: group, Pt: count})
}

// handleMetaPTData answers MetaPTDataRequestCommand (CS_34001, sent after
// login with the Sync Point groups of the current META Showdown and the
// Dossier Analysis): each group's Sync Points and the ladder targets whose
// reward was taken (MetaPTData:initFromServerData reads the claimed steps as
// the sorted fetch_list matching the targets in order). As captured, a
// group without any has pt 0 and no fetch_list.
func (game *Game) handleMetaPTData(client *connection.Client, req *protobuf.CS_34001) error {
	ctx := context.Background()
	pts, err := game.DB.ListMetaPts(ctx, client.CommanderID)
	if err != nil {
		return err
	}
	awards, err := game.DB.ListMetaPtAwards(ctx, client.CommanderID)
	if err != nil {
		return err
	}
	reply := &protobuf.SC_34002{}
	for _, group := range req.GetGroupId() {
		// setAllProgressPTData asserts every group is a META ship
		if _, ok := metaShips[group]; !ok {
			continue
		}
		info := &protobuf.META_SHIP_INFO{GroupId: proto.Uint32(group), Pt: proto.Uint32(0)}
		if i := slices.IndexFunc(pts, func(row db.MetaPt) bool { return row.GroupID == group }); i >= 0 {
			info.Pt = proto.Uint32(pts[i].Pt)
		}
		for _, award := range awards {
			if award.GroupID == group {
				info.FetchList = append(info.FetchList, award.Target)
			}
		}
		reply.MetaShipList = append(reply.MetaShipList, info)
	}
	return client.Send(reply)
}

// ship_transform.exclusive_item is a character's crystal. The itemid in
// ship_strengthen_meta describes the Sync Point display instead.
type metaShipTransform struct {
	ExclusiveItem [][]uint32 `json:"exclusive_item"`
	CommonItem    [][]uint32 `json:"common_item"`
}

var metaShipTransforms map[uint32]metaShipTransform

// grantMetaPTDrops leaves the original ship entries in SC_34004. The client
// matches them against the new ships in SC_12042, then DropTrans credits a
// crystal locally for each remaining entry. Only the actual hull gets pushed.
func (tx *Tx) grantMetaPTDrops(group uint32, drops []*protobuf.DROPINFO) error {
	first := slices.IndexFunc(drops, func(d *protobuf.DROPINFO) bool { return d.GetType() == dropTypeShip })
	if first < 0 {
		return tx.grantDrops(drops)
	}

	// Use the current dock, including limit-broken templates, not the archive.
	owned, err := tx.AdminMetaShipTemplates(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	var template uint32
	for _, id := range owned {
		if shipGroup(id) != group {
			continue
		}
		// DISTINCT collapses old copies at the same stage. Different
		// stages have ambiguous remaining costs.
		if template != 0 {
			return errRefused
		}
		template = id
	}

	start := 0
	for i := first; i < len(drops); i++ {
		drop := drops[i]
		if drop.GetType() != dropTypeShip {
			continue
		}
		if drop.GetNumber() != 1 || shipGroup(drop.GetId()) != group {
			return errRefused
		}
		if template == 0 {
			template = drop.GetId()
			continue
		}

		// Grant everything preceding this duplicate, including the first
		// ship and any bag items, before checking the remaining need.
		if err := tx.grantDrops(drops[start:i]); err != nil {
			return err
		}
		if err := tx.grantMetaPTCrystal(group, template); err != nil {
			return err
		}
		start = i + 1
	}
	return tx.grantDrops(drops[start:])
}

func metaTransformItem(items [][]uint32) (uint32, uint32, bool) {
	if len(items) != 1 || len(items[0]) != 3 || items[0][0] != dropTypeItem || items[0][1] == 0 || items[0][2] == 0 {
		return 0, 0, false
	}
	if !storableDrop(dropTypeItem, items[0][1]) {
		return 0, 0, false
	}
	return items[0][1], items[0][2], true
}

// grantMetaPTCrystal follows MetaCharacter:getSpecialMaterialInfoToMaxStar.
// A duplicate gives the exclusive crystal while the current ship still needs
// crystals and the bag is short. Once the ship is full-star or the bag already
// has enough crystals, the configured common conversion item is given instead.
func (tx *Tx) grantMetaPTCrystal(group, template uint32) error {
	transform, ok := metaShipTransforms[group]
	if !ok {
		return errRefused
	}
	crystal, crystalCount, ok := metaTransformItem(transform.ExclusiveItem)
	if !ok || crystalCount != 1 {
		return errRefused
	}
	common, commonCount, ok := metaTransformItem(transform.CommonItem)
	if !ok {
		return errRefused
	}
	var needed uint64
	seen := make(map[uint32]bool)
	for template != 0 {
		row, ok := metaBreakouts[template]
		if !ok || seen[template] || shipGroup(template) != group || row.Item1 != crystal {
			return errRefused
		}
		seen[template] = true
		needed += uint64(row.Item1Num)
		template = row.BreakoutID
	}
	bag, err := tx.ListItems(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	var stock uint64
	for _, item := range bag {
		if item.ItemID == crystal {
			stock = uint64(item.Count)
			break
		}
	}
	if needed == 0 || stock >= needed {
		return tx.AddItem(common, commonCount)
	}
	return tx.AddItem(crystal, 1)
}

// handleMetaPTAward answers MetaPTAwardGetCommand (CS_34003, the META Lab's
// Sync Point ladder "Collect All"): target_pt is the highest step the
// commander reached (MetaCharacterSynLayer:getOneStepPTAwardLevelAndCount,
// the client then sets the level to its index), and every step not taken
// yet up to it gives its award_display, added by the client through
// PlayerConst.addTranDrop (the step that recruits the META ship gives the
// ship, pushed in SC_12042). Any other result shows "34004 : <result>".
// Built from the Lua alone (never captured).
func (game *Game) handleMetaPTAward(client *connection.Client, req *protobuf.CS_34003) error {
	ctx := context.Background()
	group, target := req.GetGroupId(), req.GetTargetPt()
	config, ok := metaShips[group]
	reply := &protobuf.SC_34004{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) error {
		if !ok || config.Type != metaTypePt {
			return errRefused
		}
		awards, err := tx.ListMetaPtAwards(ctx, client.CommanderID)
		if err != nil {
			return err
		}
		level := 0
		for _, award := range awards {
			if award.GroupID == group {
				// ListMetaPtAwards is sorted by target. A gap cannot be
				// interpreted as a count of consecutive claimed steps.
				if level >= len(config.Target) || award.Target != config.Target[level] {
					return errRefused
				}
				level++
			}
		}
		last := slices.Index(config.Target, target)
		if last < level || last >= len(config.AwardDisplay) {
			return errRefused
		}
		pts, err := tx.ListMetaPts(ctx, client.CommanderID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(pts, func(row db.MetaPt) bool { return row.GroupID == group })
		if i < 0 || pts[i].Pt < target {
			return ErrNotEnough
		}
		for step := level; step <= last; step++ {
			if err := tx.AddMetaPtAward(ctx, db.AddMetaPtAwardParams{CommanderID: client.CommanderID, GroupID: group, Target: config.Target[step]}); err != nil {
				return err
			}
		}
		reply.DropList = configDrops(config.AwardDisplay[level : last+1])
		if len(reply.DropList) != last-level+1 {
			return errRefused
		}
		return tx.grantMetaPTDrops(group, reply.DropList)
	})
	if refused(err) {
		return client.Send(&protobuf.SC_34004{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
