package game

import (
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Patch 149: the auction match's requests (auction_match.go): inMatch,
// CS_23402 handleAuctionEventSelected, CS_23405 handleAuctionBid, CS_23409
// handleAuctionForfeit, CS_23413 handleAuctionEmoji, CS_23416
// handleAuctionSwitchEmoji, CS_23428 handleAuctionMatchingReconnect and
// CS_23418 handleAuctionQuickMatch, never called by a test so far. No change
// to the game code.
//
// Only what queues no delivery is covered: withAuction ends with
// auctionOutbox.flush, which calls connection.Client.Run, and a Client
// built outside the connection package has no packet queue (Run panics on
// it). So the requests are refused here (the player and the match must be
// left as they were), except CS_23416 (it pushes nothing), CS_23413 with the
// only commander hiding emojis (nobody to push to) and CS_23418 queuing (its
// matching timer is stopped at once). Replies can't be read (the client's
// buffers are unexported).

// ac149GameType is the auction house of lowest game_type.
func ac149GameType(t *testing.T) uint32 {
	t.Helper()
	types := slices.Sorted(maps.Keys(auction.byGameType))
	if len(types) == 0 {
		t.Fatal("no auction house (auction_session game_type)")
	}
	return types[0]
}

type ac149Fix struct {
	g      *Game
	c      *connection.Client
	match  *auctionMatch
	player *auctionPlayer
}

// ac149Match is a commander (500 coins, three personal events offered) in a
// match of phase with three bots; the house's bottom price is 100. No timer
// runs.
func ac149Match(t *testing.T, phase auctionPhase) ac149Fix {
	t.Helper()
	g, c := ac147Fixture(t)
	gameType := ac149GameType(t)
	if len(auction.personal) < auctionPersonalEvents {
		t.Fatal("not enough personal auction events")
	}
	f := ac149Fix{g: g, c: c}
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
		match := &auctionMatch{game: g, session: auction.sessions[auction.byGameType[gameType]], activityID: 149, round: 1, phase: phase, stamp: 1}
		match.session.BottomPrice = 100
		seat := &auctionSeat{commanderID: c.CommanderID, client: c, gameType: gameType, match: match}
		player := &auctionPlayer{id: c.CommanderID, seat: seat, gold: 500, loaded: true, events: slices.Clone(auction.personal[:auctionPersonalEvents])}
		seat.player = player
		match.players = []*auctionPlayer{player}
		for n := uint32(1); n < auctionPlayers; n++ {
			match.players = append(match.players, &auctionPlayer{id: auctionBotBase + n, loaded: true})
		}
		hall.seats[c.CommanderID] = seat
		f.match, f.player = match, player
	})
	return f
}

type ac149Snap struct {
	player auctionPlayer
	phase  auctionPhase
	stamp  uint64
	bids   uint32
}

func (f ac149Fix) snap() ac149Snap {
	return ac149Snap{*f.player, f.match.phase, f.match.stamp, f.match.bids}
}

func (f ac149Fix) same(t *testing.T, what string, want ac149Snap) {
	t.Helper()
	if got := f.snap(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: changed\n%+v\nwant\n%+v", what, got, want)
	}
}

func TestAC149InMatch(t *testing.T) {
	f := ac149Match(t, auctionBids)
	called := false
	probe := func(*auctionMatch, *auctionPlayer, *auctionOutbox) error { called = true; return nil }
	if err := f.g.inMatch(f.c, probe); err != nil || !called {
		t.Fatalf("in the match: err %v, called %v", err, called)
	}
	called = false
	other := &connection.Client{CommanderID: f.c.CommanderID + 1000}
	if err := f.g.inMatch(other, probe); err != errRefused || called {
		t.Fatalf("in no match: err %v, called %v; want refused", err, called)
	}
	f.player.kicked = true
	if err := f.g.inMatch(f.c, probe); err != errAuctionKicked || called {
		t.Fatalf("removed: err %v, called %v; want errAuctionKicked", err, called)
	}
	f.player.kicked = false
	f.match.phase = auctionOver
	if err := f.g.inMatch(f.c, probe); err != errRefused || called {
		t.Fatalf("match over: err %v, called %v; want refused", err, called)
	}
}

func TestAC149BidRefused(t *testing.T) {
	f := ac149Match(t, auctionBids)
	bid := func(what string, price uint32) {
		t.Helper()
		want := f.snap()
		must(t, f.g.handleAuctionBid(f.c, &protobuf.CS_23405{Price: proto.Uint32(price)}))
		f.same(t, what, want)
	}
	bid("over the coins", 501)
	bid("under the bottom price", 99)
	f.match.phase = auctionEvents
	bid("event phase", 200)
	f.match.phase = auctionPublicity
	bid("publicity", 200)
	f.match.phase = auctionBids
	f.player.bidden, f.player.bid = true, 150
	bid("second bid", 200)
	f.player.bidden, f.player.bid = false, 0
	f.player.forfeited = true
	bid("forfeited", 200)
	f.player.forfeited = false
	f.player.kicked = true
	bid("removed", 200)
}

