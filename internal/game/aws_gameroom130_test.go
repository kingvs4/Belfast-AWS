package game

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Patch 130: the Arcade (gameroom.go) from its requests: CS_26128 the first
// visit's coins, CS_26122 the weekly free ones, CS_26124 coins for gold,
// CS_26126 a game's tickets, and SC_26120 (gameRoomInfo, sent at login).
// The data (gameset): game_coin_initial 10, game_coin_max 40,
// game_coin_week 10, game_ticket_month 10000, game_room_remax 50000,
// game_coin_gold [[0 800] [5 1200] [10 2000]]. Room 1: add_base 200,
// add_num [31 1.3] [21 1.2] [11 1.1] [6 1] [0 0.9], add_type 12 (tickets),
// coin_max 5, open since 2022; room 12 opens in 2036.

const (
	gr130Room   = 1
	gr130Locked = 12
)

func gr130Res(t *testing.T, g *Game, commander, resource uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ResourceID == resource {
			return row.Amount
		}
	}
	return 0
}

func gr130Set(t *testing.T, g *Game, commander, resource, amount uint32) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO commander_resources (commander_id, resource_id, amount) VALUES (?, ?, ?) ON CONFLICT (commander_id, resource_id) DO UPDATE SET amount = excluded.amount", commander, resource, amount)
}

// gr130Row is the commander's commander_game_room row, zero when there is none.
func gr130Row(t *testing.T, g *Game, commander uint32) db.GetGameRoomRow {
	t.Helper()
	row, err := g.DB.GetGameRoom(context.Background(), commander)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return row
}

