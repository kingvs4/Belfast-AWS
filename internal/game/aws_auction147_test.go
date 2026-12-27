package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// Patch 147: the auction entrance (auction.go): CS_23430 handleAuctionGameInit,
// CS_23420 handleAuctionGamePreorderBox, CS_23422 handleAuctionGameOpenBox,
// CS_23424 handleAuctionGameShowMatchWarningTip and CS_23426
// handleAuctionGameGetRelief, never called by a test so far. No change to the
// game code. The replies can't be read from the game package (the client's
// buffers are unexported): the stored state is read back, a refused request
// must leave it as it was.

// ac147Target is the auction activity (type 136) of the table with the lowest
// id; every type 136 activity is closed until open is called, and all are
// restored when the test ends.
func ac147Target(t *testing.T) (uint32, func(window gamedata.Window, open bool)) {
	t.Helper()
	var ids []uint32
	for _, id := range slices.Sorted(maps.Keys(activityConfigs)) {
		if activityConfigs[id].Type == activityTypeAuctionGame {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		t.Fatal("no auction activity (type 136) in the table")
	}
	original := map[uint32]activityConfig{}
	for _, id := range ids {
		original[id] = activityConfigs[id]
	}
	t.Cleanup(func() {
		for id, config := range original {
			activityConfigs[id] = config
		}
	})
	for _, id := range ids {
		config := original[id]
		config.Time = gamedata.Window{}
		activityConfigs[id] = config
	}
	target := ids[0]
	return target, func(window gamedata.Window, open bool) {
		t.Helper()
		config := original[target]
		config.Time = gamedata.Window{}
		if open {
			config.Time = window
		}
		activityConfigs[target] = config
		if _, got := openActivity(target, time.Now()); got != open {
			t.Fatalf("auction %d: open %v, want %v", target, got, open)
		}
	}
}

var ac147Always = gamedata.Window{Always: true}

// ac147Fixture is a commander with the game data loaded.
func ac147Fixture(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return g, &connection.Client{CommanderID: player.ID}
}

// ac147Seed stores state for the commander (ResetDay today unless set, so
// that the daily counts stay).
func ac147Seed(t *testing.T, g *Game, c *connection.Client, state db.CommanderAuction) db.CommanderAuction {
	t.Helper()
	state.CommanderID = c.CommanderID
	if state.ResetDay == 0 {
		state.ResetDay = startOfDay(time.Now()).Unix()
	}
	must(t, saveAuctionState(context.Background(), g.DB.Queries, state))
	return ac147Load(t, g, c)
}

func ac147Load(t *testing.T, g *Game, c *connection.Client) db.CommanderAuction {
	t.Helper()
	state, err := g.DB.Queries.GetAuction(context.Background(), c.CommanderID)
	must(t, err)
	return state
}

func ac147Same(t *testing.T, what string, got, want db.CommanderAuction) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: state\n%+v\nwant\n%+v", what, got, want)
	}
}

// ac147Setting sets auction setting key to value until the test ends.
func ac147Setting(t *testing.T, key string, value uint32) {
	t.Helper()
	was, had := auction.settings[key]
	t.Cleanup(func() {
		if had {
			auction.settings[key] = was
		} else {
			delete(auction.settings, key)
		}
	})
	auction.settings[key] = value
}

func TestAC147Init(t *testing.T) {
	g, c := ac147Fixture(t)
	_, switchTo := ac147Target(t)
	for _, open := range []bool{false, true} {
		switchTo(ac147Always, open)
		must(t, g.handleAuctionGameInit(c, nil))
		if _, err := g.DB.Queries.GetAuction(context.Background(), c.CommanderID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("open %v: init stored a state (%v)", open, err)
		}
	}
	// stored, with a profit beyond int32: answered, nothing changes
	seeded := ac147Seed(t, g, c, db.CommanderAuction{Gold: 7, AccProfit: 1 << 40, ItemList: db.IDList{3}})
	must(t, g.handleAuctionGameInit(c, nil))
	ac147Same(t, "init", ac147Load(t, g, c), seeded)
}

