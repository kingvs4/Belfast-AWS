package game

import (
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 67: the Otherworld map events (type 112): main events in order, three
// commissions a day. 补丁 71: a commission pays its task's awards (200 coins, 50
// exp), a main event nothing of its own.

const seAct = uint32(5265)

func seOp(t *testing.T, game *Game, client *connection.Client, cmd, event uint32) {
	t.Helper()
	if err := game.handleActivityOperation(client, ops(seAct, cmd, event, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestSingleEventRowsAreServed(t *testing.T) {
	fullManualFixture(t)
	// events, of which commissions: 5265 and 50375 have 40 (14), 50094 and 1000112 have 28 (none)
	for id, want := range map[uint32][2]int{5265: {40, 14}, 50094: {28, 0}, 50375: {40, 14}, 1000112: {28, 0}} {
		events := singleEventsOf(activityConfigs[id])
		daily := 0
		for _, e := range events {
			if singleEvents[e].Type == 2 {
				daily++
			}
		}
		if len(events) != want[0] || daily != want[1] {
			t.Errorf("activity %d: %d events, %d commissions, want %v", id, len(events), daily, want)
		}
	}
}

func TestSingleEventMainChainAndDailyCommissions(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openForTest(t, seAct)
	client := &connection.Client{CommanderID: player.ID}
	coins := func() uint32 { return resourceAmount(t, game, player.ID, singleEventCoin) }
	// the first main event has no pre event; the second needs it
	events := singleEventsOf(activityConfigs[seAct])
	var first, second uint32
	for _, e := range events {
		if singleEvents[e].Type == 1 && singleEvents[e].PreEvent == 0 && first == 0 {
			first = e
		}
	}
	for _, e := range events {
		if singleEvents[e].PreEvent == first {
			second = e
			break
		}
	}
	if first == 0 || second == 0 {
		t.Fatal("no main chain in the data")
	}
	seOp(t, game, client, 1, second) // before its pre event
	if coins() != 0 {
		t.Fatal("an event was triggered before its pre event")
	}
	seOp(t, game, client, 1, 999999) // not an event
	seOp(t, game, client, 1, first)
	if coins() != 0 {
		t.Fatalf("a main event paid %d coins of its own", coins())
	}
	seOp(t, game, client, 1, first) // twice
	seOp(t, game, client, 1, second)
	if coins() != 0 {
		t.Fatalf("main events paid %d coins", coins())
	}
	if info := activityPTInfo(t, game, player, seAct); !slices.Equal(info.GetData1List(), []uint32{first, second}) {
		t.Fatalf("finished main events %v", info.GetData1List())
	}
	// the page sees no commission before it asks, then three, the same all day
	info := activityPTInfo(t, game, player, seAct)
	if len(info.GetData2List()) != 0 || info.StrData1 != nil {
		t.Fatalf("commissions before the refresh: %v", info.GetData2List())
	}
	before := coins()
	seOp(t, game, client, 1, 2001) // not a commission of today yet
	if coins() != before {
		t.Fatal("a commission paid before the day's were drawn")
	}
	seOp(t, game, client, 2, 0)
	info = activityPTInfo(t, game, player, seAct)
	daily := info.GetData2List()
	if len(daily) != singleEventDaily || !slices.Equal(daily, info.GetData3List()) {
		t.Fatalf("the day's commissions: %v / %v", daily, info.GetData3List())
	}
	for _, e := range daily {
		if singleEvents[e].Type != 2 {
			t.Errorf("event %d is not a commission", e)
		}
	}
	seOp(t, game, client, 2, 0) // asking again doesn't draw again
	if again := activityPTInfo(t, game, player, seAct).GetData2List(); !slices.Equal(again, daily) {
		t.Fatalf("the commissions changed within the day: %v -> %v", daily, again)
	}
	// do one: paid once, off the unfinished list, still listed
	before = coins()
	seOp(t, game, client, 1, daily[0])
	if coins() != before+200 {
		t.Fatalf("a commission paid %d, want 200 (its task)", coins()-before)
	}
	seOp(t, game, client, 1, daily[0])
	if coins() != before+200 {
		t.Fatal("a commission paid twice")
	}
	info = activityPTInfo(t, game, player, seAct)
	if !slices.Equal(info.GetData2List(), daily) || !slices.Equal(info.GetData3List(), daily[1:]) {
		t.Fatalf("after one commission: %v / %v", info.GetData2List(), info.GetData3List())
	}
	// tomorrow the page sees none again (it asks for new ones)
	state := singleEventListsOf(state(t, game, player.ID, seAct))
	if len(state.today(time.Now().Add(26*time.Hour)).Daily) != 0 {
		t.Fatal("yesterday's commissions are still shown the next day")
	}
}
