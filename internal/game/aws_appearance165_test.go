package game

import (
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 165: attire apply, living-area cover, loading pictures and the
// collection leaderboard page/self handlers.
type appearance165 struct {
	g       *Game
	c       *connection.Client
	icon    uint32
	chat    uint32
	uiFree  uint32
	uiLock  uint32
	cover   uint32
	unknown uint32
}

func appearance165Fixture(t *testing.T) *appearance165 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	f := &appearance165{g: g, c: &connection.Client{CommanderID: player.ID}}
	nonzero := func(ids []uint32) uint32 {
		for _, id := range ids {
			if id != 0 {
				return id
			}
		}
		return 0
	}
	f.icon = nonzero(slices.Sorted(maps.Keys(iconFrames)))
	f.chat = nonzero(slices.Sorted(maps.Keys(chatFrames)))
	f.cover = nonzero(slices.Sorted(maps.Keys(covers)))
	for _, id := range slices.Sorted(maps.Keys(combatUIs)) {
		if id == 0 {
			continue
		}
		if combatUIs[id].IsUnlock == 0 && f.uiFree == 0 {
			f.uiFree = id
		}
		if combatUIs[id].IsUnlock != 0 && f.uiLock == 0 {
			f.uiLock = id
		}
	}
	if f.icon == 0 || f.chat == 0 || f.cover == 0 || f.uiFree == 0 || f.uiLock == 0 {
		t.Fatalf("need nonzero attire ids: %+v", f)
	}
	f.unknown = 999999
	if _, ok := iconFrames[f.unknown]; ok {
		t.Fatal("unknown id collides")
	}
	return f
}