func TestAC147Preorder(t *testing.T) {
	g, c := ac147Fixture(t)
	id, switchTo := ac147Target(t)
	price := auctionSetting("preorder_price")
	if price == 0 || auctionSetting("preorder_open") != 1 {
		t.Fatalf("preorder price %d open %d", price, auctionSetting("preorder_open"))
	}
	preorder := func() { t.Helper(); must(t, g.handleAuctionGamePreorderBox(c, nil)) }
	refusedWith := func(what string) {
		t.Helper()
		before := ac147Load(t, g, c)
		preorder()
		ac147Same(t, what, ac147Load(t, g, c), before)
	}

	// closed
	switchTo(ac147Always, false)
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id, Gold: price * 2})
	refusedWith("closed")

	switchTo(ac147Always, true)
	// the coins were kept for another auction activity: a new state, no coins
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id + 1, Gold: price * 2})
	refusedWith("another activity's coins")
	// one coin short
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id, Gold: price - 1})
	refusedWith("one coin short")
	// preorder_open off
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id, Gold: price})
	func() {
		ac147Setting(t, "preorder_open", 0)
		refusedWith("preorder off")
	}()
	auction.settings["preorder_open"] = 1

	// just enough
	now := time.Now()
	preorder()
	state := ac147Load(t, g, c)
	if state.Gold != 0 || state.PreBuyState != 1 || state.PreTimestamp != nextDay(now).Unix() || state.PreLine < auctionGridLines {
		t.Fatalf("ordered: gold %d state %d timestamp %d (want %d) lines %d", state.Gold, state.PreBuyState, state.PreTimestamp, nextDay(now).Unix(), state.PreLine)
	}
	var lot auctionLot
	if err := json.Unmarshal([]byte(state.PreBox), &lot.Items); err != nil || len(lot.Items) == 0 {
		t.Fatalf("box %q: %v", state.PreBox, err)
	}
	for _, item := range lot.Items {
		if _, ok := auction.collection[item.ID]; !ok {
			t.Fatalf("box item %d not in auction_collection", item.ID)
		}
	}

	// a box waits: refused even with the coins
	state.Gold = price * 3
	ac147Seed(t, g, c, state)
	refusedWith("a box waits")

	// the activity's last day
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id, Gold: price})
	last := gamedata.Window{Start: now.Add(-48 * time.Hour), End: nextDay(now).Add(-time.Second)}
	if !sameServerDay(now, last.End) {
		t.Fatal("the last day's end isn't today")
	}
	switchTo(last, true)
	refusedWith("last day")
	// the day before the last: ordered
	switchTo(gamedata.Window{Start: now.Add(-48 * time.Hour), End: nextDay(now).Add(24 * time.Hour)}, true)
	preorder()
	if got := ac147Load(t, g, c); got.PreBuyState != 1 || got.Gold != 0 {
		t.Fatalf("day before the last: state %d gold %d", got.PreBuyState, got.Gold)
	}
}

