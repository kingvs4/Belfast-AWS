package game

import (
	"slices"
	"testing"
	"time"
)

// 补丁 103 (2026-12-12): the cheat bar (990013, type 801, cheatbar.go) had
// no test. These check its rules on a table of four bots (no connection, no
// score): the gameset it reads, the deal, a challenge's verdict, the
// roulette's eliminations and ranks, whose turn it is, an auto put.

func cheatBarFixture(t *testing.T) (*Game, *cheatBar) {
	t.Helper()
	game, _, _ := fullManualFixture(t)
	if len(barRules.deck) == 0 {
		if err := loadPlayRoomData(); err != nil {
			t.Fatal(err)
		}
	}
	if !playRoomsOn || len(barRules.deck) == 0 {
		t.Fatal("the play rooms are off: the cheat bar's gameset didn't load")
	}
	bots := []uint32{playBotBase + 1, playBotBase + 2, playBotBase + 3, playBotBase + 4}
	room := &playRoom{id: bots[0], kind: playRoomMatch, gameType: gameTypeCheatBar, teams: [][]uint32{bots}}
	bar := newCheatBar(game, room, time.Now())
	if len(bar.seats) != 4 {
		t.Fatalf("%d seats, want 4", len(bar.seats))
	}
	return game, bar
}

// The rules are the gameset's (client values): 6 chambers, 6 of each of
// cards 1-3 and 2 jokers, 15 s to put, bot weights 5/5/5, + 5/10/15 per
// cards claimed.
func TestCheatBarRulesFromGameset(t *testing.T) {
	_, bar := cheatBarFixture(t)
	if barRules.bombs != 6 || len(barRules.deck) != 20 || !slices.Equal(barRules.realCards, []uint32{1, 2, 3}) {
		t.Fatalf("bombs %d deck %d real %v", barRules.bombs, len(barRules.deck), barRules.realCards)
	}
	if n := slices.IndexFunc(barRules.deck, func(id uint32) bool { return id == barJoker }); n < 0 {
		t.Fatal("no joker in the deck")
	}
	if barRules.cardTime != 15*time.Second || barRules.questionTime != 6*time.Second || barRules.hostingTime != 3*time.Second {
		t.Fatalf("times: card %v question %v hosting %v", barRules.cardTime, barRules.questionTime, barRules.hostingTime)
	}
	if barRules.botWeights != [3]uint32{5, 5, 5} || !slices.Equal(barRules.botClaim, []uint32{5, 10, 15}) || barRules.botBase != 10 {
		t.Fatalf("bot: weights %v claim %v base %d", barRules.botWeights, barRules.botClaim, barRules.botBase)
	}
	for _, seat := range bar.seats {
		if !seat.bot || seat.lethal < 1 || seat.lethal > barRules.bombs {
			t.Fatalf("seat %+v", seat)
		}
	}
}

// A deal gives barHand cards to every player still in, keys unique, and a
// real card that isn't the joker; who is out gets none.
func TestCheatBarDeal(t *testing.T) {
	_, bar := cheatBarFixture(t)
	bar.seats[3].out = true
	bar.deal()
	keys := map[uint32]bool{}
	for i, seat := range bar.seats {
		want := barHand
		if i == 3 {
			want = 0
		}
		if len(seat.hand) != want {
			t.Fatalf("seat %d: %d cards, want %d", i, len(seat.hand), want)
		}
		for _, card := range seat.hand {
			if keys[card.key] || card.key == 0 || !slices.Contains(barRules.deck, card.id) {
				t.Fatalf("seat %d: card %+v (duplicate key or not in the deck)", i, card)
			}
			keys[card.key] = true
		}
	}
	if !slices.Contains(barRules.realCards, bar.real) || bar.turn != 1 || bar.putter != -1 || bar.table != nil {
		t.Fatalf("real %d turn %d putter %d table %v", bar.real, bar.turn, bar.putter, bar.table)
	}
	if bar.seats[0].rounds != 1 || bar.seats[3].rounds != 0 {
		t.Fatalf("rounds %d / %d", bar.seats[0].rounds, bar.seats[3].rounds)
	}
}

// A challenge: a card neither real nor a joker makes the putter spin, else
// the challenger spins.
func TestCheatBarChallenge(t *testing.T) {
	game, bar := cheatBarFixture(t)
	box := game.playOutbox(nil)
	now := time.Now()
	setup := func(table []barCard) {
		bar.real, bar.stage, bar.putter, bar.actor, bar.table = 1, barPutting, 0, 1, table
	}
	setup([]barCard{{key: 1, id: 1}, {key: 2, id: 2}})
	bar.query(box, now)
	if bar.actor != 0 || bar.stage != barShooting || bar.table != nil {
		t.Fatalf("a lie caught: actor %d stage %d, want the putter 0 to spin", bar.actor, bar.stage)
	}
	setup([]barCard{{key: 1, id: 1}, {key: 2, id: barJoker}})
	bar.query(box, now)
	if bar.actor != 1 || bar.stage != barShooting {
		t.Fatalf("no lie: actor %d stage %d, want the challenger 1 to spin", bar.actor, bar.stage)
	}
	if want := now.Add(barRules.questionTime + barRules.rotateTime); !bar.deadline.Equal(want) {
		t.Fatalf("spin deadline %v, want %v", bar.deadline, want)
	}
}

