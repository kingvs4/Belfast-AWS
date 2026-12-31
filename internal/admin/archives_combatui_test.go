package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/game"
	"github.com/ggmolly/belfast/internal/region"
)

func TestArchiveCombatUIDetails(t *testing.T) {
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := game.LoadGameData(); err != nil {
		t.Fatal(err)
	}
	store, err := db.Open(filepath.Join(t.TempDir(), "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	p, err := store.CreateCommander(t.Context(), db.CreateCommanderParams{AccountID: 51003, Name: "ArchiveTest", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Game: &game.Game{DB: store}, Store: store}
	routes := map[string]func(*http.Request) (any, error){}
	s.registerArchives(func(pattern string, handler func(*http.Request) (any, error)) {
		routes[pattern] = handler
	})
	call := func(method, suffix, body string) any {
		t.Helper()
		path := "/api/commanders/{id}/archives/" + suffix
		handler := routes[method+" "+path]
		if handler == nil {
			t.Fatalf("missing route %s", path)
		}
		id := fmt.Sprint(p.ID)
		req := httptest.NewRequest(method, strings.Replace(path, "{id}", id, 1), strings.NewReader(body))
		req.SetPathValue("id", id)
		req.Header.Set("Content-Type", "application/json")
		data, err := handler(req)
		if err != nil {
			t.Fatalf("%s: %v", suffix, err)
		}
		return data
	}
	const theme = `{"type":31,"id":102}`
	call(http.MethodPost, "frames", theme)
	call(http.MethodPost, "frames/wear", theme)
	details := call(http.MethodGet, "details", "").(archiveDetails)
	count := 0
	for _, item := range details.Catalog {
		if item.Type == 31 {
			count++
			if item.ID <= 101 || item.Name == "" || strings.HasPrefix(item.Name, "#") {
				t.Fatalf("unexpected catalog entry %+v", item)
			}
		}
	}
	if count != 29 || len(details.Frames) != 1 {
		t.Fatalf("battle UI catalog=%d owned=%v", count, details.Frames)
	}
	got := details.Frames[0]
	if got.Type != 31 || got.ID != 102 || got.Name != "赛博纪元" || !got.Worn {
		t.Fatalf("owned theme: %+v", got)
	}
	call(http.MethodPost, "frames/remove", theme)
	if frames := call(http.MethodGet, "details", "").(archiveDetails).Frames; len(frames) != 0 {
		t.Fatalf("after removal: %+v", frames)
	}
}
