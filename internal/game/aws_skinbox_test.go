package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 39 (2026-12-07): the random skin pack, type 142 (51061; closed in
// activity_template, each test opens it): activityskinbox.go. 750 gems, at most
// 3 purchases, 12 skins, the special one (199042) the last purchase's if still
// missing.

const sbActivity = 51061

// sbPicks makes the draw pick the given index each time (the last by default)
func sbPicks(t *testing.T, pick func(n int) int) {
	t.Helper()
	original := skinBoxPick
	skinBoxPick = pick
	t.Cleanup(func() { skinBoxPick = original })
}

func sbLast(n int) int { return n - 1 } // never the first skin of the list (the special one)

func TestSkinBoxRow(t *testing.T) {
	fullManualFixture(t)
	row, ok := skinBoxOf(activityConfigs[sbActivity])
	if !ok || row.Price != 750 || row.LimitCount != 3 || len(row.Skin) != 12 || !slices.Equal(row.SpecialSkin, []uint32{199042}) {
		t.Fatalf("%+v ok=%v", row, ok)
	}
	if _, ok := skinBoxOf(activityConfigs[1]); ok {
		t.Fatal("a non pack activity matched")
	}
}

// the draw: the missing ones only, the special one the last purchase when still missing
func TestSkinBoxDraw(t *testing.T) {
	fullManualFixture(t)
	row, _ := skinBoxOf(activityConfigs[sbActivity])
	sbPicks(t, sbLast)
	all := slices.Clone(row.Skin)
	if got, ok := row.draw(0, all); !ok || got != all[len(all)-1] {
		t.Fatalf("first purchase: %d %v", got, ok)
	}
	if got, ok := row.draw(1, all); !ok || got == 199042 {
		t.Fatalf("second purchase: %d %v", got, ok)
	}
	if got, ok := row.draw(2, all); !ok || got != 199042 {
		t.Fatalf("third purchase must be the special skin, got %d %v", got, ok)
	}
	// the special one had: never again, the others
	others := all[1:]
	if got, ok := row.draw(2, others); !ok || got == 199042 || !slices.Contains(others, got) {
		t.Fatalf("third purchase with the special one owned: %d %v", got, ok)
	}
	if _, ok := row.draw(3, all); ok {
		t.Fatal("a fourth purchase")
	}
	if _, ok := row.draw(0, nil); ok {
		t.Fatal("nothing missing, yet a purchase")
	}
	// with the picker at its first the special one can come before the third purchase
	sbPicks(t, func(int) int { return 0 })
	if got, ok := row.draw(0, all); !ok || got != 199042 {
		t.Fatalf("first purchase with pick 0: %d %v", got, ok)
	}
}

// three purchases: 2250 gems, three skins, the last of them the special one; no fourth
func TestSkinBoxThreePurchases(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, sbActivity)
	sbPicks(t, sbLast)
	spGive(t, game, player.ID, 5000)
	before := spGems(t, game, player.ID)

	spBuy(game, client, sbActivity, 2) // not a command of it
	if spGems(t, game, player.ID) != before || len(spOwned(t, game, player.ID)) != 0 {
		t.Fatal("an unknown command took something")
	}
	for i := uint32(1); i <= 3; i++ {
		spBuy(game, client, sbActivity, 1)
		if got := spGems(t, game, player.ID); got != before-750*i {
			t.Fatalf("after %d purchases: gems %d -> %d", i, before, got)
		}
		if got := state(t, game, player.ID, sbActivity).Data1; got != i {
			t.Fatalf("after %d purchases: data1 %d", i, got)
		}
		if got := len(spOwned(t, game, player.ID)); got != int(i) {
			t.Fatalf("after %d purchases: %d skins", i, got)
		}
	}
	if end, ok := spOwned(t, game, player.ID)[199042]; !ok || end != 0 {
		t.Fatal("the special skin was not the third one")
	}
	spBuy(game, client, sbActivity, 1) // the fourth
	if spGems(t, game, player.ID) != before-2250 || len(spOwned(t, game, player.ID)) != 3 {
		t.Fatal("a fourth purchase went through")
	}
	if info := activityPTInfo(t, game, player, sbActivity); info.GetData1() != 3 {
		t.Fatalf("SC_11200 data1 %d", info.GetData1())
	}
}

// what is owned is not given again; the purchases left are at most the skins missing
func TestSkinBoxOwnedAndGems(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	row, _ := skinBoxOf(activityConfigs[sbActivity])
	openForTest(t, sbActivity)
	sbPicks(t, func(int) int { return 0 })

	spBuy(game, client, sbActivity, 1) // no gems
	if state(t, game, player.ID, sbActivity).Data1 != 0 || len(spOwned(t, game, player.ID)) != 0 {
		t.Fatal("a pack sold with no gems")
	}
	spGive(t, game, player.ID, 749)
	spBuy(game, client, sbActivity, 1)
	if state(t, game, player.ID, sbActivity).Data1 != 0 || len(spOwned(t, game, player.ID)) != 0 {
		t.Fatal("a pack sold with one gem short")
	}
	spGive(t, game, player.ID, 1+750*3)
	// own every skin but one: only one purchase is left, and it gives that one
	left := row.Skin[5]
	for _, skin := range row.Skin {
		if skin != left {
			if _, _, err := game.commit(t.Context(), player.ID, func(tx *Tx) error { return tx.AddSkin(skin) }); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 3 {
		spBuy(game, client, sbActivity, 1)
	}
	if end, ok := spOwned(t, game, player.ID)[left]; !ok || end != 0 {
		t.Fatal("the last missing skin was not given")
	}
	if got := state(t, game, player.ID, sbActivity).Data1; got != 1 {
		t.Fatalf("data1 %d, want 1 (nothing left to give after it)", got)
	}
	// 749 + 1 + 2250 gems in all, one pack of 750 bought
	if got := spGems(t, game, player.ID); got != 3000-750 {
		t.Fatalf("gems left %d, want %d", got, 3000-750)
	}
}
