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

// Patch 164: the seven appreciation handlers (gallery / music unlock and
// like, manga read and like, music player). Every shipped gallery and music
// entry is open from the start with no cost, so the locked cases temporarily
// rewrite one real entry and restore it afterwards.
type appreciation164 struct {
	g       *Game
	c       *connection.Client
	gallery uint32
	music   uint32
	manga   uint32
	unknown uint32
}

func appreciation164Fixture(t *testing.T) *appreciation164 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	f := &appreciation164{g: g, c: &connection.Client{CommanderID: player.ID}}
	gallery := slices.Sorted(maps.Keys(galleryEntries))
	music := slices.Sorted(maps.Keys(musicEntries))
	cartoon := slices.Sorted(maps.Keys(cartoonEntries))
	if len(gallery) == 0 || len(music) == 0 || len(cartoon) == 0 {
		t.Fatal("need gallery, music and cartoon entries")
	}
	f.gallery, f.music = gallery[0], music[0]
	for _, id := range cartoon {
		if id > 32 {
			f.manga = id
			break
		}
	}
	if f.manga == 0 {
		t.Fatal("need a cartoon id past the first mark word")
	}
	f.unknown = cartoon[len(cartoon)-1] + 1000
	if _, ok := galleryEntries[f.unknown]; ok {
		t.Fatal("unknown id collides with a gallery entry")
	}
	if _, ok := musicEntries[f.unknown]; ok {
		t.Fatal("unknown id collides with a music entry")
	}
	return f
}

// lock rewrites one entry as level-gated with a gold cost, restored on cleanup.
func (f *appreciation164) lock(t *testing.T, entries map[uint32]appreciationEntry, id, cost uint32) {
	t.Helper()
	old := entries[id]
	t.Cleanup(func() { entries[id] = old })
	entries[id] = appreciationEntry{
		UnlockLevel: []uint32{10, 1},
		UnlockCost:  [][]uint32{{dropTypeResource, ResourceGold, cost}},
	}
}

func (f *appreciation164) level(t *testing.T, level uint32) {
	t.Helper()
	manualSQL(t, f.g, "UPDATE commanders SET level = ? WHERE id = ?", level, f.c.CommanderID)
}

func (f *appreciation164) gold(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.c.CommanderID, ResourceGold)
}

func (f *appreciation164) has(t *testing.T, kind, id uint32) bool {
	t.Helper()
	count, err := f.g.DB.CountAppreciation(t.Context(), db.CountAppreciationParams{
		CommanderID: f.c.CommanderID, Kind: kind, ItemID: id,
	})
	must(t, err)
	return count > 0
}

