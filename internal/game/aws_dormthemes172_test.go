package game

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 172: dorm theme templates, sharing, shop, like/collect, report.
type themes172 struct {
	g *Game
	c *connection.Client
}

func themes172Fixture(t *testing.T) *themes172 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return &themes172{g: g, c: &connection.Client{CommanderID: player.ID}}
}

func (f *themes172) themes(t *testing.T) []*protobuf.DORMTHEME {
	t.Helper()
	themes, err := dormThemes(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	return themes
}

func (f *themes172) shared(t *testing.T) []db.ListSharedDormThemesRow {
	t.Helper()
	rows, err := f.g.DB.ListSharedDormThemes(t.Context())
	must(t, err)
	return rows
}

func (f *themes172) save(t *testing.T, pos uint32, name string) {
	t.Helper()
	must(t, f.g.handleSaveThemeTemplate(f.c, &protobuf.CS_19109{
		Pos: proto.Uint32(pos), Name: proto.String(name),
		IconImageMd5: proto.String("icon" + name), ImageMd5: proto.String("img" + name),
	}))
}

func TestThemes172SaveListDelete(t *testing.T) {
	f := themes172Fixture(t)
	must(t, f.g.handleThemeTemplates(f.c, &protobuf.CS_19105{Typ: proto.Int32(int32(themeTemplateCustom))}))
	must(t, f.g.handleThemeTemplates(f.c, &protobuf.CS_19105{Typ: proto.Int32(999999)}))
	must(t, f.g.handleDormThemes(f.c, &protobuf.CS_19018{Id: proto.Uint32(0)}))
	// Out-of-range slots refused, nothing stored.
	f.save(t, 0, "bad")
	f.save(t, dormThemeSlots+1, "bad")
	must(t, f.g.handleSaveDormTheme(f.c, &protobuf.CS_19020{Id: proto.Uint32(0), Name: proto.String("bad")}))
	if got := f.themes(t); len(got) != 0 {
		t.Fatalf("refused saves stored %+v", got)
	}
	f.save(t, 1, "alpha")
	must(t, f.g.handleSaveDormTheme(f.c, &protobuf.CS_19020{Id: proto.Uint32(2), Name: proto.String("beta")}))
	themes := f.themes(t)
	if len(themes) != 2 || themes[0].GetName() != "alpha" || themes[1].GetName() != "beta" {
		t.Fatalf("themes %+v", themes)
	}
	if themes[0].GetId() != themeID(f.c.CommanderID, 1) || themes[0].GetIconImageMd5() != "iconalpha" {
		t.Fatalf("theme id/md5 %+v", themes[0])
	}
	// Overwrite same slot replaces name.
	f.save(t, 1, "alpha2")
	if got := f.themes(t); len(got) != 2 || got[0].GetName() != "alpha2" {
		t.Fatalf("after overwrite %+v", got)
	}
	// Delete existing, then deleting again refused; former-theme delete too.
	must(t, f.g.handleDeleteThemeTemplate(f.c, &protobuf.CS_19123{Pos: proto.Uint32(1)}))
	must(t, f.g.handleDeleteThemeTemplate(f.c, &protobuf.CS_19123{Pos: proto.Uint32(1)}))
	must(t, f.g.handleDeleteDormTheme(f.c, &protobuf.CS_19022{Id: proto.Uint32(2)}))
	must(t, f.g.handleDeleteDormTheme(f.c, &protobuf.CS_19022{Id: proto.Uint32(2)}))
	if got := f.themes(t); len(got) != 0 {
		t.Fatalf("after deletes %+v", got)
	}
}

func TestThemes172ShareShopLikeCollect(t *testing.T) {
	f := themes172Fixture(t)
	share := func(pos uint32) {
		t.Helper()
		must(t, f.g.handleShareThemeTemplate(f.c, &protobuf.CS_19111{Pos: proto.Uint32(pos)}))
	}
	unshare := func(pos uint32) {
		t.Helper()
		must(t, f.g.handleUnshareThemeTemplate(f.c, &protobuf.CS_19125{Pos: proto.Uint32(pos)}))
	}
	// Sharing/unsharing a missing slot refused.
	share(1)
	unshare(1)
	for pos := uint32(1); pos <= 3; pos++ {
		f.save(t, pos, "theme")
	}
	share(1)
	share(1) // already shared refused
	share(2)
	share(3) // over maxSharedThemes refused
	if got := f.shared(t); len(got) != maxSharedThemes {
		t.Fatalf("shared %d, want %d", len(got), maxSharedThemes)
	}
	// Shop pages and orders succeed; bad page/num/type refused.
	for _, typ := range []uint32{themeShopOldest, themeShopNewest, themeShopHottest, themeShopColdest, themeShopRandom} {
		must(t, f.g.handleThemeShop(f.c, &protobuf.CS_19117{
			Typ: proto.Int32(int32(typ)), Page: proto.Int32(1), Num: proto.Int32(10),
		}))
	}
	must(t, f.g.handleThemeShop(f.c, &protobuf.CS_19117{Typ: proto.Int32(1), Page: proto.Int32(0), Num: proto.Int32(10)}))
	must(t, f.g.handleThemeShop(f.c, &protobuf.CS_19117{Typ: proto.Int32(1), Page: proto.Int32(int32(themeShopMaxPages + 1)), Num: proto.Int32(10)}))
	must(t, f.g.handleThemeShop(f.c, &protobuf.CS_19117{Typ: proto.Int32(999999), Page: proto.Int32(1), Num: proto.Int32(10)}))
	id := themeID(f.c.CommanderID, 1)
	upload := f.themes(t)[0].GetUploadTime()
	if upload == 0 {
		t.Fatal("shared theme has no upload time")
	}
	// Own template: view/previews ok, like/collect own refused.
	must(t, f.g.handleThemeTemplate(f.c, &protobuf.CS_19113{ThemeId: proto.String(id)}))
	must(t, f.g.handleThemeTemplate(f.c, &protobuf.CS_19113{ThemeId: proto.String("nope")}))
	must(t, f.g.handleThemePreviews(f.c, &protobuf.CS_19131{IdList: []string{id, "nope"}}))
	must(t, f.g.handleLikeThemeTemplate(f.c, &protobuf.CS_19121{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload)}))
	must(t, f.g.handleCollectThemeTemplate(f.c, &protobuf.CS_19119{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload)}))
	// Another commander likes and collects once; repeats refused.
	manualSQL(t, f.g, "CREATE TEMP TABLE cmd172 AS SELECT * FROM commanders WHERE id=?", f.c.CommanderID)
	manualSQL(t, f.g, "UPDATE cmd172 SET id=999999, account_id=999999, name='other'")
	manualSQL(t, f.g, "INSERT INTO commanders SELECT * FROM cmd172")
	other := &connection.Client{CommanderID: 999999}
	must(t, f.g.handleLikeThemeTemplate(other, &protobuf.CS_19121{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload + 1)}))
	must(t, f.g.handleLikeThemeTemplate(other, &protobuf.CS_19121{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload)}))
	must(t, f.g.handleLikeThemeTemplate(other, &protobuf.CS_19121{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload)}))
	must(t, f.g.handleCollectThemeTemplate(other, &protobuf.CS_19119{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload)}))
	must(t, f.g.handleCollectThemeTemplate(other, &protobuf.CS_19119{ThemeId: proto.String(id), UploadTime: proto.Uint32(upload)}))
	must(t, f.g.handleCollectedThemes(other, &protobuf.CS_19115{Typ: proto.Int32(3)}))
	rows := f.shared(t)
	found := false
	for _, row := range rows {
		if row.ThemeID == id {
			found = true
			if row.LikeCount != 1 || row.FavCount != 1 {
				t.Fatalf("like/fav counts %+v", row)
			}
		}
	}
	if !found {
		t.Fatalf("shared rows %+v", rows)
	}
	// Uncollect once, again refused.
	must(t, f.g.handleUncollectThemeTemplate(other, &protobuf.CS_19127{ThemeId: proto.String(id)}))
	must(t, f.g.handleUncollectThemeTemplate(other, &protobuf.CS_19127{ThemeId: proto.String(id)}))
	// Unshare drops it from shop; unsharing again refused; slot 3 can share now.
	unshare(1)
	unshare(1)
	if got := f.shared(t); len(got) != 1 {
		t.Fatalf("shared after unshare %d", len(got))
	}
	share(3)
	if got := f.shared(t); len(got) != maxSharedThemes {
		t.Fatalf("shared after re-share %d", len(got))
	}
	// Saving over a shared slot unshares it.
	f.save(t, 2, "replaced")
	if got := f.shared(t); len(got) != 1 {
		t.Fatalf("shared after overwrite %d", len(got))
	}
}

