package game

import (
	"slices"
	"testing"
)

func TestArchiveCombatUISelection(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	const kind = ArchiveCombatUI
	catalog := ArchiveFrameCatalog()[kind]
	if len(catalog) != 29 || !slices.Contains(catalog, 120) || !slices.IsSorted(catalog) {
		t.Fatalf("CN battle UI catalog: %v", catalog)
	}
	for id, cfg := range combatUIs {
		if slices.Contains(catalog, id) != (cfg.IsUnlock != 0) {
			t.Fatalf("theme %d, unlock=%d", id, cfg.IsUnlock)
		}
	}
	for _, id := range []uint32{0, 101, 999999} {
		if _, err := g.AddArchiveFrame(ctx, p.ID, kind, id); err == nil {
			t.Fatalf("granted %d", id)
		}
	}
	checkAttireApply(t, g, p.ID, attireTypeCombatUI, 101, true)
	checkAttireApply(t, g, p.ID, attireTypeCombatUI, 102, false)
	for _, id := range []uint32{102, 999999} {
		if _, err := g.WearArchiveFrame(ctx, p.ID, kind, id); err == nil {
			t.Fatalf("wore %d", id)
		}
	}
	check := func(worn uint32, ids ...uint32) {
		t.Helper()
		info, err := g.playerInfo(ctx, p, nil)
		must(t, err)
		if info.GetBattleUi() != worn || !slices.Equal(info.GetBattleUiList(), ids) {
			t.Fatalf("SC_11003: worn=%d list=%v", info.GetBattleUi(), info.GetBattleUiList())
		}
		frames, err := g.AdminArchiveFrames(ctx, p.ID)
		must(t, err)
		if len(frames) != len(ids) {
			t.Fatalf("admin: %v", frames)
		}
		for _, row := range frames {
			if row.Type != kind || !slices.Contains(ids, row.ID) || row.Worn != (worn == row.ID) {
				t.Fatalf("admin row: %+v", row)
			}
		}
	}
	check(101)
	for _, id := range []uint32{102, 102, 103} {
		_, err := g.AddArchiveFrame(ctx, p.ID, kind, id)
		must(t, err)
	}
	check(101, 102, 103)
	_, err := g.WearArchiveFrame(ctx, p.ID, kind, 102)
	must(t, err)
	_, err = g.RemoveArchiveFrame(ctx, p.ID, kind, 103)
	must(t, err)
	check(102, 102)
	_, err = g.WearArchiveFrame(ctx, p.ID, kind, 0)
	must(t, err)
	check(0, 102)
	checkAttireApply(t, g, p.ID, attireTypeCombatUI, 102, true)
	_, err = g.RemoveArchiveFrame(ctx, p.ID, kind, 102)
	must(t, err)
	check(0)
	checkAttireApply(t, g, p.ID, attireTypeCombatUI, 102, false)
}
