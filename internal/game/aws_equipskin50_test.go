package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 50 (2026-12-09): the gear skins 3096-3098 (the 2025 popularity vote's
// rewards, 51166's tasks 27621-27623) were in the client's equip_skin_template
// and not in the server's, so grantDrops could not store them.

// every gear skin a task names as a reward is in the server table
func TestTaskRewardEquipSkinsExist(t *testing.T) {
	fullManualFixture(t)
	var missing []uint32
	for _, config := range taskConfigs {
		for _, award := range config.awards {
			if len(award) == 3 && award[0] == dropTypeEquipSkin {
				if _, ok := equipSkins[award[1]]; !ok {
					missing = append(missing, award[1])
				}
			}
		}
	}
	if len(missing) != 0 {
		t.Fatalf("gear skins named by task rewards and missing from equip_skin_template: %v", missing)
	}
	for _, id := range []uint32{3096, 3097, 3098} {
		if skin, ok := equipSkins[id]; !ok || len(skin.EquipType) == 0 {
			t.Fatalf("skin %d: %+v ok=%v", id, skin, ok)
		}
	}
}

// 51166: the three login tasks give 3096-3098 into the gear skin box
func TestPopularityVoteTasksGiveSkins(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	for i, id := range []uint32{3096, 3097, 3098} {
		task := uint32(27621 + i)
		config, ok := taskConfigs[task]
		if !ok || len(config.awards) != 1 || config.awards[0][0] != dropTypeEquipSkin || config.awards[0][1] != id {
			t.Fatalf("task %d awards %v ok=%v", task, config.awards, ok)
		}
		if err := game.tx(context.Background(), client, func(tx *Tx) error {
			return tx.grantDrops(configDrops(config.awards))
		}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := game.DB.ListEquipSkins(context.Background(), player.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uint32]uint32{}
	for _, row := range rows {
		got[row.SkinID] = row.Count
	}
	for _, id := range []uint32{3096, 3097, 3098} {
		if got[id] != 1 {
			t.Fatalf("skin %d count %d, want 1 (box %v)", id, got[id], got)
		}
	}
}