func (f *appearance165) row(t *testing.T) db.CommanderAppearance {
	t.Helper()
	row, err := appearance(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	return row
}

func (f *appearance165) grant(t *testing.T, kind, id uint32) {
	t.Helper()
	must(t, f.g.DB.AddAttireFrame(t.Context(), db.AddAttireFrameParams{
		CommanderID: f.c.CommanderID, DropType: kind, FrameID: id,
	}))
}

func TestAppearance165AttireApply(t *testing.T) {
	f := appearance165Fixture(t)
	apply := func(kind, id uint32) {
		t.Helper()
		must(t, f.g.handleAttireApply(f.c, &protobuf.CS_11005{
			Type: proto.Uint32(kind), Id: proto.Uint32(id),
		}))
	}
	// Defaults always apply.
	apply(attireTypeIconFrame, 0)
	apply(attireTypeChatFrame, 0)
	apply(attireTypeCombatUI, 0)
	// Unowned and unknown ids and an unknown type are refused, unchanged.
	apply(attireTypeIconFrame, f.icon)
	apply(attireTypeChatFrame, f.chat)
	apply(attireTypeCombatUI, f.uiLock)
	apply(attireTypeIconFrame, f.unknown)
	apply(99, 0)
	if row := f.row(t); row.IconFrame != 0 || row.ChatFrame != 0 || row.BattleUi != 0 {
		t.Fatalf("refused attire applied: %+v", row)
	}
	// A free combat UI applies without a grant.
	apply(attireTypeCombatUI, f.uiFree)
	if row := f.row(t); row.BattleUi != f.uiFree {
		t.Fatalf("free combat UI not applied: %+v", row)
	}
	// Granted frames and UI apply; each lands in its own field.
	f.grant(t, dropTypeIconFrame, f.icon)
	f.grant(t, dropTypeChatFrame, f.chat)
	f.grant(t, dropTypeCombatUI, f.uiLock)
	apply(attireTypeIconFrame, f.icon)
	apply(attireTypeChatFrame, f.chat)
	apply(attireTypeCombatUI, f.uiLock)
	if row := f.row(t); row.IconFrame != f.icon || row.ChatFrame != f.chat || row.BattleUi != f.uiLock {
		t.Fatalf("granted attire not applied: %+v", row)
	}
	owned, err := attireFrames(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if len(owned.icons) != 1 || owned.icons[0].GetId() != f.icon ||
		len(owned.chats) != 1 || owned.chats[0].GetId() != f.chat ||
		!slices.Contains(owned.combatUIs, f.uiLock) {
		t.Fatalf("owned attire lists wrong: %+v", owned)
	}
}

func TestAppearance165Cover(t *testing.T) {
	f := appearance165Fixture(t)
	set := func(id uint32) {
		t.Helper()
		must(t, f.g.handleChangeCover(f.c, &protobuf.CS_11030{LivingareaCoverId: proto.Uint32(id)}))
	}
	set(0)
	set(f.cover) // unowned
	set(f.unknown)
	if row := f.row(t); row.Cover != 0 {
		t.Fatalf("refused cover applied: %+v", row)
	}
	f.grant(t, dropTypeCover, f.cover)
	set(f.cover)
	if row := f.row(t); row.Cover != f.cover {
		t.Fatalf("granted cover not applied: %+v", row)
	}
	set(0)
	if row := f.row(t); row.Cover != 0 {
		t.Fatalf("default cover not restored: %+v", row)
	}
	owned, err := attireFrames(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if !slices.Contains(owned.covers, f.cover) {
		t.Fatalf("owned covers miss grant: %+v", owned)
	}
}

func TestAppearance165LoadingPics(t *testing.T) {
	f := appearance165Fixture(t)
	gallery := slices.Sorted(maps.Keys(galleryEntries))
	manga := slices.Sorted(maps.Keys(cartoonEntries))
	if len(gallery) < maxLoadingPics || len(manga) == 0 {
		t.Fatal("need enough pictures")
	}
	set := func(flag uint32, g, m []uint32) {
		t.Helper()
		must(t, f.g.handleLoadingPics(f.c, &protobuf.CS_11034{
			LoadingPicOpenFlag: proto.Uint32(flag),
			LoadingPicIdList_1: g,
			LoadingPicIdList_2: m,
		}))
	}
	check := func(open bool, g, m []uint32) {
		t.Helper()
		row := f.row(t)
		if row.LoadingPicOpen != open || !slices.Equal([]uint32(row.GalleryPics), g) || !slices.Equal([]uint32(row.MangaPics), m) {
			t.Fatalf("loading pics = %v %v %v, want %v %v %v", row.LoadingPicOpen, row.GalleryPics, row.MangaPics, open, g, m)
		}
	}
	set(1, gallery[:2], manga[:1])
	check(true, gallery[:2], manga[:1])
	set(2, nil, nil) // bad flag
	check(true, gallery[:2], manga[:1])
	set(1, gallery[:maxLoadingPics], manga[:1]) // 13 together
	check(true, gallery[:2], manga[:1])
	set(1, []uint32{f.unknown}, nil)
	set(1, nil, []uint32{f.unknown})
	set(1, []uint32{gallery[0], gallery[0]}, nil) // duplicate in one list
	check(true, gallery[:2], manga[:1])
	set(0, gallery[:maxLoadingPics], nil) // exactly 12
	check(false, gallery[:maxLoadingPics], nil)
	set(1, nil, nil)
	check(true, nil, nil)
}

func TestAppearance165Rank(t *testing.T) {
	f := appearance165Fixture(t)
	// Unranked kinds answer empty pages and rank 0 without error.
	must(t, f.g.handleRankPage(f.c, &protobuf.CS_18201{Type: proto.Uint32(1), Page: proto.Uint32(1)}))
	must(t, f.g.handleRankSelf(f.c, &protobuf.CS_18203{Type: proto.Uint32(1)}))
	list, ranked, err := f.g.rankPoints(t.Context(), 1)
	must(t, err)
	if ranked || len(list) != 0 {
		t.Fatalf("kind 1 ranked: %v %v", ranked, list)
	}
	list, ranked, err = f.g.rankPoints(t.Context(), rankCollection)
	must(t, err)
	if !ranked {
		t.Fatal("collection not ranked")
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].GetPoint() < list[i].GetPoint() {
			t.Fatalf("collection not sorted: %v", list)
		}
	}
	// Pages past the end and page 0 answer without error.
	must(t, f.g.handleRankPage(f.c, &protobuf.CS_18201{Type: proto.Uint32(rankCollection), Page: proto.Uint32(0)}))
	must(t, f.g.handleRankPage(f.c, &protobuf.CS_18201{Type: proto.Uint32(rankCollection), Page: proto.Uint32(999)}))
	must(t, f.g.handleRankSelf(f.c, &protobuf.CS_18203{Type: proto.Uint32(rankCollection)}))
}
