package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 124 (2026-12-12): the login, CS_11001, through its handler
// (game.go handleLoadPlayerData; before this no test called it). The login
// burst stays in the client's unexported buffers; what is checked is what
// the login stores and remembers: time-limited skins that ran out forgotten
// (and taken off the ships), the week known, the secondary password asked
// again on a login but not on a reconnect, the commander online with its
// last_online, its day changes watched. The test never closes the client
// (Close closes its connection, which a test client hasn't): it stops the
// day watch's timer itself.

func lgLogin(t *testing.T, g *Game, client *connection.Client, timestamp uint32) {
	t.Helper()
	must(t, g.handleLoadPlayerData(client, &protobuf.CS_11001{Timestamp: proto.Uint32(timestamp)}))
}

// lgUnwatch stops the day watch the login started for client.
func lgUnwatch(client *connection.Client) {
	if v, ok := dayWatches.Load(client); ok {
		watch := v.(*dayWatch)
		watch.mu.Lock()
		watch.closed = true
		if watch.timer != nil {
			watch.timer.Stop()
		}
		watch.mu.Unlock()
		dayWatches.Delete(client)
	}
}

func lgSkins(t *testing.T, g *Game, commander uint32) map[uint32]int64 {
	t.Helper()
	skins := map[uint32]int64{}
	// the raw rows: ListSkins hides the ones that ran out
	rows, err := g.DB.ListSkins(context.Background(), db.ListSkinsParams{CommanderID: commander, Now: 0})
	must(t, err)
	for _, row := range rows {
		skins[row.SkinID] = row.EndTime
	}
	return skins
}

func TestLoginHandlerWithoutCommander(t *testing.T) {
	g, _, _ := fullManualFixture(t)
	client := &connection.Client{}
	if err := g.handleLoadPlayerData(client, &protobuf.CS_11001{Timestamp: proto.Uint32(0)}); err == nil {
		t.Fatal("CS_11001 without a commander answered")
	}
	if _, ok := dayWatches.Load(client); ok {
		lgUnwatch(client)
		t.Fatal("CS_11001 without a commander watched its days")
	}
}

func TestLoginHandler(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	t.Cleanup(func() { lgUnwatch(client) })
	ctx := context.Background()
	start := time.Now()

	// two skins: one that ran out an hour ago, one good for another hour;
	// a ship wearing each
	skins := slices.Sorted(maps.Keys(shipSkins))
	if len(skins) < 2 {
		t.Fatalf("%d skins", len(skins))
	}
	expired, live := skins[0], skins[1]
	must(t, g.DB.SetSkin(ctx, db.SetSkinParams{CommanderID: id, SkinID: expired, EndTime: start.Add(-time.Hour).Unix()}))
	must(t, g.DB.SetSkin(ctx, db.SetSkinParams{CommanderID: id, SkinID: live, EndTime: start.Add(time.Hour).Unix()}))
	template := cmTemplate(t, cmMain, true)
	wearsExpired, wearsLive := ll79Ship(t, g, id, template), ll79Ship(t, g, id, template)
	manualSQL(t, g, "UPDATE ships SET skin_id = ? WHERE id = ?", expired, wearsExpired)
	manualSQL(t, g, "UPDATE ships SET skin_id = ? WHERE id = ?", live, wearsLive)
	manualSQL(t, g, "UPDATE commanders SET last_online = 0 WHERE id = ?", id)
	g.setSecondaryUnlocked(id, true)

	// a reconnect (timestamp 1): the secondary password stays entered
	lgLogin(t, g, client, 1)
	if !g.secondaryUnlocked(id) {
		t.Fatal("a reconnect asked for the secondary password again")
	}

	// the skin that ran out forgotten and taken off its ship, the other kept
	if got := lgSkins(t, g, id); len(got) != 1 || got[live] != start.Add(time.Hour).Unix() {
		t.Fatalf("skins after the login %v, want only %d", got, live)
	}
	if ship := cmShip(t, g, id, wearsExpired); ship.SkinID != 0 {
		t.Fatalf("the ship wearing the expired skin still wears %d", ship.SkinID)
	}
	if ship := cmShip(t, g, id, wearsLive); ship.SkinID != live {
		t.Fatalf("the ship wearing the live skin wears %d, want %d", ship.SkinID, live)
	}

	// online: in the online table, last_online stored, its days watched
	g.online.mu.Lock()
	online := g.online.clients[id] == client
	g.online.mu.Unlock()
	if !online {
		t.Fatal("the commander isn't online after the login")
	}
	commander, err := g.DB.GetCommander(ctx, id)
	must(t, err)
	if commander.LastOnline < start.Unix() || commander.LastOnline > time.Now().Unix() {
		t.Fatalf("last_online %d, want about %d", commander.LastOnline, start.Unix())
	}
	v, ok := dayWatches.Load(client)
	if !ok {
		t.Fatal("the login doesn't watch the client's days")
	}
	watch := v.(*dayWatch)
	watch.mu.Lock()
	scheduled := watch.timer != nil && !watch.closed
	watch.mu.Unlock()
	if !scheduled {
		t.Fatal("the login watches the client's days but schedules no midnight")
	}

	// the week known (a new commander is in the current week)
	weekStart := uint32(periodStart(start, week).Unix())
	if got, err := g.DB.GetWeeklyWeekStart(ctx, id); err != nil || got != weekStart {
		t.Fatalf("week start %d %v, want %d", got, err, weekStart)
	}

	// a login (timestamp 0) a week later: the secondary password asked again,
	// the week moved on
	must(t, g.DB.SetWeeklyWeekStart(ctx, db.SetWeeklyWeekStartParams{CommanderID: id, WeekStart: weekStart - 7*24*3600}))
	lgLogin(t, g, client, 0)
	if g.secondaryUnlocked(id) {
		t.Fatal("a login kept the secondary password entered")
	}
	if uint32(periodStart(time.Now(), week).Unix()) != weekStart {
		t.Skip("the week changed during the test")
	}
	if got, err := g.DB.GetWeeklyWeekStart(ctx, id); err != nil || got != weekStart {
		t.Fatalf("week start after a week %d %v, want %d", got, err, weekStart)
	}
}
