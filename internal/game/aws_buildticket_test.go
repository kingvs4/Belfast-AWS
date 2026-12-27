package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// A3b (夜班修复窗口 2026-12-06): activity 1000152, the free build ticket (type
// 80, config_data [16], config_client [220008]) pays builds of pool 16
// (activity 1000147) one ticket each. Static evidence only.

const (
	btActivity = 1000152
	btTicket   = 220008
)

func btGrant(t *testing.T, game *Game, commander, amount uint32) {
	t.Helper()
	if err := game.DB.AddVirtualItem(context.Background(), db.AddVirtualItemParams{CommanderID: commander, ItemID: btTicket, Amount: amount}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildTicketPaysABuildOfItsPool(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, abActivity)
	openForTest(t, btActivity)
	abFund(t, game, player.ID, 100000, 100)
	btGrant(t, game, player.ID, 3)
	gold, cubes := abGold(t, game, player.ID), abCubes(t, game, player.ID)
	abRolls(t, 0.005, 0.5)

	// SC_11200: the ticket activity's data1 is the tickets held
	if info := activityPTInfo(t, game, player, btActivity); info.GetData1() != 3 {
		t.Fatalf("ticket activity data1 %d, the wallet holds 3", info.GetData1())
	}
	if err := abBuild(game, client, 2, 1); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 2 {
		t.Fatalf("%d builds, want 2", n)
	}
	if got := walletPT(t, game, player.ID, btTicket); got != 1 {
		t.Fatalf("tickets left %d, want 1", got)
	}
	if abGold(t, game, player.ID) != gold || abCubes(t, game, player.ID) != cubes {
		t.Fatalf("a ticket build took gold %d (was %d) or cubes %d (was %d)", abGold(t, game, player.ID), gold, abCubes(t, game, player.ID), cubes)
	}
	if st := state(t, game, player.ID, abActivity); st.Data1 != 2 {
		t.Fatalf("limited pool data1 %d, want 2", st.Data1)
	}
	if info := activityPTInfo(t, game, player, btActivity); info.GetData1() != 1 {
		t.Fatalf("ticket activity data1 after the builds %d, want 1", info.GetData1())
	}

	// two builds with one ticket: nothing happens, nothing is paid in gold either
	if err := abBuild(game, client, 2, 1); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 2 || walletPT(t, game, player.ID, btTicket) != 1 || abGold(t, game, player.ID) != gold || state(t, game, player.ID, abActivity).Data1 != 2 {
		t.Fatalf("a build the tickets can't pay changed something: %d builds", n)
	}
	// one build with the last ticket, then none left
	if err := abBuild(game, client, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := abBuild(game, client, 1, 1); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 3 || walletPT(t, game, player.ID, btTicket) != 0 {
		t.Fatalf("%d builds, tickets %d", n, walletPT(t, game, player.ID, btTicket))
	}
}

func TestBuildTicketIsRefusedWhileItsActivityIsClosed(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, abActivity) // 1000152 stays closed
	abFund(t, game, player.ID, 100000, 100)
	btGrant(t, game, player.ID, 5)
	abRolls(t, 0.005, 0.5)
	if err := abBuild(game, client, 1, 1); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 0 || walletPT(t, game, player.ID, btTicket) != 5 || state(t, game, player.ID, abActivity).Data1 != 0 {
		t.Fatalf("tickets paid while their activity is closed: %d builds, %d tickets", n, walletPT(t, game, player.ID, btTicket))
	}
	// the tickets are in the wallet all the same, and the gold way still works
	if err := abBuild(game, client, 1, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 1 {
		t.Fatalf("%d builds paid with gold, want 1", n)
	}
}