func (f *appreciation164) login(t *testing.T) (*protobuf.APPRECIATIONINFO, []uint32, []uint32) {
	t.Helper()
	info, read, liked, err := appreciationLogin(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	return info, read, liked
}

func TestAppreciation164Unlock(t *testing.T) {
	f := appreciation164Fixture(t)
	kinds := []struct {
		name    string
		entries map[uint32]appreciationEntry
		id      uint32
		kind    uint32
		unlock  func(uint32) error
	}{
		{"gallery", galleryEntries, f.gallery, appreciationGalleryUnlocked, func(id uint32) error {
			return f.g.handleGalleryUnlock(f.c, &protobuf.CS_17501{Id: proto.Uint32(id)})
		}},
		{"music", musicEntries, f.music, appreciationMusicUnlocked, func(id uint32) error {
			return f.g.handleMusicUnlock(f.c, &protobuf.CS_17503{Id: proto.Uint32(id)})
		}},
	}
	for _, tc := range kinds {
		cost := f.gold(t) + 1
		f.lock(t, tc.entries, tc.id, cost)
		f.level(t, 9)
		must(t, tc.unlock(tc.id))
		if f.has(t, tc.kind, tc.id) || f.gold(t) != cost-1 {
			t.Fatalf("%s unlocked below its level", tc.name)
		}
		f.level(t, 10)
		must(t, tc.unlock(tc.id)) // one gold short: refused, nothing spent
		if f.has(t, tc.kind, tc.id) || f.gold(t) != cost-1 {
			t.Fatalf("%s unlocked without paying", tc.name)
		}
		must(t, f.g.DB.AddResource(t.Context(), db.AddResourceParams{
			CommanderID: f.c.CommanderID, ResourceID: ResourceGold, Amount: 1,
		}))
		must(t, tc.unlock(tc.id))
		if !f.has(t, tc.kind, tc.id) || f.gold(t) != 0 {
			t.Fatalf("%s unlock did not record or charge exactly", tc.name)
		}
		must(t, tc.unlock(tc.id)) // duplicate: refused, no second charge
		if f.gold(t) != 0 {
			t.Fatalf("%s duplicate unlock charged again", tc.name)
		}
		must(t, tc.unlock(f.unknown))
		if f.has(t, tc.kind, f.unknown) {
			t.Fatalf("%s unlocked an unknown id", tc.name)
		}
	}
	info, _, _ := f.login(t)
	if !slices.Contains(info.GetGallerys(), f.gallery) || !slices.Contains(info.GetMusics(), f.music) {
		t.Fatalf("login lists miss unlocks: %+v", info)
	}
}

func TestAppreciation164Like(t *testing.T) {
	f := appreciation164Fixture(t)
	kinds := []struct {
		name         string
		entries      map[uint32]appreciationEntry
		id           uint32
		unlockedKind uint32
		likedKind    uint32
		like         func(uint32, uint32) error
	}{
		{"gallery", galleryEntries, f.gallery, appreciationGalleryUnlocked, appreciationGalleryLiked,
			func(id, action uint32) error {
				return f.g.handleGalleryLike(f.c, &protobuf.CS_17505{Id: proto.Uint32(id), Action: proto.Uint32(action)})
			}},
		{"music", musicEntries, f.music, appreciationMusicUnlocked, appreciationMusicLiked,
			func(id, action uint32) error {
				return f.g.handleMusicLike(f.c, &protobuf.CS_17507{Id: proto.Uint32(id), Action: proto.Uint32(action)})
			}},
	}
	for _, tc := range kinds {
		// Open from the start: like, repeat, invalid action, unlike, repeat.
		must(t, tc.like(tc.id, appreciationLike))
		must(t, tc.like(tc.id, appreciationLike))
		if !f.has(t, tc.likedKind, tc.id) {
			t.Fatalf("%s like not recorded", tc.name)
		}
		must(t, tc.like(tc.id, 2))
		if !f.has(t, tc.likedKind, tc.id) {
			t.Fatalf("%s invalid action changed the like", tc.name)
		}
		must(t, tc.like(tc.id, appreciationUnlike))
		must(t, tc.like(tc.id, appreciationUnlike))
		if f.has(t, tc.likedKind, tc.id) {
			t.Fatalf("%s unlike not recorded", tc.name)
		}
		must(t, tc.like(f.unknown, appreciationLike))
		if f.has(t, tc.likedKind, f.unknown) {
			t.Fatalf("%s liked an unknown id", tc.name)
		}
		// Locked: liking is refused until the entry is unlocked, but
		// unliking a liked entry still goes through.
		f.lock(t, tc.entries, tc.id, 0)
		must(t, tc.like(tc.id, appreciationLike))
		if f.has(t, tc.likedKind, tc.id) {
			t.Fatalf("%s liked while locked", tc.name)
		}
		_, err := f.g.DB.AddAppreciation(t.Context(), db.AddAppreciationParams{
			CommanderID: f.c.CommanderID, Kind: tc.unlockedKind, ItemID: tc.id,
		})
		must(t, err)
		must(t, tc.like(tc.id, appreciationLike))
		if !f.has(t, tc.likedKind, tc.id) {
			t.Fatalf("%s like after unlock not recorded", tc.name)
		}
	}
	info, _, _ := f.login(t)
	if !slices.Contains(info.GetFavorGallerys(), f.gallery) || !slices.Contains(info.GetFavorMusics(), f.music) {
		t.Fatalf("login lists miss likes: %+v", info)
	}
}

func TestAppreciation164Manga(t *testing.T) {
	f := appreciation164Fixture(t)
	read := func(id uint32) error {
		return f.g.handleMangaRead(f.c, &protobuf.CS_17509{Id: proto.Uint32(id)})
	}
	like := func(id, action uint32) error {
		return f.g.handleMangaLike(f.c, &protobuf.CS_17511{Id: proto.Uint32(id), Action: proto.Uint32(action)})
	}
	must(t, read(f.unknown))
	must(t, like(f.unknown, appreciationLike))
	if f.has(t, appreciationMangaRead, f.unknown) || f.has(t, appreciationMangaLiked, f.unknown) {
		t.Fatal("unknown manga recorded")
	}
	must(t, read(f.manga))
	must(t, read(f.manga))
	must(t, like(f.manga, appreciationLike))
	must(t, like(f.manga, 2))
	if !f.has(t, appreciationMangaRead, f.manga) || !f.has(t, appreciationMangaLiked, f.manga) {
		t.Fatal("manga read/like not recorded")
	}
	_, readMarks, likedMarks := f.login(t)
	word, bit := int((f.manga-1)/32), uint32(1)<<((f.manga-1)%32)
	if len(readMarks) <= word || readMarks[word]&bit == 0 {
		t.Fatalf("read mark %v misses manga %d", readMarks, f.manga)
	}
	if len(likedMarks) <= word || likedMarks[word]&bit == 0 {
		t.Fatalf("like mark %v misses manga %d", likedMarks, f.manga)
	}
	must(t, like(f.manga, appreciationUnlike))
	_, readMarks, likedMarks = f.login(t)
	if len(readMarks) <= word || readMarks[word]&bit == 0 || (len(likedMarks) > word && likedMarks[word]&bit != 0) {
		t.Fatalf("unlike changed the wrong mark: read %v liked %v", readMarks, likedMarks)
	}
}

func TestAppreciation164Player(t *testing.T) {
	f := appreciation164Fixture(t)
	set := func(no, mode uint32) error {
		return f.g.handleMusicPlayer(f.c, &protobuf.CS_17513{
			MusicNo: proto.Uint32(no), MusicMode: proto.Uint32(mode),
		})
	}
	check := func(no, mode uint32) {
		t.Helper()
		info, _, _ := f.login(t)
		if info.GetMusicNo() != no || info.GetMusicMode() != mode {
			t.Fatalf("player = %d/%d, want %d/%d", info.GetMusicNo(), info.GetMusicMode(), no, mode)
		}
	}
	must(t, set(musicAlbumNone, 0))
	check(musicAlbumNone, 0)
	must(t, set(musicAlbumFavor, musicModes-1))
	check(musicAlbumFavor, musicModes-1)
	must(t, set(f.music, 1))
	check(f.music, 1)
	must(t, set(f.unknown, 1))
	check(f.music, 1)
	must(t, set(musicAlbumFavor, musicModes))
	check(f.music, 1)
}