func TestAC147OpenBox(t *testing.T) {
	g, c := ac147Fixture(t)
	id, switchTo := ac147Target(t)
	a, b := auction.collection[1], auction.collection[3]
	if a.Value == 0 || b.Value == 0 {
		t.Fatalf("collection 1 / 3 values %d %d", a.Value, b.Value)
	}
	const box = `[{"uid":1,"id":1,"x":1,"y":1},{"uid":2,"id":3,"x":2,"y":1}]`
	open := func() { t.Helper(); must(t, g.handleAuctionGameOpenBox(c, nil)) }
	refusedWith := func(what string) {
		t.Helper()
		before := ac147Load(t, g, c)
		open()
		ac147Same(t, what, ac147Load(t, g, c), before)
	}
	now := time.Now().Unix()
	waiting := db.CommanderAuction{ActivityID: id, Gold: 100, ItemList: db.IDList{3, 5}, PreBuyState: 1, PreTimestamp: now + 3600, PreBox: box}

	switchTo(ac147Always, true)
	ac147Seed(t, g, c, waiting)
	refusedWith("not yet")

	waiting.PreTimestamp = now - 1
	switchTo(ac147Always, false)
	ac147Seed(t, g, c, waiting)
	refusedWith("closed")

	switchTo(ac147Always, true)
	open()
	got := ac147Load(t, g, c)
	if want := 100 + a.Value + b.Value; got.Gold != want {
		t.Fatalf("opened: gold %d, want %d", got.Gold, want)
	}
	if !slices.Equal(got.ItemList, db.IDList{1, 3, 5}) {
		t.Fatalf("opened: logbook %v, want [1 3 5]", got.ItemList)
	}
	if got.PreBuyState != 0 || got.PreTimestamp != 0 || got.PreBox != "" || got.PreLine != 0 {
		t.Fatalf("opened: box left %d %d %q %d", got.PreBuyState, got.PreTimestamp, got.PreBox, got.PreLine)
	}
	refusedWith("opened twice")

	// the coins stop at the ceiling
	ceiling := auctionSetting("currency_ceiling")
	waiting.Gold = ceiling - 10
	ac147Seed(t, g, c, waiting)
	open()
	if got := ac147Load(t, g, c); got.Gold != ceiling {
		t.Fatalf("ceiling: gold %d, want %d", got.Gold, ceiling)
	}

	// a broken box fails the handler and changes nothing
	waiting.Gold, waiting.PreBox = 100, "{broken"
	before := ac147Seed(t, g, c, waiting)
	if err := g.handleAuctionGameOpenBox(c, nil); err == nil {
		t.Fatal("broken box: no error")
	}
	ac147Same(t, "broken box", ac147Load(t, g, c), before)
}

func TestAC147Relief(t *testing.T) {
	g, c := ac147Fixture(t)
	id, switchTo := ac147Target(t)
	payment, count, limit := auctionSetting("relief_payment"), auctionSetting("relief_payment_count"), auctionSetting("relief_payment_limit")
	if payment == 0 || count == 0 || limit == 0 {
		t.Fatalf("relief %d × %d under %d", payment, count, limit)
	}
	relief := func() { t.Helper(); must(t, g.handleAuctionGameGetRelief(c, nil)) }
	refusedWith := func(what string) {
		t.Helper()
		before := ac147Load(t, g, c)
		relief()
		ac147Same(t, what, ac147Load(t, g, c), before)
	}

	switchTo(ac147Always, false)
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id})
	refusedWith("closed")

	switchTo(ac147Always, true)
	ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id, Gold: limit})
	refusedWith("at the limit")

	for i := uint32(0); i < count; i++ {
		state := ac147Load(t, g, c)
		state.Gold = limit - 1
		ac147Seed(t, g, c, state)
		relief()
		got := ac147Load(t, g, c)
		if got.Gold != auctionAddGold(limit-1, int64(payment)) || got.GetReliefNum != i+1 {
			t.Fatalf("relief %d: gold %d num %d", i+1, got.Gold, got.GetReliefNum)
		}
	}
	state := ac147Load(t, g, c)
	state.Gold = 0
	ac147Seed(t, g, c, state)
	refusedWith("none left today")

	// a new day: the count starts again
	state = ac147Load(t, g, c)
	state.ResetDay = startOfDay(time.Now()).AddDate(0, 0, -1).Unix()
	ac147Seed(t, g, c, state)
	relief()
	if got := ac147Load(t, g, c); got.GetReliefNum != 1 || got.Gold != payment || got.ResetDay != startOfDay(time.Now()).Unix() {
		t.Fatalf("next day: num %d gold %d reset %d", got.GetReliefNum, got.Gold, got.ResetDay)
	}
}

func TestAC147WarningTip(t *testing.T) {
	g, c := ac147Fixture(t)
	id, switchTo := ac147Target(t)
	switchTo(ac147Always, false)
	before := ac147Seed(t, g, c, db.CommanderAuction{ActivityID: id, InactiveNum: 1, Gold: 9})
	must(t, g.handleAuctionGameShowMatchWarningTip(c, nil))
	ac147Same(t, "closed", ac147Load(t, g, c), before)

	switchTo(ac147Always, true)
	must(t, g.handleAuctionGameShowMatchWarningTip(c, nil))
	before.InactiveState = 1
	ac147Same(t, "warned", ac147Load(t, g, c), before)
}
