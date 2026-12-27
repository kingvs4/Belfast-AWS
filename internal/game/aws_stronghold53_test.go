package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 53: the 优米雅 stronghold page 50063 (type 127), activitystronghold.go.

const strongholdAct = 50063

func atelierHeld(t *testing.T, game *Game, commander, item uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListAtelierItems(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ItemID == item {
			return row.Count
		}
	}
	return 0
}

func resourceHeld(t *testing.T, game *Game, commander, resource uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ResourceID == resource {
			return row.Amount
		}
	}
	return 0
}

// strongholdGrantable is whether grantDrops stores the reward: an Atelier
// material, a furniture, or what storableDrop takes
func strongholdGrantable(kind, id uint32) bool {
	switch kind {
	case dropTypeRyza:
		_, ok := atelierItems[id]
		return ok
	case dropTypeFurniture:
		_, ok := furnitureIDs[id]
		return ok
	}
	return storableDrop(kind, id)
}

func countOf[T any](t *testing.T, rows []T, err error, id uint32, key func(T) (uint32, uint32)) uint32 {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if k, n := key(row); k == id {
			return n
		}
	}
	return 0
}

func TestStrongholdRowsAreHealthy(t *testing.T) {
	fullManualFixture(t)
	rewards, ok := strongholdRewards(activityConfigs[strongholdAct])
	if !ok || len(rewards) != 3 {
		t.Fatalf("no rewards: %v %v", rewards, ok)
	}
	counts := map[uint32]int{}
	totals := map[uint32]uint32{}
	for id, row := range strongholdFurnitures {
		if row.ID != id || row.Type < 1 || row.Type > 3 || len(row.Material) == 0 || row.ComAdd == 0 {
			t.Errorf("furniture %d: %+v", id, row)
		}
		counts[row.Type]++
		totals[row.Type] += row.ComAdd
		for _, m := range row.Material {
			if len(m) != 3 || m[2] == 0 || !(m[0] == strongholdRewardKind && m[1] >= 138 && m[1] <= 141 || m[0] == dropTypeResource && m[1] == strongholdDormCoins) {
				t.Errorf("furniture %d: material %v", id, m)
			}
		}
	}
	if counts[1] != 14 || counts[2] != 31 || counts[3] != 26 {
		t.Fatalf("furniture per stronghold %v", counts)
	}
	for i, list := range rewards {
		stronghold := uint32(i) + 1
		if last := list[len(list)-1].Comfort; last != totals[stronghold] {
			t.Errorf("stronghold %d: last reward at %d, the furniture add up to %d", stronghold, last, totals[stronghold])
		}
		prev := uint32(0)
		for _, reward := range list {
			if reward.Comfort <= prev || !strongholdGrantable(reward.Drop[0], reward.Drop[1]) {
				t.Errorf("stronghold %d reward %+v", stronghold, reward)
			}
			prev = reward.Comfort
		}
	}
}

