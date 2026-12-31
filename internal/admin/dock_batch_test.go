package admin

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
)

func TestDockBatchRoute(t *testing.T) {
	api := newGMAPI(t)
	ctx := t.Context()
	p, err := api.store.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 51002, Name: "BatchTest", StarterShip: 101171, RegisteredAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	ship, err := api.store.CreateShip(ctx, db.CreateShipParams{CommanderID: p.ID, TemplateID: 101171, Level: 1, MaxLevel: 100, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/commanders/%d/dock/batch", p.ID)
	body := map[string]any{"ids": []uint32{ship.ID}}
	for _, want := range []bool{true, false} {
		body["locked"] = want
		for range 2 {
			if ans := api.expect(200, http.MethodPost, path, body); ans["ok"] != true {
				t.Fatalf("reply %v", ans)
			}
			got, err := api.store.GetShip(ctx, db.GetShipParams{ID: ship.ID, CommanderID: p.ID})
			if err != nil || got.IsLocked != want {
				t.Fatalf("want locked=%t, got %t, err=%v", want, got.IsLocked, err)
			}
			delete(body, "locked") // keep
		}
	}
	body["locked"] = "false"
	api.expect(400, http.MethodPost, path, body)
	api.expect(400, http.MethodPost, path, map[string]any{"ids": []uint32{}, "locked": true})
	api.expect(404, http.MethodPost, path, map[string]any{"ids": []uint32{ship.ID, ship.ID + 1}, "locked": true})
}