// The roulette eliminates on the lethal chamber; ranks are the order of
// elimination (4th out first); one left ends the game.
func TestCheatBarRouletteAndRanks(t *testing.T) {
	game, bar := cheatBarFixture(t)
	box := game.playOutbox(nil)
	now := time.Now()
	for _, seat := range bar.seats {
		seat.lethal = 3
	}
	spin := func(actor int) {
		bar.actor, bar.stage = actor, barShooting
		bar.shoot(box, now)
	}
	spin(2)
	spin(2)
	if bar.seats[2].out || bar.seats[2].fired != 2 || bar.stage != barBetween {
		t.Fatalf("after 2 spins: %+v stage %d", bar.seats[2], bar.stage)
	}
	if want := now.Add(barRules.turntableTime); !bar.nextAt.Equal(want) {
		t.Fatalf("next round at %v, want %v", bar.nextAt, want)
	}
	spin(2)
	if !bar.seats[2].out || bar.seats[2].rank != 4 || bar.seats[2].hand != nil || len(bar.pending) != 1 {
		t.Fatalf("3rd spin: %+v pending %d", bar.seats[2], len(bar.pending))
	}
	if want := now.Add(barRules.turntableTime + barRules.eliminateTime); !bar.nextAt.Equal(want) {
		t.Fatalf("after an elimination next at %v, want %v", bar.nextAt, want)
	}
	for _, actor := range []int{0, 3} {
		bar.seats[actor].fired = 2
		spin(actor)
	}
	if bar.seats[0].rank != 3 || bar.seats[3].rank != 2 || bar.alive() != 1 || bar.stage != barOver {
		t.Fatalf("ranks %d %d alive %d stage %d", bar.seats[0].rank, bar.seats[3].rank, bar.alive(), bar.stage)
	}
	if bar.nextAlive(1) != 1 {
		t.Fatalf("the last one standing: nextAlive %d", bar.nextAlive(1))
	}
}

// Whose turn: the next player still in with cards, else the next one still
// in, who can only challenge.
func TestCheatBarTurnOrder(t *testing.T) {
	_, bar := cheatBarFixture(t)
	bar.deal()
	bar.seats[1].hand = nil
	bar.seats[2].out, bar.seats[2].hand = true, nil
	if got := bar.nextActor(0); got != 3 {
		t.Fatalf("nextActor(0) = %d, want 3 (1 has no card, 2 is out)", got)
	}
	bar.actor = 0
	if bar.onlyChallenge() {
		t.Fatal("0 holds cards and 3 too: it may put")
	}
	bar.seats[3].hand = nil
	if !bar.onlyChallenge() {
		t.Fatal("nobody else holds cards: 0 can only challenge")
	}
	if got := bar.nextActor(0); got != 1 {
		t.Fatalf("nobody else with cards: nextActor(0) = %d, want 1 (next still in)", got)
	}
	// the others hold cards but the actor has none: it can only challenge
	bar.deal()
	bar.actor, bar.seats[0].hand = 0, nil
	if !bar.onlyChallenge() {
		t.Fatal("0 holds no card: it can only challenge")
	}
}

// A turn played for a commander puts its first card by key; the next player
// with cards is up, put due bar_card_time later.
func TestCheatBarAutoPut(t *testing.T) {
	game, bar := cheatBarFixture(t)
	box := game.playOutbox(nil)
	now := time.Now()
	bar.deal()
	bar.actor, bar.stage = 1, barPutting
	hand := slices.Clone(bar.seats[1].hand)
	first := hand[0]
	for _, card := range hand {
		if card.key < first.key {
			first = card
		}
	}
	bar.act(box, now, false)
	if !slices.Equal(bar.table, []barCard{first}) || bar.putter != 1 || bar.plays != 1 {
		t.Fatalf("table %v putter %d plays %d, want %v by 1", bar.table, bar.putter, bar.plays, first)
	}
	if len(bar.seats[1].hand) != barHand-1 || slices.Contains(bar.seats[1].hand, first) {
		t.Fatalf("hand after the put: %v", bar.seats[1].hand)
	}
	if bar.actor != 2 || !bar.deadline.Equal(now.Add(barRules.cardTime)) {
		t.Fatalf("next actor %d deadline %v", bar.actor, bar.deadline)
	}
	// a bot acts within barbot_card_time
	if lo, hi := now.Add(time.Duration(barRules.botCardTime[0])*time.Second), now.Add(time.Duration(barRules.botCardTime[1])*time.Second); bar.actAt.Before(lo) || bar.actAt.After(hi) {
		t.Fatalf("bot acts at %v, want within [%v, %v]", bar.actAt, lo, hi)
	}
}