func TestAC149EventRefused(t *testing.T) {
	f := ac149Match(t, auctionEvents)
	pick := func(what string, id uint32) {
		t.Helper()
		want := f.snap()
		must(t, f.g.handleAuctionEventSelected(f.c, &protobuf.CS_23402{EventId: proto.Uint32(id)}))
		f.same(t, what, want)
	}
	if len(auction.public) == 0 || slices.Contains(f.player.events, auction.public[0]) {
		t.Fatal("no public event outside the offered ones")
	}
	pick("not offered", auction.public[0])
	pick("event 0", 0)
	f.match.phase = auctionBids
	pick("bid phase", f.player.events[0])
	f.match.phase = auctionEvents
	f.player.event = f.player.events[0]
	pick("already picked", f.player.events[1])
	f.player.event = 0
	f.player.forfeited = true
	pick("forfeited", f.player.events[0])
	f.player.forfeited = false
	f.player.kicked = true
	pick("removed", f.player.events[0])
}

func TestAC149ForfeitRefused(t *testing.T) {
	f := ac149Match(t, auctionLoading)
	forfeit := func(what string) {
		t.Helper()
		want := f.snap()
		must(t, f.g.handleAuctionForfeit(f.c, &protobuf.CS_23409{}))
		f.same(t, what, want)
	}
	forfeit("loading")
	f.match.phase = auctionPublicity
	forfeit("publicity")
	f.match.phase = auctionBids
	f.player.bidden, f.player.bid = true, 150
	forfeit("after its bid") // auction_game_cannot_forfeit
	f.player.bidden, f.player.bid = false, 0
	f.player.forfeited = true
	forfeit("forfeited twice")
	// outside any match (the tutorial): accepted, nothing to withdraw from
	lone := &connection.Client{CommanderID: f.c.CommanderID + 1000}
	must(t, f.g.handleAuctionForfeit(lone, &protobuf.CS_23409{}))
}

func TestAC149Emoji(t *testing.T) {
	f := ac149Match(t, auctionBids)
	ac147Setting(t, "emoji_cd", 10)
	ids := slices.Sorted(maps.Keys(auction.emojis))
	if len(ids) == 0 {
		t.Fatal("no auction emoji (emoji_template auction 1)")
	}
	valid, invalid := ids[0], ids[len(ids)-1]+1
	f.player.hideEmoji = true // the only commander: nobody to push to
	emoji := func(id uint32) {
		t.Helper()
		must(t, f.g.handleAuctionEmoji(f.c, &protobuf.CS_23413{ExpressionId: proto.Uint32(id)}))
	}
	want := f.snap()
	emoji(invalid)
	f.same(t, "not an auction emoji", want)
	f.player.emojiAt = time.Now().Add(-5 * time.Second)
	want = f.snap()
	emoji(valid)
	f.same(t, "within emoji_cd", want)
	f.player.emojiAt = time.Now().Add(-11 * time.Second)
	before := time.Now()
	emoji(valid)
	if f.player.emojiAt.Before(before) {
		t.Fatalf("emoji_cd over: emoji_at %v not renewed (before %v)", f.player.emojiAt, before)
	}
}

func TestAC149SwitchEmoji(t *testing.T) {
	f := ac149Match(t, auctionEvents)
	switchTo := func(value uint32) {
		t.Helper()
		must(t, f.g.handleAuctionSwitchEmoji(f.c, &protobuf.CS_23416{Switch: proto.Uint32(value)}))
	}
	switchTo(1)
	if !f.player.hideEmoji {
		t.Fatal("switch 1: emojis not hidden")
	}
	switchTo(0)
	if f.player.hideEmoji {
		t.Fatal("switch 0: emojis still hidden")
	}
	switchTo(1)
	switchTo(2)
	if f.player.hideEmoji {
		t.Fatal("switch 2: emojis hidden (only 1 hides)")
	}
	f.player.kicked = true
	switchTo(1)
	if f.player.hideEmoji {
		t.Fatal("removed: the switch was applied")
	}
}

