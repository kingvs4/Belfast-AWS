package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 57 (2026-12-09): rows CN's tables lack and the TW server tables have
// (D064): the 70 chapters of the ten event main pages, and three of the four
// goods 5138's shop names without a row.

var twMainPages = []uint32{5287, 5288, 5374, 5375, 5427, 5428, 5597, 5598, 5641, 5642}

func TestTWChaptersAreServed(t *testing.T) {
	fullManualFixture(t)
	n := 0
	for _, page := range twMainPages {
		config, ok := activityConfigs[page]
		if !ok || config.Type != 12 {
			t.Fatalf("activity %d: %+v", page, config)
		}
		for _, id := range gamedata.IDs(config.ConfigData) {
			n++
			template := chapterTemplates[id]
			if template == nil {
				t.Errorf("%d names chapter %d, the chapter table has no row", page, id)
				continue
			}
			if len(template.bosses) == 0 || len(template.grids) == 0 {
				t.Errorf("chapter %d: bosses %v, %d grids", id, template.bosses, len(template.grids))
			}
			for _, boss := range template.bosses {
				if _, ok := expeditionTemplates[boss]; !ok {
					t.Errorf("chapter %d: boss %d is not in the expedition table", id, boss)
				}
			}
			for _, enemy := range template.enemies {
				if _, ok := expeditionTemplates[enemy.id]; !ok && enemy.id > 1000 {
					t.Errorf("chapter %d: enemy %d is not in the expedition table", id, enemy.id)
				}
			}
		}
	}
	if n != 70 {
		t.Fatalf("the ten pages name %d chapters, want 70", n)
	}
}

func TestTWShopGoodsAreBought(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const shop = 5138
	openForTest(t, shop)
	for _, id := range []uint32{99001, 99002, 99003} {
		if activityShopOwner[id] != shop {
			t.Fatalf("goods %d belongs to %d, want %d", id, activityShopOwner[id], shop)
		}
	}
	if _, ok := activityShop[99004]; ok {
		t.Fatal("99004 (item 80100, known nowhere) must not be served")
	}
	buy := func(goods, count uint32) { _ = game.handleActivityOperation(client, ops(shop, 1, goods, count)) }
	item := func(id uint32) uint32 {
		t.Helper()
		rows, err := game.DB.ListItems(t.Context(), player.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ItemID == id {
				return row.Count
			}
		}
		return 0
	}
	buy(99003, 1) // no resource 384
	if item(20001) != 0 {
		t.Fatal("bought with nothing")
	}
	if _, _, err := game.commit(t.Context(), player.ID, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeResource, 384, 5000)})
	}); err != nil {
		t.Fatal(err)
	}
	buy(99003, 2) // 50 each, 1 cube a time
	if got := item(20001); got != 2 {
		t.Fatalf("心智魔方 %d, want 2", got)
	}
	// 99001: 100 x 15008 for 300, at most 10 times
	buy(99001, 10)
	if got := item(15008); got != 1000 {
		t.Fatalf("15008: %d after 10 purchases, want 1000", got)
	}
	buy(99001, 1) // the 11th
	if got := item(15008); got != 1000 {
		t.Fatalf("an 11th purchase went through: %d", got)
	}
	if left := resourceAmount(t, game, player.ID, 384); left != 5000-100-3000 {
		t.Fatalf("resource 384 left %d, want %d", left, 5000-100-3000)
	}
	info := activityPTInfo(t, game, player, shop)
	if !slices.Contains(info.GetData1List(), 99001) || !slices.Contains(info.GetData1List(), 99003) {
		t.Fatalf("SC_11200 purchases %v", info.GetData1List())
	}
}

func resourceAmount(t *testing.T, game *Game, commander, id uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(t.Context(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ResourceID == id {
			return row.Amount
		}
	}
	return 0
}