func TestStrongholdMakesFurnitureAndPaysTheLevels(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	config := openForTest(t, strongholdAct)
	rewards, _ := strongholdRewards(config)
	op := func(cmd, arg uint32) ([]*protobuf.DROPINFO, error) {
		var awards []*protobuf.DROPINFO
		_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			var err error
			awards, err = tx.strongholdOperate(config, ops(strongholdAct, cmd, arg, 0))
			return err
		})
		return awards, err
	}
	// furniture of stronghold 1, cheapest first
	var ids []uint32
	for id, row := range strongholdFurnitures {
		if row.Type == 1 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	first := strongholdFurnitures[ids[0]]

	// nothing held: refused, nothing taken, nothing made
	if _, err := op(1, ids[0]); err == nil {
		t.Fatal("made a furniture without the materials")
	}
	if len(state(t, game, player.ID, strongholdAct).Data1List) != 0 {
		t.Fatal("a refused make was stored")
	}
	if _, err := op(2, 1); err == nil {
		t.Fatal("a reward was claimed at comfort 0")
	}
	if _, err := op(1, 99999); err == nil {
		t.Fatal("made a furniture that is not in the table")
	}

	// all materials of the whole stronghold, plus the dorm coins
	need := map[uint32]uint32{}
	coins := uint32(0)
	for _, id := range ids {
		for _, m := range strongholdFurnitures[id].Material {
			if m[0] == strongholdRewardKind {
				need[m[1]] += m[2]
			} else {
				coins += m[2]
			}
		}
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		for item, n := range need {
			if err := tx.addAtelierItem(item, n); err != nil {
				return err
			}
		}
		return tx.AddResource(strongholdDormCoins, coins)
	}); err != nil {
		t.Fatal(err)
	}

	// the first furniture takes its materials
	beforeCoins := resourceHeld(t, game, player.ID, strongholdDormCoins)
	held := map[uint32]uint32{}
	for item := range need {
		held[item] = atelierHeld(t, game, player.ID, item)
	}
	if _, err := op(1, ids[0]); err != nil {
		t.Fatal(err)
	}
	for _, m := range first.Material {
		if m[0] == strongholdRewardKind {
			if got := atelierHeld(t, game, player.ID, m[1]); got != held[m[1]]-m[2] {
				t.Fatalf("material %d: %d held, want %d", m[1], got, held[m[1]]-m[2])
			}
		} else if got := resourceHeld(t, game, player.ID, strongholdDormCoins); got != beforeCoins-m[2] {
			t.Fatalf("dorm coins %d, want %d", got, beforeCoins-m[2])
		}
	}
	if got := state(t, game, player.ID, strongholdAct).Data1List; !slices.Equal(got, []uint32{ids[0]}) {
		t.Fatalf("made %v", got)
	}
	if _, err := op(1, ids[0]); err == nil { // once each
		t.Fatal("made the same furniture twice")
	}

	// the comfort pays the levels in order, and each only once
	comfort := first.ComAdd
	claimed := uint32(0)
	for _, id := range ids[1:] {
		if _, err := op(1, id); err != nil {
			t.Fatal(err)
		}
		comfort += strongholdFurnitures[id].ComAdd
		due := uint32(0)
		for i, reward := range rewards[0] {
			if reward.Comfort <= comfort {
				due = uint32(i) + 1
			}
		}
		if due > claimed {
			awards, err := op(2, 1)
			if err != nil || len(awards) != int(due-claimed) {
				t.Fatalf("at comfort %d: %d awards, err %v, want %d", comfort, len(awards), err, due-claimed)
			}
			claimed = due
			if _, err := op(2, 1); err == nil {
				t.Fatalf("level %d claimed twice", due)
			}
			info := activityPTInfo(t, game, player, strongholdAct)
			got := uint32(0)
			for _, list := range info.GetDate1KeyValueList() {
				for _, entry := range list.GetValueList() {
					if list.GetKey() == 1 && entry.GetKey() == 1 {
						got = entry.GetValue()
					}
				}
			}
			if got != claimed {
				t.Fatalf("SC_11200 keeps %d claimed, want %d", got, claimed)
			}
		}
	}
	if claimed != uint32(len(rewards[0])) || comfort != 70 {
		t.Fatalf("claimed %d of %d at comfort %d", claimed, len(rewards[0]), comfort)
	}
	// the four rewards of stronghold 1 arrived: item 30371, Atelier material 122,
	// furniture 325110, equipment skin 1499 (one each)
	items, err := game.DB.ListItems(ctx, player.ID)
	if got := countOf(t, items, err, 30371, func(r db.ListItemsRow) (uint32, uint32) { return r.ItemID, r.Count }); got != 1 {
		t.Fatalf("item 30371: %d", got)
	}
	if got := atelierHeld(t, game, player.ID, 122); got != 1 {
		t.Fatalf("Atelier material 122: %d", got)
	}
	furniture, err := game.DB.ListFurniture(ctx, player.ID)
	if got := countOf(t, furniture, err, 325110, func(r db.ListFurnitureRow) (uint32, uint32) { return r.FurnitureID, r.Count }); got != 1 {
		t.Fatalf("furniture 325110: %d", got)
	}
	skins, err := game.DB.ListEquipSkins(ctx, player.ID)
	if got := countOf(t, skins, err, 1499, func(r db.ListEquipSkinsRow) (uint32, uint32) { return r.SkinID, r.Count }); got != 1 {
		t.Fatalf("equipment skin 1499: %d", got)
	}
	// the other strongholds have nothing yet
	if _, err := op(2, 2); err == nil {
		t.Fatal("stronghold 2 paid with no furniture made")
	}
	if _, err := op(2, 4); err == nil {
		t.Fatal("a fourth stronghold was claimed")
	}
	if info := activityPTInfo(t, game, player, strongholdAct); len(info.GetData1List()) != len(ids) {
		t.Fatalf("SC_11200 data1_list %v", info.GetData1List())
	}
}