func TestAC149Reconnect(t *testing.T) {
	f := ac149Match(t, auctionBids)
	g, c := f.g, f.c
	reconnect := func(client *connection.Client) {
		t.Helper()
		must(t, g.handleAuctionMatchingReconnect(client, &protobuf.CS_23428{}))
	}
	// in a match: the match's seat keeps its connection as is (the old one
	// closing takes the commander out first)
	fresh := &connection.Client{CommanderID: c.CommanderID}
	reconnect(fresh)
	if f.player.seat.client != c {
		t.Fatal("in a match: the seat's connection changed")
	}
	// queued: the queue follows the new connection, watched for closing
	gameType := ac149GameType(t)
	seat := &auctionSeat{commanderID: c.CommanderID, client: c, gameType: gameType}
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
		hall.seats[c.CommanderID] = seat
		hall.queues[gameType] = append(hall.queues[gameType], seat)
	})
	reconnect(fresh)
	var hooked, kept bool
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
		hooked = hall.hooked[fresh]
		kept = hall.seats[c.CommanderID] == seat && len(hall.queues[gameType]) == 1
	})
	if seat.client != fresh || !hooked || !kept {
		t.Fatalf("queued: seat client is the new one %v, hooked %v, still queued %v", seat.client == fresh, hooked, kept)
	}
	// neither: nothing is created
	lone := &connection.Client{CommanderID: c.CommanderID + 1000}
	reconnect(lone)
	var created bool
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
		created = hall.seats[lone.CommanderID] != nil || hall.hooked[lone]
	})
	if created {
		t.Fatal("neither queued nor playing: a seat or a hook was made")
	}
}

func TestAC149QuickMatch(t *testing.T) {
	g, c := ac147Fixture(t)
	target, open := ac147Target(t)
	open(ac147Always, true)
	gameType := ac149GameType(t)
	session := auction.sessions[auction.byGameType[gameType]]
	need := max(session.Threshold, session.Ticket)
	if auction.matchWait[0] == 0 {
		t.Fatal("auction_matching_limit starts at 0: a queued commander could be matched (and pushed to) at once")
	}
	seed := func(state db.CommanderAuction) {
		t.Helper()
		state.ActivityID = target
		ac147Seed(t, g, c, state)
	}
	// unqueue takes the commander out of the queue, its matching timer
	// stopped, and tells whether it was queued
	unqueue := func() bool {
		queued := false
		g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
			if seat := hall.seats[c.CommanderID]; seat != nil && seat.match == nil {
				queued = true
				hall.dequeue(seat)
				delete(hall.seats, c.CommanderID)
			}
		})
		return queued
	}
	t.Cleanup(func() { unqueue() })
	quick := func(gt uint32) {
		t.Helper()
		must(t, g.handleAuctionQuickMatch(c, &protobuf.CS_23418{Type: proto.Uint32(gt)}))
	}
	refused := func(what string, gt uint32) {
		t.Helper()
		want := ac147Load(t, g, c)
		quick(gt)
		if unqueue() {
			t.Fatalf("%s: queued", what)
		}
		ac147Same(t, what, ac147Load(t, g, c), want)
	}

	// the baseline: enough coins, nothing forbidding it, queued
	seed(db.CommanderAuction{Gold: need})
	quick(gameType)
	ok := false
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
		seat := hall.seats[c.CommanderID]
		ok = seat != nil && seat.match == nil && seat.client == c && seat.gameType == gameType && seat.activityID == target && seat.timer != nil && hall.hooked[c] && len(hall.queues[gameType]) == 1
	})
	if queued := unqueue(); !queued || !ok {
		t.Fatalf("enough coins: queued %v, seat as expected %v", queued, ok)
	}

	refused("unknown house", slices.Max(slices.Collect(maps.Keys(auction.byGameType)))+1)
	if need > 0 {
		seed(db.CommanderAuction{Gold: need - 1})
		refused("one coin short", gameType)
	}
	seed(db.CommanderAuction{Gold: need, IsForbidden: 1})
	refused("is_forbidden", gameType)
	seed(db.CommanderAuction{Gold: need, BackForbidden: 1})
	refused("back_forbidden", gameType)
	seed(db.CommanderAuction{Gold: need, MatchTime: time.Now().Add(time.Hour).Unix()})
	refused("match_time ahead", gameType)
	seed(db.CommanderAuction{Gold: need})
	open(ac147Always, false)
	refused("no auction running", gameType)
	open(ac147Always, true)

	// in a running match: refused, the match's seat stays
	seat := &auctionSeat{commanderID: c.CommanderID, client: c, gameType: gameType, match: &auctionMatch{game: g, phase: auctionBids}}
	seat.player = &auctionPlayer{id: c.CommanderID, seat: seat}
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) { hall.seats[c.CommanderID] = seat })
	refused("in a match", gameType)
	stays := false
	g.withAuction(func(hall *auctionHall, out *auctionOutbox) {
		stays = hall.seats[c.CommanderID] == seat && len(hall.queues[gameType]) == 0
	})
	if !stays {
		t.Fatal("in a match: the match's seat was replaced or a queue entry made")
	}
}