func TestThemes172ReportStorageVisit(t *testing.T) {
	f := themes172Fixture(t)
	f.save(t, 1, "reportme")
	must(t, f.g.handleShareThemeTemplate(f.c, &protobuf.CS_19111{Pos: proto.Uint32(1)}))
	id := themeID(f.c.CommanderID, 1)
	// Report with wrong target refused, right target logged.
	must(t, f.g.handleReportThemeTemplate(f.c, &protobuf.CS_19129{
		ThemeId: proto.String(id), TargetId: proto.Uint32(999999),
		ThemeName: proto.String("reportme"), Reason: proto.Uint32(1),
	}))
	must(t, f.g.handleReportThemeTemplate(f.c, &protobuf.CS_19129{
		ThemeId: proto.String(id), TargetId: proto.Uint32(f.c.CommanderID),
		ThemeName: proto.String("reportme"), Reason: proto.Uint32(1),
	}))
	must(t, f.g.handleReportThemeTemplate(f.c, &protobuf.CS_19129{
		ThemeId: proto.String("nope"), TargetId: proto.Uint32(f.c.CommanderID),
	}))
	// No OSS bucket: storage refused.
	must(t, f.g.handleThemeStorage(f.c, &protobuf.CS_19103{}))
	// Visiting a non-friend / unknown commander: lv 0 reply, no error.
	must(t, f.g.handleVisitBackyard(f.c, &protobuf.CS_19101{UserId: proto.Uint32(999999)}))
	must(t, f.g.handleVisitBackyard(f.c, &protobuf.CS_19101{UserId: proto.Uint32(f.c.CommanderID)}))
}
