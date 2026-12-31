package game

import (
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// DROP_TYPE_* (const.lua): what a reward's id refers to.
const (
	dropTypeResource  = 1 // player_resource
	dropTypeItem      = 2 // item_data_statistics
	dropTypeEquip     = 3 // equip_data_statistics
	dropTypeShip      = 4 // ship_data_template
	dropTypeFurniture = 5 // furniture_data_template
	dropTypeSkin      = 7 // ship_skin_template, for good
	dropTypeVItem     = 8 // item_virtual_data_statistics
	// ship_skin_template, number the seconds it lasts
	dropTypeSkinTimeLimit = 23
	dropTypeMeowfficer    = 25 // DROP_TYPE_COMMANDER_CAT, commander_data_template
)

// grantDrops stores rewards: resources, bag items, equipment, ships (with
// their default equipment, skills and archive entry, pushed in SC_12042), and
// backyard furniture, virtual items (the Specialized Core is stored as its
// link item, the cruise pass points as their task counter, the Handover
// Permits by expiry, the META Showdown coordinates with their daily caps,
// the rest as virtual item counters), META Sync Points (by group) and ship
// skins (for good or for a time, as the client adds them: Drop's
// DROP_TYPE_SKIN and DROP_TYPE_SKIN_TIMELIMIT cases, model/vo/drop.lua),
// gear skins (the gear skin box) and meowfficers (grantMeowfficers, pushed
// in SC_25039), the Private Quarters' furniture, gifts and outfits,
// Atelier materials, augment modules (pushed in SC_14200),
// activities' own items (in their virtual bag), the island's rewards
// (addIslandDrops), recording the task progress
// they cause, and emojis (emoji.go, 补丁 145). Other drop types
// have no storage yet and are only logged.
func (tx *Tx) grantDrops(drops []*protobuf.DROPINFO) error {
	_, err := tx.grantDropsForReply(drops, time.Now())
	return err
}

// grantDropsForReply reports the amounts actually credited, including
// reduced or exhausted monthly rewards, without changing the input list.
func (tx *Tx) grantDropsForReply(drops []*protobuf.DROPINFO, now time.Time) ([]*protobuf.DROPINFO, error) {
	granted, err := tx.limitSpecializedCores(drops, now)
	if err != nil {
		return nil, err
	}
	if err := tx.storeDrops(granted); err != nil {
		return nil, err
	}
	return granted, nil
}

func (tx *Tx) storeDrops(drops []*protobuf.DROPINFO) error {
	var cats []*protobuf.COMMANDERINFO
	var island []*protobuf.DROPINFO
	for _, entry := range drops {
		kind, id, count := entry.GetType(), entry.GetId(), entry.GetNumber()
		switch {
		case isIslandDrop(kind):
			// the island's own rewards (addIslandDrops)
			island = append(island, entry)
		case kind == dropTypeResource:
			if err := tx.AddResource(id, count); err != nil {
				return err
			}
		case kind == dropTypeItem:
			if err := tx.AddItem(id, count); err != nil {
				return err
			}
		case kind == dropTypeEquip:
			if err := tx.AddEquipment(id, count); err != nil {
				return err
			}
		case kind == dropTypeShip:
			for range count {
				ship, err := tx.AddShip(id)
				if err != nil {
					return err
				}
				tx.newShips = append(tx.newShips, ship)
			}
		case kind == dropTypeFurniture:
			if err := tx.AddFurniture(tx.ctx, db.AddFurnitureParams{CommanderID: tx.commanderID, FurnitureID: id, Count: count}); err != nil {
				return err
			}
		case kind == dropTypeSkin:
			if err := tx.AddSkin(id); err != nil {
				return err
			}
		case kind == dropTypeEquipSkin:
			tx.event(TaskEvent{SubType: 47, Count: count})
			if err := tx.AddEquipSkin(id, count); err != nil {
				return err
			}
		case kind == dropTypeSkinTimeLimit:
			if err := tx.AddTimedSkin(id, int64(count), time.Now()); err != nil {
				return err
			}
		case kind == dropTypeVItem && id == vitemSpecializedCore:
			// stored as its link item, which tasks count as obtained
			if err := tx.AddItem(itemSpecializedCore, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && id == VirtualItemCruisePt:
			if err := tx.addCruisePT(count); err != nil {
				return err
			}
		case kind == dropTypeVItem && id == vitemRemasterTicket:
			// the War Archives tickets, capped as the client caps them
			if err := tx.addRemasterTickets(count); err != nil {
				return err
			}
		case kind == dropTypeVItem && chapterTicketItems[id].kind != 0:
			// Handover Permits, kept by expiry as the client adds them
			if err := tx.addChapterTickets(id, count, time.Now()); err != nil {
				return err
			}
		case kind == dropTypeVItem && (id == vitemWorldBossPt || id == vitemWorldBossPastPt):
			// the META Showdown coordinates, kept with their daily caps
			if err := tx.addWorldBossSummonPt(id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && cityRebuild.ptItems[id] != 0:
			// a City Rebuild activity's koban, kept by its city
			if err := tx.addCityRebuildPt(cityRebuild.ptItems[id], count); err != nil {
				return err
			}
		case kind == dropTypeVItem && vitemLinks[id].VirtualType == virtualTypeFirework:
			// a firework a reward gives unlocks itself, free (activityfirework.go)
			if err := tx.unlockFirework(id, false, time.Now()); err != nil {
				return err
			}
		case kind == dropTypeVItem && vitemLinks[id].VirtualType == virtualTypeLoveLetterExp:
			// the Valentine's sweet memories: exp of the invited medal (activityloveletter.go)
			if err := tx.addLoveLetterExp(id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && auction.coins[id]:
			// Bid Coins (virtual_type 31), kept with the auction's state
			if err := tx.addAuctionGold(count); err != nil {
				return err
			}
		case kind == dropTypeVItem && islandDraw.tickets[id] != 0:
			// the island outfit draw's tickets, its activity's data1
			if err := tx.addDrawTickets(islandDraw.tickets[id], count); err != nil {
				return err
			}
		case kind == dropTypeMetaPt:
			if err := tx.addMetaPt(id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && pacmanItemActivity(id) != 0:
			// a reverse pacman activity's items, kept in its list 1 (activityreversepacman.go, 补丁 93)
			if err := tx.addActivityItem(pacmanItemActivity(id), id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && townItemActivity(id) != 0:
			// a town's exp (65010) and gold (65011, x1000), kept with the town (activitytown.go, 补丁 97)
			if err := tx.addTownItem(id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && town2ItemActivity(id) != 0:
			// a TOWN2's 金币 (66011) and 元宝 (66012), kept with the town (activitytown2.go, 补丁 98)
			if err := tx.addTown2Item(id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && holidayVillaItemActivity(id) != 0:
			// a holiday villa's materials, coins and wharf capacity, kept in its list 1 (activityholidayvilla.go, 补丁 94)
			if err := tx.addActivityItem(holidayVillaItemActivity(id), id, count); err != nil {
				return err
			}
		case kind == dropTypeVItem && vitemLinks[id].VirtualType == virtualTypeVoteTicket:
			// the popularity vote's tickets: the wallet and the running stage's data3 (activityvote.go, 补丁 83)
			if err := tx.addVoteTickets(id, count, time.Now()); err != nil {
				return err
			}
		case kind == dropTypeVItem:
			if err := tx.AddVirtualItem(id, count); err != nil {
				return err
			}
		case kind == dropTypeIconFrame || kind == dropTypeChatFrame || kind == dropTypeCover || kind == dropTypeCombatUI:
			if err := tx.addAttireFrame(kind, id); err != nil {
				return err
			}
		case kind == dropTypeEmoji && knownEmoji(id):
			// an emoji, for good (emoji.go, 补丁 145); an unknown one is only logged
			if err := tx.addEmoji(id); err != nil {
				return err
			}
		case kind == dropTypeRyza:
			// the Atelier's materials
			if err := tx.addAtelierItem(id, count); err != nil {
				return err
			}
		case kind == dropTypeSpWeapon:
			if err := tx.addSpWeapons(id, count); err != nil {
				return err
			}
		case kind > dropTypeUseActivityDrop && kind != dropTypeRyza && activityDropTypes[kind].ActivityID != 0:
			// an activity's own items, kept in its virtual bag
			if err := tx.addActivityItem(activityDropTypes[kind].ActivityID, id, count); err != nil {
				return err
			}
		case kind == dropTypeDorm3dFurniture || kind == dropTypeDorm3dGift || kind == dropTypeDorm3dSkin:
			// the Private Quarters' furniture, gifts and outfits
			if err := tx.addDorm3dDrop(kind, id, count); err != nil {
				return err
			}
		case kind == dropTypeMeowfficer:
			added, err := tx.grantMeowfficers(entry)
			if err != nil {
				return err
			}
			cats = append(cats, added...)
		default:
			logger.WithFields("Drops", logger.FieldValue("type", kind), logger.FieldValue("id", id)).Warn("drop not stored")
		}
	}
	if len(island) > 0 {
		if err := tx.addIslandDrops(island); err != nil {
			return err
		}
	}
	if len(cats) > 0 {
		// CommanderProxy adds them ahead of the reply, whose award window
		// shows the newest as many as the drops it lists
		// (ContextMediator ON_ACHIEVE, GetNewestCommander)
		tx.push(&protobuf.SC_25039{CommanderList: cats})
	}
	return nil
}

// weightedPick draws the index of one of items by weight, roll(n) being a
// random number below n; -1 when no item weighs anything.
func weightedPick[T any](roll func(n uint32) uint32, items []T, weight func(T) uint32) int {
	total := uint32(0)
	for _, item := range items {
		total += weight(item)
	}
	if total == 0 {
		return -1
	}
	n := roll(total)
	for i, item := range items {
		if n < weight(item) {
			return i
		}
		n -= weight(item)
	}
	return -1
}

// dropInfo is one DROPINFO of a reward: a DROP_TYPE_*, an id and a count.
func dropInfo(kind, id, number uint32) *protobuf.DROPINFO {
	return &protobuf.DROPINFO{Type: proto.Uint32(kind), Id: proto.Uint32(id), Number: proto.Uint32(number)}
}

// configDrops turns a config table's [[type, id, count], ...] into DROPINFOs.
func configDrops(drops [][]uint32) []*protobuf.DROPINFO {
	var list []*protobuf.DROPINFO
	for _, entry := range drops {
		if len(entry) >= 3 {
			list = append(list, dropInfo(entry[0], entry[1], entry[2]))
		}
	}
	return list
}