func gr130Scores(t *testing.T, g *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := g.DB.ListGameRoomScores(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	scores := make(map[uint32]uint32, len(rows))
	for _, row := range rows {
		scores[row.RoomID] = row.MaxScore
	}
	return scores
}

// gr130Weeks is the start of this week and of the last one; gr130Months
// the same for the months.
func gr130Weeks() (int64, int64) {
	this := periodStart(time.Now(), week).Unix()
	return this, this - int64(week/time.Second)
}

func gr130Months() (int64, int64) {
	this := startOfMonth(time.Now())
	return this.Unix(), startOfMonth(this.Add(-time.Hour)).Unix()
}

func TestGR130Data(t *testing.T) {
	fullManualFixture(t)
	if s := gameRoomSettings; s.coinInitial != 10 || s.coinMax != 40 || s.coinWeek != 10 || s.ticketMonth != 10000 || s.ticketMax != 50000 ||
		!reflect.DeepEqual(s.coinGold, [][2]uint32{{0, 800}, {5, 1200}, {10, 2000}}) {
		t.Fatalf("settings %+v", s)
	}
	room := gameRooms[gr130Room]
	if room.AddBase != 200 || room.AddType != resourceGameTicket || room.CoinMax != 5 || !time.Now().After(room.unlock) {
		t.Fatalf("room 1: %+v", room)
	}
	if locked, ok := gameRooms[gr130Locked]; !ok || !time.Now().Before(locked.unlock) {
		t.Fatalf("room 12: %v %v", ok, locked.unlock)
	}
	// the n-th coin of the week
	for n, want := range map[uint32]uint32{1: 800, 5: 800, 6: 1200, 10: 1200, 11: 2000, 40: 2000} {
		if got := gameCoinPrice(n); got != want {
			t.Fatalf("coin %d: %d gold, want %d", n, got, want)
		}
	}
	// room 1's tickets per coin
	for score, want := range map[uint32]uint32{0: 180, 5: 180, 6: 200, 11: 220, 21: 240, 31: 260, 1000: 260} {
		if got := room.gameRoomTickets(score); got != want {
			t.Fatalf("score %d: %d tickets, want %d", score, got, want)
		}
	}
}

func TestGR130FirstCoin(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	first := func() {
		t.Helper()
		must(t, g.handleGameRoomFirstCoin(c, &protobuf.CS_26128{Type: proto.Uint32(0)}))
	}
	check := func(name string, coins uint32) {
		t.Helper()
		if got, row := gr130Res(t, g, id, resourceGameCoin), gr130Row(t, g, id); got != coins || row.FirstEnter != 1 {
			t.Fatalf("%s: %d coins (want %d), first_enter %d", name, got, coins, row.FirstEnter)
		}
	}

	gr130Set(t, g, id, resourceGameCoin, 0)
	first()
	check("first visit", 10)
	first()
	check("again", 10)

	// near game_coin_max only what fits; past it nothing (and no wrap)
	for _, tc := range []struct{ had, want uint32 }{{35, 40}, {40, 40}, {45, 45}} {
		manualSQL(t, g, "DELETE FROM commander_game_room WHERE commander_id = ?", id)
		gr130Set(t, g, id, resourceGameCoin, tc.had)
		first()
		check("holding some", tc.want)
	}
}

func TestGR130WeekCoin(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	this, last := gr130Weeks()
	free := func() {
		t.Helper()
		must(t, g.handleGameRoomWeekCoin(c, &protobuf.CS_26122{Type: proto.Uint32(0)}))
	}
	check := func(name string, coins uint32) {
		t.Helper()
		if got, row := gr130Res(t, g, id, resourceGameCoin), gr130Row(t, g, id); got != coins || row.WeeklyFreeWeek != this {
			t.Fatalf("%s: %d coins (want %d), weekly_free_week %d (this week %d)", name, got, coins, row.WeeklyFreeWeek, this)
		}
	}

	gr130Set(t, g, id, resourceGameCoin, 0)
	free()
	check("this week", 10)
	free()
	check("again this week", 10)
	if row := gr130Row(t, g, id); row.FirstEnter != 0 {
		t.Fatalf("first_enter %d", row.FirstEnter)
	}

	// taken last week: again this week, up to game_coin_max
	for _, tc := range []struct{ had, want uint32 }{{10, 20}, {38, 40}, {45, 45}} {
		manualSQL(t, g, "UPDATE commander_game_room SET weekly_free_week = ? WHERE commander_id = ?", last, id)
		gr130Set(t, g, id, resourceGameCoin, tc.had)
		free()
		check("taken last week", tc.want)
	}
}

func TestGR130Exchange(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	this, last := gr130Weeks()
	exchange := func(times uint32) {
		t.Helper()
		must(t, g.handleGameRoomExchangeCoin(c, &protobuf.CS_26124{Times: proto.Uint32(times)}))
	}
	check := func(name string, coins, gold, count uint32) {
		t.Helper()
		row := gr130Row(t, g, id)
		if got, paid := gr130Res(t, g, id, resourceGameCoin), gr130Res(t, g, id, ResourceGold); got != coins || paid != gold || row.PayCoinCount != count || row.PayWeek != this {
			t.Fatalf("%s: %d coins, %d gold, pay_coin_count %d week %d (want %d, %d, %d, %d)", name, got, paid, row.PayCoinCount, row.PayWeek, coins, gold, count, this)
		}
	}

	gr130Set(t, g, id, resourceGameCoin, 0)
	gr130Set(t, g, id, ResourceGold, 100000)
	exchange(3) // 3 x 800
	check("3 coins", 3, 97600, 3)
	exchange(4) // 800 800 1200 1200
	check("4 more", 7, 93600, 7)
	exchange(5) // 1200 x 3, 2000 x 2
	check("5 more", 12, 86000, 12)

	exchange(0)
	check("0 coins", 12, 86000, 12)
	exchange(29) // 41 coins
	check("past the max", 12, 86000, 12)
	exchange(28) // 28 x 2000
	check("up to the max", 40, 30000, 40)
	exchange(1)
	check("full", 40, 30000, 40)

	// not enough gold: nothing at all
	gr130Set(t, g, id, resourceGameCoin, 0)
	gr130Set(t, g, id, ResourceGold, 1999)
	exchange(1)
	check("1999 gold for a 2000 coin", 0, 1999, 40)

	// last week's count doesn't count this week
	manualSQL(t, g, "UPDATE commander_game_room SET pay_week = ? WHERE commander_id = ?", last, id)
	gr130Set(t, g, id, ResourceGold, 100000)
	exchange(6) // 800 x 5, 1200
	check("a new week", 6, 94800, 6)
}

// A times near 2^32 wrapped owned+times back under game_coin_max: the
// request went through, priced over four billion coins (patch 130).
func TestGR130ExchangeWraps(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	gr130Set(t, g, id, resourceGameCoin, 1)
	gr130Set(t, g, id, ResourceGold, math.MaxUint32)
	must(t, g.handleGameRoomExchangeCoin(c, &protobuf.CS_26124{Times: proto.Uint32(math.MaxUint32)}))
	if coins, gold, row := gr130Res(t, g, id, resourceGameCoin), gr130Res(t, g, id, ResourceGold), gr130Row(t, g, id); coins != 1 || gold != math.MaxUint32 || row.PayCoinCount != 0 {
		t.Fatalf("%d coins, %d gold, pay_coin_count %d", coins, gold, row.PayCoinCount)
	}
}

func TestGR130Success(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	month, lastMonth := gr130Months()
	play := func(room, times, score uint32) {
		t.Helper()
		must(t, g.handleGameRoomSuccess(c, &protobuf.CS_26126{Roomid: proto.Uint32(room), Times: proto.Uint32(times), Score: proto.Uint32(score)}))
	}
	check := func(name string, coins, tickets, best, monthly uint32) {
		t.Helper()
		row := gr130Row(t, g, id)
		score, ok := gr130Scores(t, g, id)[gr130Room]
		if got, earned := gr130Res(t, g, id, resourceGameCoin), gr130Res(t, g, id, resourceGameTicket); got != coins || earned != tickets || !ok || score != best || row.MonthlyTicket != monthly || row.TicketMonth != month {
			t.Fatalf("%s: %d coins, %d tickets, best %v %d, monthly %d of %d (want %d, %d, %d, %d of %d)", name, got, earned, ok, score, row.MonthlyTicket, row.TicketMonth, coins, tickets, best, monthly, month)
		}
	}

	gr130Set(t, g, id, resourceGameCoin, 5)
	gr130Set(t, g, id, resourceGameTicket, 0)
	play(gr130Room, 1, 0) // 180
	check("score 0", 4, 180, 0, 180)
	play(gr130Room, 2, 31) // 260 x 2
	check("score 31", 2, 700, 31, 700)
	play(gr130Room, 1, 6) // 200, the best kept
	check("score 6", 1, 900, 31, 900)

	// refused: nothing taken, nothing given, no score kept
	gr130Set(t, g, id, resourceGameCoin, 10)
	for _, tc := range []struct {
		name               string
		room, times, score uint32
	}{
		{"an unknown room", 999, 1, 100},
		{"a room not open yet", gr130Locked, 1, 100},
		{"0 coins", gr130Room, 0, 100},
		{"past coin_max", gr130Room, 6, 100},
	} {
		play(tc.room, tc.times, tc.score)
		check(tc.name, 10, 900, 31, 900)
	}
	if scores := gr130Scores(t, g, id); len(scores) != 1 {
		t.Fatalf("scores %v", scores)
	}
	gr130Set(t, g, id, resourceGameCoin, 1)
	play(gr130Room, 2, 100)
	check("1 coin for 2", 1, 900, 31, 900)

	// the month's cap: what is left of it, then nothing
	gr130Set(t, g, id, resourceGameCoin, 5)
	manualSQL(t, g, "UPDATE commander_game_room SET monthly_ticket = 9900 WHERE commander_id = ?", id)
	play(gr130Room, 5, 31) // 1300, 100 left
	check("100 left this month", 0, 1000, 31, 10000)
	gr130Set(t, g, id, resourceGameCoin, 5)
	play(gr130Room, 1, 0)
	check("the month's cap reached", 5, 1000, 31, 10000)

	// last month's count doesn't count this month
	manualSQL(t, g, "UPDATE commander_game_room SET ticket_month = ? WHERE commander_id = ?", lastMonth, id)
	play(gr130Room, 1, 0)
	check("a new month", 4, 1180, 31, 180)

	// game_room_remax: what fits, then nothing, nor past it
	gr130Set(t, g, id, resourceGameTicket, 49950)
	play(gr130Room, 1, 0) // 180, 50 fit
	check("50 fit", 3, 50000, 31, 230)
	play(gr130Room, 1, 0)
	check("full", 3, 50000, 31, 230)
	gr130Set(t, g, id, resourceGameTicket, 50010)
	play(gr130Room, 1, 0)
	check("past the cap", 3, 50010, 31, 230)
}

func TestGR130Info(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	_, lastWeek := gr130Weeks()
	_, lastMonth := gr130Months()
	info := func(name string, first, weekly, pay, monthly uint32, rooms map[uint32]uint32) {
		t.Helper()
		got, err := gameRoomInfo(context.Background(), g.DB.Queries, id, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		scores := map[uint32]uint32{}
		for _, room := range got.GetRooms() {
			scores[room.GetRoomid()] = room.GetMaxScore()
		}
		if got.GetFirstEnter() != first || got.GetWeeklyFree() != weekly || got.GetPayCoinCount() != pay || got.GetMonthlyTicket() != monthly || !reflect.DeepEqual(scores, rooms) {
			t.Fatalf("%s: first %d weekly %d pay %d monthly %d rooms %v", name, got.GetFirstEnter(), got.GetWeeklyFree(), got.GetPayCoinCount(), got.GetMonthlyTicket(), scores)
		}
	}

	info("never visited", 0, 0, 0, 0, map[uint32]uint32{})

	gr130Set(t, g, id, resourceGameCoin, 0)
	gr130Set(t, g, id, ResourceGold, 10000)
	must(t, g.handleGameRoomFirstCoin(c, &protobuf.CS_26128{Type: proto.Uint32(0)}))
	must(t, g.handleGameRoomWeekCoin(c, &protobuf.CS_26122{Type: proto.Uint32(0)}))
	must(t, g.handleGameRoomExchangeCoin(c, &protobuf.CS_26124{Times: proto.Uint32(2)}))
	must(t, g.handleGameRoomSuccess(c, &protobuf.CS_26126{Roomid: proto.Uint32(gr130Room), Times: proto.Uint32(1), Score: proto.Uint32(7)}))
	if coins := gr130Res(t, g, id, resourceGameCoin); coins != 21 {
		t.Fatalf("%d coins", coins)
	}
	info("after a visit", 1, 1, 2, 200, map[uint32]uint32{gr130Room: 7})

	// last week's and last month's counts read as none
	manualSQL(t, g, "UPDATE commander_game_room SET weekly_free_week = ?, pay_week = ?, ticket_month = ? WHERE commander_id = ?", lastWeek, lastWeek, lastMonth, id)
	info("a week and a month later", 1, 0, 0, 0, map[uint32]uint32{gr130Room: 7})
}
