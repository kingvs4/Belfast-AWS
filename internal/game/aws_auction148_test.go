package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// Patch 148: an auction's settlement (auction_match.go settle) used the
// winner's bid at the end of the publicity, which leave had zeroed, and
// skipped a winner no longer watching: a winner who left during the
// publicity paid nothing for a losing bid, and when it was the last
// commander the match ended unsettled. The match is built by hand in the
// publicity phase; the deliveries the outbox queued are run directly
// (nothing dispatches them in a test) and the stored states read back.

const pt148Activity = 148

type pt148Fixture struct {
	g            *Game
	a, b         *connection.Client
	match        *auctionMatch
	pa, pb, bot  *auctionPlayer
	value, price uint32
}

// pt148Item is the collection item of lowest id with a value.
func pt148Item(t *testing.T) uint32 {
	t.Helper()
	for _, id := range slices.Sorted(maps.Keys(auction.collection)) {
		if auction.collection[id].Value > 0 {
			return id
		}
	}
	t.Fatal("no auction collection item with a value")
	return 0
}

// pt148Setup is a match in its publicity: commanders a and b (10000 coins
// each) and a bot; winner (a, b or the bot) won with the lot's value + 200.
func pt148Setup(t *testing.T, winner string) pt148Fixture {
	t.Helper()
	g, a := ac147Fixture(t)
	other, err := g.DB.CreateCommander(context.Background(), db.CreateCommanderParams{AccountID: 70148, Name: "Auction148", StarterShip: 101171, RegisteredAt: time.Now().Add(-time.Hour).Unix()})
	must(t, err)
	b := &connection.Client{CommanderID: other.ID}
	ac147Setting(t, "divided", 50)
	ac147Setting(t, "currency_ceiling", 1_000_000)
	ac147Seed(t, g, a, db.CommanderAuction{ActivityID: pt148Activity, Gold: 10000})
	ac147Seed(t, g, b, db.CommanderAuction{ActivityID: pt148Activity, Gold: 10000})

	f := pt148Fixture{g: g, a: a, b: b}
	lot := auctionLot{Items: []auctionItem{{UID: 1, ID: pt148Item(t), X: 1, Y: 1}}, Lines: 1}
	f.value = lot.value()
	f.price = f.value + 200
	f.match = &auctionMatch{game: g, activityID: pt148Activity, lot: lot, round: 1, phase: auctionPublicity, stamp: 7}
	seat := func(client *connection.Client) *auctionPlayer {
		s := &auctionSeat{commanderID: client.CommanderID, client: client, match: f.match}
		s.player = &auctionPlayer{id: client.CommanderID, seat: s, loaded: true, bid: 100}
		return s.player
	}
	f.pa, f.pb = seat(a), seat(b)
	f.bot = &auctionPlayer{id: auctionBotBase + 1, loaded: true, bid: 100}
	f.match.players = []*auctionPlayer{f.pa, f.pb, f.bot}
	switch winner {
	case "a":
		f.match.winner = f.pa
	case "b":
		f.match.winner = f.pb
	case "bot":
		f.match.winner = f.bot
	default:
		t.Fatalf("unknown winner %q", winner)
	}
	f.match.winner.bid = f.price
	f.match.price = f.price
	return f
}

// pt148Deliver runs what out queued, as the commanders' dispatchers would.
func pt148Deliver(t *testing.T, out auctionOutbox) {
	t.Helper()
	for _, delivery := range out {
		must(t, delivery.fn(delivery.client))
	}
}

func pt148Check(t *testing.T, f pt148Fixture, client *connection.Client, what string, gold uint32, profit int64, bought uint32) {
	t.Helper()
	state := ac147Load(t, f.g, client)
	if state.Gold != gold || state.AccProfit != profit || state.BuyNum != bought {
		t.Fatalf("%s: gold %d, acc_profit %d, buy_num %d; want %d, %d, %d", what, state.Gold, state.AccProfit, state.BuyNum, gold, profit, bought)
	}
	if bought > 0 && (state.AccBuyPrice != f.price || state.AccItemPrice != f.value) {
		t.Fatalf("%s: acc_buy_price %d, acc_item_price %d; want %d, %d", what, state.AccBuyPrice, state.AccItemPrice, f.price, f.value)
	}
}

// The winner leaves during the publicity, b still watches: the timer's
// settlement charges the winner its announced bid and pays b the dividend.
func TestPT148WinnerLeftDuringPublicity(t *testing.T) {
	f := pt148Setup(t, "a")
	var out auctionOutbox
	f.match.leave(f.pa, &out)
	if f.match.phase != auctionPublicity {
		t.Fatalf("phase %d after the winner left, want the publicity (b watches)", f.match.phase)
	}
	if f.pa.bid != 0 || f.match.price != f.price {
		t.Fatalf("bid %d, kept price %d; want 0, %d", f.pa.bid, f.match.price, f.price)
	}
	f.match.settle(&out) // the publicity timer
	pt148Deliver(t, out)
	if f.match.phase != auctionOver {
		t.Fatalf("phase %d after settling, want over", f.match.phase)
	}
	pt148Check(t, f, f.a, "winner who left", 9800, -200, 1)
	pt148Check(t, f, f.b, "watcher", 10100, 100, 0)
}

// The winner stays, b leaves: b isn't settled, the winner is (as before).
func TestPT148WinnerStays(t *testing.T) {
	f := pt148Setup(t, "a")
	var out auctionOutbox
	f.match.leave(f.pb, &out)
	f.match.settle(&out)
	pt148Deliver(t, out)
	pt148Check(t, f, f.a, "winner", 9800, -200, 1)
	pt148Check(t, f, f.b, "left before the settlement", 10000, 0, 0)
}

// The winner is the last commander to leave: the lot is settled there and
// the match ends (a later timer is stale).
func TestPT148WinnerLastToLeave(t *testing.T) {
	f := pt148Setup(t, "a")
	var out auctionOutbox
	f.match.leave(f.pb, &out)
	if f.match.phase != auctionPublicity {
		t.Fatalf("phase %d after b left, want the publicity", f.match.phase)
	}
	stamp := f.match.stamp
	f.match.leave(f.pa, &out)
	if f.match.phase != auctionOver || f.match.stamp == stamp {
		t.Fatalf("phase %d, stamp %d (was %d) after the last left; want over and a new stamp", f.match.phase, f.match.stamp, stamp)
	}
	pt148Deliver(t, out)
	pt148Check(t, f, f.a, "winner, last to leave", 9800, -200, 1)
	pt148Check(t, f, f.b, "left first", 10000, 0, 0)
}

// A bot won and the last commander leaves: the match just ends, nobody is
// settled.
func TestPT148BotWinnerLastLeaves(t *testing.T) {
	f := pt148Setup(t, "bot")
	var out auctionOutbox
	f.match.leave(f.pb, &out)
	f.match.leave(f.pa, &out)
	if f.match.phase != auctionOver {
		t.Fatalf("phase %d after the last left, want over", f.match.phase)
	}
	pt148Deliver(t, out)
	pt148Check(t, f, f.a, "a", 10000, 0, 0)
	pt148Check(t, f, f.b, "b", 10000, 0, 0)
}

// A bot won, a commander watches to the end: it gets the dividend.
func TestPT148BotWinnerDividend(t *testing.T) {
	f := pt148Setup(t, "bot")
	var out auctionOutbox
	f.match.leave(f.pb, &out)
	f.match.settle(&out)
	pt148Deliver(t, out)
	pt148Check(t, f, f.a, "watcher", 10100, 100, 0)
	pt148Check(t, f, f.b, "left", 10000, 0, 0)
}
