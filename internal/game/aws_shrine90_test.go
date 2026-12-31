package game

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 90 (2026-12-11): ACTIVITY_TYPE_SHRINE (63). A shipgirls' wish (mini game
// type 5, op 2) adds 1 to data2 of the running shrine pages; 7 days and 7
// wishes let cmd 1 take the year's invitation once.

const (
	shrineActivity90 = uint32(50298) // WinterFestival2025ShrinePage
	shrineShipGame90 = uint32(79)    // 2025神社舰娘许愿 (hub 67)
)

func TestShrineIsServed(t *testing.T) {
	fullManualFixture(t)
	itemRows, err := gamedata.Table[struct {
		Usage string `json:"usage"`
	}]("item_data_statistics")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uint32]uint32{5142: 60457, 5720: 60519, 50298: 60565, 51707: 62010} {
		if item, ok := shrineAward(activityConfigs[id]); !ok || item != want {
			t.Fatalf("activity %d: award %d %v, want %d", id, item, ok, want)
		}
		if row, ok := itemRows[want]; !ok || row.Usage != "usage_invitation" {
			t.Fatalf("item %d is not an invitation in item_data_statistics: %+v %v", want, row, ok)
		}
	}
	if _, ok := shrineAward(activityConfigs[turntableActivity89]); ok {
		t.Fatal("another type read as a shrine")
	}
	if g := miniGames[shrineShipGame90]; g.Type != miniGameTypeShrineShips || g.shrineWishes != 1 {
		t.Fatalf("mini game %d: %+v", shrineShipGame90, g)
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	if got := newActivityStateAt(activityConfigs[shrineActivity90], start).Data3; got != uint32(start.Unix()) {
		t.Fatalf("data3 %d", got)
	}
}

func TestShrineWishesAndAward(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, shrineActivity90)
	start := time.Now()
	open.Time.Start = start
	activityConfigs[shrineActivity90] = open
	if s := activityPTInfo(t, game, player, shrineActivity90); s.GetData3() != uint32(start.Unix()) || s.GetData2() != 0 {
		t.Fatalf("at the start data2 %d data3 %d", s.GetData2(), s.GetData3())
	}
	day := func(n int) time.Time { return start.Add(time.Duration(n-1) * 24 * time.Hour) }
	wish := func(now time.Time, slot uint32) error {
		t.Helper()
		_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			_, err := miniGameSpecialOp(tx, miniGames[shrineShipGame90], true, []uint32{shrineShipGame90, miniGameRequestSave, 0, slot, 89}, now)
			return err
		})
		return err
	}
	wishes := func() uint32 { t.Helper(); return state(t, game, player.ID, shrineActivity90).Data2 }
	apply := func(cmd uint32, now time.Time) error {
		t.Helper()
		_, err := game.shrineApply(client, open, ops(shrineActivity90, cmd, 0, 0), now)
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return err
	}

	if err := wish(day(1), 1); err != nil {
		t.Fatalf("wish day 1: %v", err)
	}
	if got := wishes(); got != 1 {
		t.Fatalf("after a wish data2 %d", got)
	}
	if got := state(t, game, player.ID, 5142).Data2; got != 0 {
		t.Fatalf("a closed shrine page counted the wish: %d", got)
	}
	if err := wish(day(1), 2); !refused(err) {
		t.Fatalf("a second wish on day 1: %v", err)
	}
	if got := wishes(); got != 1 {
		t.Fatalf("a refused wish counted: %d", got)
	}
	// through the dispatch (now = day 1): too early
	if err := game.handleActivityOperation(client, ops(shrineActivity90, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if s := state(t, game, player.ID, shrineActivity90); s.Data1 != 0 {
		t.Fatalf("award taken on day 1: %+v", s)
	}
	for d := 2; d <= 6; d++ {
		if err := wish(day(d), uint32(d)); err != nil {
			t.Fatalf("wish day %d: %v", d, err)
		}
	}
	if refused(apply(1, day(8))) == false {
		t.Fatal("award with 6 wishes")
	}
	if err := wish(day(7), 7); err != nil {
		t.Fatalf("wish day 7: %v", err)
	}
	if got := wishes(); got != 7 {
		t.Fatalf("after 7 days data2 %d", got)
	}
	if !refused(apply(1, day(6))) {
		t.Fatal("award before day 7")
	}
	if !refused(apply(2, day(7))) {
		t.Fatal("cmd 2")
	}
	drops, err := game.shrineApply(client, open, ops(shrineActivity90, 1, 0, 0), day(7))
	if err != nil || len(drops) != 1 || drops[0].GetType() != dropTypeItem || drops[0].GetId() != 60565 || drops[0].GetNumber() != 1 {
		t.Fatalf("award: %v %v", drops, err)
	}
	items, err := game.DB.ListItems(ctx, player.ID)
	if got := countOf(t, items, err, 60565, func(r db.ListItemsRow) (uint32, uint32) { return r.ItemID, r.Count }); got != 1 {
		t.Fatalf("item 60565: %d", got)
	}
	if s := state(t, game, player.ID, shrineActivity90); s.Data1 != 1 || s.Data2 != 7 {
		t.Fatalf("after the award %+v", s)
	}
	if !refused(apply(1, day(8))) {
		t.Fatal("award twice")
	}
}

func TestShrineWinter2026(t *testing.T) {
	const (
		page = 51707
		hub  = 81
		game = 90
		card = 62010
	)
	g, player, _ := fullManualFixture(t)
	id := player.ID
	ctx := context.Background()
	client := &connection.Client{CommanderID: id}
	if activityConfigs[page].ConfigID != 8 || miniGames[game].HubID != hub || miniGameHub[hub].ActID != 51706 ||
		miniGameHub[hub].RewardNeed != 7 || miniGames[game].shrineWishes != 1 ||
		!slices.Equal(itemUses[card].invitations, []uint32{3511, 3512, 3513, 3514, 3515, 3516, 3517}) {
		t.Fatal("winter shrine configuration changed")
	}
	buffs := []uint32{151, 155, 153, 154, 152, 157, 156}
	if !slices.Equal(miniGames[game].shrineChoices, buffs) {
		t.Fatalf("winter choices: %v", miniGames[game].shrineChoices)
	}
	claim := ops(page, 1, 0, 0)
	mgOp(t, g, client, hub, miniGameSpecial, game, miniGameRequestSave, 151, 1, 1)
	must(t, g.handleActivityOperation(client, claim))
	if _, ok := mgDataRow(t, g, id, game); ok || state(t, g, id, page).Data2 != 0 || msItem(t, g, id, card) != 0 {
		t.Fatal("stopped shrine processed a card")
	}

	// Replay both years together. A 2025 card must only count in 2025.
	openForTest(t, shrineActivity90)
	openForTest(t, 50300)
	openForTest(t, 51706)
	current := openForTest(t, page)
	start := startOfDay(time.Now()).AddDate(0, 0, -6)
	current.Time.Start = start
	activityConfigs[page] = current
	mgOp(t, g, client, 67, miniGameSpecial, shrineShipGame90, miniGameRequestSave, 0, 1, 89)
	if state(t, g, id, shrineActivity90).Data2 != 1 || state(t, g, id, page).Data2 != 0 {
		t.Fatal("old game credited the wrong event")
	}
	wish := func(day int, op uint32) (uint32, error) {
		t.Helper()
		var left uint32
		_, _, err := g.commit(ctx, id, func(tx *Tx) error {
			args := []uint32{game, op}
			if op == miniGameRequestSave {
				choice := min(day, len(buffs))
				args = append(args, buffs[choice-1], uint32(choice), uint32(choice))
			}
			msg, err := miniGameSpecialOp(tx, miniGames[game], true, args, start.AddDate(0, 0, day-1))
			if err == nil && op == miniGameRequestFetch {
				if len(msg.GetDatas()) != 1 {
					t.Errorf("remaining wishes: %v", msg)
				} else {
					left = msg.GetDatas()[0]
				}
			}
			return err
		})
		return left, err
	}
	for d := 1; d <= 6; d++ {
		_, err := wish(d, miniGameRequestSave)
		must(t, err)
	}
	if _, err := wish(6, miniGameRequestSave); !refused(err) {
		t.Fatalf("same-day wish: %v", err)
	}
	must(t, g.handleActivityOperation(client, claim))
	if state(t, g, id, page).Data2 != 6 || msItem(t, g, id, card) != 0 {
		t.Fatal("six wishes qualified for the reward")
	}
	// Save today's wish through the same dispatch the client uses.
	mgOp(t, g, client, hub, miniGameSpecial, game, miniGameRequestSave, 156, 7, 7)
	if state(t, g, id, page).Data2 != 7 || state(t, g, id, shrineActivity90).Data2 != 1 {
		t.Fatal("2026 progress crossed shrine years")
	}
	_, _, err := g.commit(ctx, id, func(tx *Tx) error {
		harvest, err := miniGameSpecialOp(tx, miniGames[winterWishGame], true, []uint32{winterWishGame, miniGameRequestFetch}, start.AddDate(0, 0, 7))
		if err == nil && !slices.Equal(harvest.GetDatas(), []uint32{14, 0}) {
			t.Errorf("after seven cards: %v", harvest)
		}
		return err
	})
	must(t, err)
	if n, err := wish(8, miniGameRequestFetch); err != nil || n != 0 {
		t.Fatalf("day 8 offers %d more wishes: %v", n, err)
	}
	if _, err := wish(8, miniGameRequestSave); !refused(err) {
		t.Fatalf("eighth wish: %v", err)
	}

	manualSQL(t, g, "CREATE TRIGGER fail_shrine BEFORE UPDATE ON commander_activities WHEN NEW.activity_id=51707 AND NEW.data1=1 BEGIN SELECT RAISE(ABORT,'shrine rollback'); END")
	err = g.handleActivityOperation(client, claim)
	manualSQL(t, g, "DROP TRIGGER fail_shrine")
	if err == nil || !strings.Contains(err.Error(), "shrine rollback") || msItem(t, g, id, card) != 0 || state(t, g, id, page).Data1 != 0 {
		t.Fatalf("award rollback: %v", err)
	}
	must(t, g.handleActivityOperation(client, claim))
	must(t, g.handleActivityOperation(client, claim))
	if row := state(t, g, id, page); row.Data1 != 1 || row.Data2 != 7 || msItem(t, g, id, card) != 1 || msItem(t, g, id, 60565) != 0 {
		t.Fatalf("after claim and retry: %+v", row)
	}
	use := func(option uint32) ([][3]uint32, error) {
		var got [][3]uint32
		_, _, err := g.commit(ctx, id, func(tx *Tx) error {
			drops, err := tx.useItem(card, 1, []uint32{option})
			got = dropsOf(drops)
			return err
		})
		return got, err
	}
	if _, err := use(3031); !refused(err) || msItem(t, g, id, card) != 1 {
		t.Fatalf("accepted last year's option: %v", err)
	}
	got, err := use(3512)
	must(t, err)
	if !slices.Equal(got, [][3]uint32{{dropTypeShip, 202121, 1}, {dropTypeItem, 62012, 1}}) || msItem(t, g, id, card) != 0 || msItem(t, g, id, 62012) != 1 {
		t.Fatalf("invitation result: %v", got)
	}
	must(t, g.handleActivityOperation(client, claim))
	if msItem(t, g, id, card) != 0 {
		t.Fatal("spent invitation reissued")
	}
}

func TestShrineWinterTurns(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	ctx := context.Background()
	client := &connection.Client{CommanderID: id}
	const hub = 81
	card, wish := miniGames[winterCardGame], miniGames[winterWishGame]
	if card.HubID != hub || wish.HubID != hub || card.Type != miniGameTypeShrineShips ||
		wish.Type != miniGameTypeShrine || wish.shrineCost != 5 || wish.shrineWishes != 2 {
		t.Fatal("winter games changed")
	}
	mgSetGold(t, g, id, 20)
	mgOp(t, g, client, hub, miniGameSpecial, wish.ID, miniGameRequestFetch)
	if _, ok := mgDataRow(t, g, id, wish.ID); ok {
		t.Fatal("closed game initialized a harvest balance")
	}
	openForTest(t, 51706)
	mgOp(t, g, client, hub, miniGameSpecial, card.ID, miniGameRequestSave, 151, 1, 1)
	if _, ok := mgDataRow(t, g, id, card.ID); ok {
		t.Fatal("counting page closed but a card was stored")
	}
	page := openForTest(t, winterShrine2026)
	mgOp(t, g, client, hub, miniGameSpecial, card.ID, miniGameRequestFetch)
	if row, ok := mgDataRow(t, g, id, card.ID); !ok || row.Count != 1 {
		t.Fatalf("undated replay: %+v", row)
	}
	start := startOfDay(time.Now()).AddDate(0, 0, -2)
	page.Time.Start = start
	activityConfigs[page.ID] = page
	turns := func(game miniGameConfig, day int, want uint32) {
		t.Helper()
		_, _, err := g.commit(ctx, id, func(tx *Tx) error {
			data, err := miniGameSpecialOp(tx, game, true, []uint32{game.ID, miniGameRequestFetch}, start.AddDate(0, 0, day-1))
			if err != nil {
				return err
			}
			expected := []uint32{want}
			if game.ID == wish.ID {
				expected = append(expected, 0)
			}
			if !slices.Equal(data.GetDatas(), expected) {
				t.Errorf("game %d day %d got %v, want %v", game.ID, day, data.GetDatas(), expected)
			}
			return nil
		})
		must(t, err)
	}
	// r11 stored a daily balance even before the first card.
	must(t, g.DB.SaveMiniGameData(ctx, db.SaveMiniGameDataParams{
		CommanderID: id, GameID: wish.ID, Count: 2, CountDay: start.Unix(),
	}))
	turns(wish, 1, 0)
	turns(card, 1, 1)
	turns(card, 3, 3)
	send := func(buff, slot, choice uint32) {
		t.Helper()
		_, _, err := g.commit(ctx, id, func(tx *Tx) error {
			args := []uint32{card.ID, miniGameRequestSave, buff, slot, choice}
			_, err := miniGameSpecialOp(tx, card, true, args, start.AddDate(0, 0, 2))
			return err
		})
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
	}
	send(151, 1, 1)
	send(155, 1, 2)
	turns(card, 3, 2)
	turns(wish, 3, 2)

	// The last save fails after the slot and the activity have been written.
	manualSQL(t, g, "CREATE TRIGGER fail_winter BEFORE UPDATE ON commander_minigame_data WHEN NEW.game_id=90 BEGIN SELECT RAISE(ABORT,'winter rollback'); END")
	_, _, err := g.commit(ctx, id, func(tx *Tx) error {
		_, err := miniGameSpecialOp(tx, card, true, []uint32{card.ID, miniGameRequestSave, 155, 2, 2}, start.AddDate(0, 0, 2))
		return err
	})
	manualSQL(t, g, "DROP TRIGGER fail_winter")
	if err == nil || !strings.Contains(err.Error(), "winter rollback") {
		t.Fatalf("late save: %v", err)
	}
	rows, err := g.DB.ListMiniGameValues(ctx, db.ListMiniGameValuesParams{CommanderID: id, GameID: card.ID})
	must(t, err)
	if len(rows) != 1 || rows[0].Key != 1 || rows[0].Value != 1 || state(t, g, id, page.ID).Data2 != 1 {
		t.Fatalf("retry or failed save changed the cards: %+v", rows)
	}
	turns(wish, 3, 2)
	send(155, 2, 2)
	send(153, 3, 3)
	send(154, 4, 4)
	turns(card, 3, 0)
	turns(wish, 3, 6)
	turns(wish, 4, 6)
	turns(card, 12, 4)
	for _, op := range []uint32{miniGameRequestSave, miniGameRequestSave, miniGameRequestPray} {
		mgOp(t, g, client, hub, miniGameSpecial, wish.ID, op, 143)
	}
	paid, ok := mgDataRow(t, g, id, wish.ID)
	if !ok || paid.Count != 5 || paid.Gold != 5 || voteResource(t, g, id, ResourceGold) != 15 {
		t.Fatalf("purchase, retry and offering: %+v", paid)
	}
	// Legacy paid rows cannot distinguish a wish from a plain offering.
	old := db.SaveMiniGameDataParams{CommanderID: id, GameID: wish.ID, Count: 1, CountDay: start.Unix(), Gold: 5}
	must(t, g.DB.SaveMiniGameData(ctx, old))
	mgOp(t, g, client, hub, miniGameSpecial, wish.ID, miniGameRequestFetch)
	mgOp(t, g, client, hub, miniGameSpecial, wish.ID, miniGameRequestSave, 144)
	saved, ok := mgDataRow(t, g, id, wish.ID)
	if !ok || saved.Count != old.Count || saved.Gold != old.Gold || saved.CountDay != old.CountDay ||
		len(saved.Datas) != 0 || voteResource(t, g, id, ResourceGold) != 15 {
		t.Fatalf("replaced a legacy balance: %+v", saved)
	}
}

func TestShrineWinterCardSelection(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx, id := t.Context(), player.ID
	card := miniGames[winterCardGame]
	client := &connection.Client{CommanderID: id}
	openForTest(t, 51706)
	page := openForTest(t, winterShrine2026)
	now := time.Now()
	page.Time.Start = startOfDay(now).AddDate(0, 0, -2)
	activityConfigs[page.ID] = page
	mgSetGold(t, g, id, 20)
	// Three days have accrued. Fill slot 3 first, choosing the second ship.
	mgOp(t, g, client, card.HubID, miniGameSpecial, card.ID, miniGameRequestSave, 155, 3, 2)
	check := func(stored uint32) {
		t.Helper()
		rows, err := g.DB.ListMiniGameValues(ctx, db.ListMiniGameValuesParams{CommanderID: id, GameID: card.ID})
		must(t, err)
		if len(rows) != 1 || rows[0].Key != 3 || rows[0].Value != stored || state(t, g, id, page.ID).Data2 != 1 {
			t.Fatalf("saved cards: %+v", rows)
		}
		row, ok := mgDataRow(t, g, id, card.ID)
		if !ok || row.Count != 2 || voteResource(t, g, id, ResourceGold) != 20 {
			t.Fatalf("remaining turns or funds changed: %+v", row)
		}
	}
	check(2)
	for _, fields := range [][]uint32{
		{155, 3, 2}, {151, 3, 1}, {155, 1, 2}, // retry, same slot, same choice
		{151, 0, 1}, {151, 4, 1}, {151, 8, 1}, // zero, not yet visible, out of range
		{151, 1, 0}, {151, 1, 8}, {151, 1, 155}, {0, 1, 151},
		{0, 1, 1}, {155, 1, 1}, {151, 1}, {151, 1, 1, 0},
	} {
		_, _, err := g.commit(ctx, id, func(tx *Tx) error {
			args := append([]uint32{card.ID, miniGameRequestSave}, fields...)
			_, err := miniGameSpecialOp(tx, card, true, args, now)
			return err
		})
		if !refused(err) {
			t.Fatalf("fields %v: %v", fields, err)
		}
	}
	check(2)

	// Simulate a reconnect with an old row containing the buff ID.
	must(t, g.DB.SaveMiniGameValue(ctx, db.SaveMiniGameValueParams{
		CommanderID: id, GameID: card.ID, ListKey: miniGameShrineShipsCards, Key: 3, Value: 155,
	}))
	_, _, err := g.commit(ctx, id, func(tx *Tx) error {
		reply, err := miniGameSpecialOp(tx, card, true, []uint32{card.ID, miniGameRequestFetch}, now)
		if err != nil {
			return err
		}
		lists := reply.GetDate1KeyValueList()
		if !slices.Equal(reply.GetDatas(), []uint32{2}) || len(lists) != 1 || lists[0].GetKey() != miniGameShrineShipsCards || len(lists[0].GetValueList()) != 1 {
			t.Errorf("reloaded game: %v", reply)
		} else if entry := lists[0].GetValueList()[0]; entry.GetKey() != 3 || entry.GetValue() != 2 {
			t.Errorf("reloaded choice: %v", entry)
		}
		return nil
	})
	must(t, err)
	mgOp(t, g, client, card.HubID, miniGameSpecial, card.ID, miniGameRequestSave, 155, 1, 2)
	check(155)
	mgOp(t, g, client, card.HubID, miniGameSpecial, card.ID, miniGameRequestSave, 156, 1, 7)
	if state(t, g, id, page.ID).Data2 != 2 {
		t.Fatal("a different choice was refused after reconnect")
	}
}

func TestWinterHarvestLedger(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx, now := t.Context(), time.Now()
	openForTest(t, 51706)
	openForTest(t, winterShrine2026)
	page := db.SaveActivityParams{CommanderID: p.ID, ActivityID: winterShrine2026, Data1: 1, Data2: 7}
	must(t, g.DB.SaveActivity(ctx, page))
	mgSetGold(t, g, p.ID, 20)
	config := miniGames[winterWishGame]
	if !slices.Equal(config.shrineChoices, []uint32{143, 144, 145}) {
		t.Fatalf("choices: %v", config.shrineChoices)
	}
	stamp := uint32(now.Add(-48 * time.Hour).Unix())
	run := func(args ...uint32) ([]uint32, error) {
		t.Helper()
		var values []uint32
		_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
			reply, err := miniGameSpecialOp(tx, config, true, args, now)
			values = reply.GetDatas()
			return err
		})
		return values, err
	}
	// The invitation was collected. Two paid grants still cost two turns,
	// despite the next day's count, and expired effects never refund them.
	row := db.SaveMiniGameDataParams{
		CommanderID: p.ID, GameID: winterWishGame, Gold: 10, Count: 2, CountDay: startOfDay(now).Unix(),
		Datas: db.IDList{winterLedgerVersion, 143, stamp, 145, stamp + 1},
	}
	must(t, g.DB.SaveMiniGameData(ctx, row))
	for range 2 {
		if got, err := run(92, 1); err != nil || !slices.Equal(got, []uint32{12, 10}) {
			t.Fatalf("fetch: %v, %v", got, err)
		}
	}
	for _, args := range [][]uint32{{92, 1, 0}, {92, 2}, {92, 2, 0}, {92, 2, 151}, {92, 3}} {
		if _, err := run(args...); !refused(err) {
			t.Fatalf("accepted %v: %v", args, err)
		}
	}
	for _, history := range []db.IDList{
		nil, {winterLedgerVersion}, {winterLedgerVersion, 143},
		{1, 143, stamp, 145, stamp + 1},
		{winterLedgerVersion, 143, stamp},
		{winterLedgerVersion, 151, stamp, 144, stamp},
		{winterLedgerVersion, 143, stamp + 1, 144, stamp},
		{winterLedgerVersion, 143, 0, 145, stamp},
		{winterLedgerVersion, 143, stamp, 145, ^uint32(0)},
	} {
		row.Datas = history
		must(t, g.DB.SaveMiniGameData(ctx, row))
		for _, args := range [][]uint32{{92, 1}, {92, 2, 144}} {
			if _, err := run(args...); !refused(err) {
				t.Fatalf("accepted %v with history %v: %v", args, history, err)
			}
		}
		saved, ok := mgDataRow(t, g, p.ID, winterWishGame)
		if !ok || saved.Gold != 10 || saved.Count != 2 || saved.CountDay != row.CountDay ||
			!slices.Equal(saved.Datas, history) || voteResource(t, g, p.ID, ResourceGold) != 20 {
			t.Fatalf("history changed: %+v", saved)
		}
	}
}

func TestWinterCardBenefits(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx, now := t.Context(), time.Now().Truncate(time.Second)
	stopped := activityConfigs[51706]
	openForTest(t, 51706)
	page := openForTest(t, winterShrine2026)
	page.Time.Start = startOfDay(now).AddDate(0, 0, -6)
	activityConfigs[page.ID] = page
	loginBuffs := func(at time.Time) *protobuf.SC_11015 {
		t.Helper()
		msg, err := loginBurst[2](g, &login{ctx: ctx, queries: g.DB.Queries, commander: p, now: at})
		must(t, err)
		return msg.(*protobuf.SC_11015)
	}
	send := func(id, slot uint32, at time.Time, fail bool) (*Tx, error) {
		t.Helper()
		tx, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
			card := miniGames[winterCardGame]
			args := []uint32{90, 2, id, slot, card.winterCardChoice(id)}
			if _, err := miniGameSpecialOp(tx, card, true, args, at); err != nil {
				return err
			}
			if fail {
				tx.afterEvents(func() error { return errRefused })
			}
			return nil
		})
		return tx, err
	}
	// Old slots without a grant time have no benefit to replay.
	must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams{
		CommanderID: p.ID, ActivityID: page.ID, Data2: 1, Data3: uint32(page.Time.Start.Unix()),
	}))
	must(t, g.DB.SaveMiniGameValue(ctx, db.SaveMiniGameValueParams{
		CommanderID: p.ID, GameID: 90, ListKey: 1, Key: 1, Value: 157,
	}))
	if len(loginBuffs(now).BuffList) != 0 {
		t.Fatal("granted a benefit to an old card")
	}
	check := func(id, slot uint32, at time.Time) {
		t.Helper()
		tx, err := send(id, slot, at, false)
		must(t, err)
		var lists []*protobuf.SC_11015
		for _, msg := range tx.pushes {
			if list, ok := msg.(*protobuf.SC_11015); ok {
				lists = append(lists, list)
			}
		}
		if len(lists) != 1 || len(lists[0].BuffList) != 1 || !proto.Equal(lists[0], loginBuffs(at)) {
			t.Fatalf("push vs login: %v", lists)
		}
		buff := lists[0].BuffList[0]
		if buff.GetId() != id || buff.GetTimestamp() != uint32(at.Unix()+86400) {
			t.Fatalf("wrong benefit: %v", buff)
		}
		if _, err := proto.Marshal(lists[0]); err != nil {
			t.Fatal(err)
		}
	}
	check(155, 2, now)
	if tx, err := send(155, 2, now, false); tx != nil || !refused(err) {
		t.Fatalf("duplicate card: %v", err)
	}
	if tx, err := send(151, 3, now, true); tx != nil || !refused(err) {
		t.Fatalf("late failure: %v", err)
	}
	row, ok := mgDataRow(t, g, p.ID, 90)
	if !ok || !slices.Equal(row.Datas, db.IDList{winterLedgerVersion, 155, uint32(now.Unix())}) ||
		state(t, g, p.ID, page.ID).Data2 != 2 || loginBuffs(now).BuffList[0].GetId() != 155 {
		t.Fatalf("rollback: %+v", row)
	}
	check(151, 3, now)
	later := now.Add(time.Hour)
	check(154, 4, later)
	if loginBuffs(later.Add(24 * time.Hour)).BuffList[0].GetId() != 154 ||
		len(loginBuffs(later.Add(24*time.Hour+time.Second)).BuffList) != 0 {
		t.Fatal("benefit expiry")
	}
	activityConfigs[51706] = stopped
	if len(loginBuffs(later).BuffList) != 0 {
		t.Fatal("stopped hub returned a benefit")
	}
}

func TestWinterCardBattleExp(t *testing.T) {
	g, p, client, start := standingCampaignBattle(t)
	openForTest(t, 51706)
	openForTest(t, winterShrine2026)
	mgOp(t, g, client, 81, miniGameSpecial, 90, 2, 151, 1, 1)
	key := db.GetShipParams{CommanderID: p.ID, ID: start.ShipIdList[0]}
	ship, err := g.DB.GetShip(t.Context(), key)
	must(t, err)
	expedition := expeditionTemplates[start.GetData()]
	base := shipBattleExp(expedition, scenarioExpRate, scoreS, ship, true, true)
	gain := shipBattleExp(expedition, scenarioExpRate*1.03, scoreS, ship, true, true)
	if gain <= base {
		t.Fatal("fixture cannot distinguish card EXP")
	}
	addShipExp(&ship, gain)
	beginStandingCampaignBattle(t, g, p, client, start)
	for range 2 {
		must(t, g.handleFinishStage(client, twoFleetFinishRequest(start, scoreS)))
		got, err := g.DB.GetShip(t.Context(), key)
		must(t, err)
		if got.Exp != ship.Exp || got.Level != ship.Level {
			t.Fatalf("battle EXP: got %d/%d, want %d/%d", got.Level, got.Exp, ship.Level, ship.Exp)
		}
	}
}

func TestWinterCardDormExp(t *testing.T) {
	f := dorm171Fixture(t)
	id := f.c.CommanderID
	openForTest(t, 51706)
	page := openForTest(t, winterShrine2026)
	now := time.Now().Truncate(time.Second)
	page.Time.Start = startOfDay(now).AddDate(0, 0, -3)
	activityConfigs[page.ID] = page
	dorm := f.state(t)
	period := int64(dormLevels[dorm.Level].Time)
	loaded := now.Unix() - 130*period
	perTick := dormTickFood(dorm, 1)
	if period == 0 || perTick == 0 {
		t.Fatal("training needs time and food")
	}
	ship := f.mkShip(t)
	var result, retry *protobuf.SC_19027
	var base float64
	f.grant(t, func(tx *Tx) error {
		if err := tx.SetDormFood(tx.ctx, db.SetDormFoodParams{ID: id, DormFood: 125 * perTick}); err != nil {
			return err
		}
		if err := tx.SetDormSettlement(tx.ctx, db.SetDormSettlementParams{CommanderID: id, LoadTime: loaded, NextTimestamp: loaded + period}); err != nil {
			return err
		}
		if err := tx.AddDormShip(tx.ctx, db.AddDormShipParams{ShipID: ship.ID, CommanderID: id, Floor: dormFloorTrain}); err != nil {
			return err
		}
		// Boost ticks 3–45 and 76–125. Ticks 126–130 are unfed.
		for i, card := range []struct {
			tick int64
			buff uint32
		}{{3, 155}, {46, 152}, {76, 153}} {
			cfg := miniGames[winterCardGame]
			args := []uint32{90, 2, card.buff, uint32(i + 1), cfg.winterCardChoice(card.buff)}
			if _, err := miniGameSpecialOp(tx, cfg, true, args, time.Unix(loaded+card.tick*period, 0)); err != nil {
				return err
			}
		}
		commander, err := tx.GetCommander(tx.ctx, id)
		if err != nil {
			return err
		}
		owned, err := tx.ListFurniture(tx.ctx, id)
		if err != nil {
			return err
		}
		base = dormTickExp(dorm, 1, dormComfort(dorm, owned), commander.Level)
		result, err = tx.settleDorm(now.Unix())
		if err != nil {
			return err
		}
		retry, err = tx.settleDorm(now.Unix())
		return err
	})
	want := uint32(base * (125 + 93*0.03))
	if want <= uint32(base*125) || result.GetExp() != want || result.GetFood() != 125*perTick {
		t.Fatalf("settlement: %v, want %d", result, want)
	}
	if retry.GetExp() != 0 || retry.GetFood() != 0 {
		t.Fatalf("settled twice: %v", retry)
	}
	intervals := []winterGrant{{155, loaded + 3*period}, {152, loaded + 46*period}, {153, loaded + 76*period}}
	if got := winterDormTicks(intervals, loaded, period, 125); got != 93 {
		t.Fatalf("boosted fed ticks: %d", got)
	}
	grants := []winterGrant{{155, loaded}, {153, loaded}}
	if got := winterDormTicks(grants, loaded, 60, 2000); got != 1440 {
		t.Fatalf("same-second replacement or expiry: %d", got)
	}
}

type winterFixture struct {
	game *Game
	p    db.Commander
	now  time.Time
}

func newWinterFixture(t *testing.T, sent uint32) winterFixture {
	t.Helper()
	g, p, _ := fullManualFixture(t)
	now := time.Now().Truncate(time.Second)
	openForTest(t, 51706)
	page := openForTest(t, winterShrine2026)
	page.Time.Start = startOfDay(now).AddDate(0, 0, -6)
	activityConfigs[page.ID] = page
	must(t, g.DB.SaveActivity(t.Context(), db.SaveActivityParams{
		CommanderID: p.ID, ActivityID: page.ID, Data2: sent, Data3: uint32(page.Time.Start.Unix()),
	}))
	mgSetGold(t, g, p.ID, 100)
	return winterFixture{g, p, now}
}

func (f winterFixture) op(t *testing.T, at time.Time, args ...uint32) (*Tx, *protobuf.MINIGAMEDATA, error) {
	t.Helper()
	var reply *protobuf.MINIGAMEDATA
	tx, _, err := f.game.commit(t.Context(), f.p.ID, func(tx *Tx) error {
		var err error
		reply, err = miniGameSpecialOp(tx, miniGames[args[0]], true, args, at)
		return err
	})
	return tx, reply, err
}

func (f winterFixture) checkBuffs(t *testing.T, at time.Time, tx *Tx, ids ...uint32) {
	t.Helper()
	msg, err := loginBurst[2](f.game, &login{ctx: t.Context(), queries: f.game.DB.Queries, commander: f.p, now: at})
	must(t, err)
	buffs := msg.(*protobuf.SC_11015).BuffList
	if len(buffs) != len(ids) {
		t.Fatalf("login %v, want %v", buffs, ids)
	}
	for i, id := range ids {
		if buffs[i].GetId() != id || int64(buffs[i].GetTimestamp()) < at.Unix() {
			t.Fatalf("login %v, want %v", buffs, ids)
		}
	}
	if tx != nil {
		count := 0
		for _, push := range tx.pushes {
			if list, ok := push.(*protobuf.SC_11015); ok {
				count++
				if !proto.Equal(list, msg) {
					t.Fatalf("push %v, login %v", list, msg)
				}
			}
		}
		if count != 1 {
			t.Fatalf("got %d benefit pushes", count)
		}
	}
}

func TestWinterHarvestPayment(t *testing.T) {
	f := newWinterFixture(t, 0)
	g, id, now := f.game, f.p.ID, f.now
	ctx := t.Context()
	other, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 23456, Name: "OtherWinter", StarterShip: f.p.StarterShip, RegisteredAt: now.Unix()})
	must(t, err)
	must(t, g.DB.SaveMiniGameData(ctx, db.SaveMiniGameDataParams{CommanderID: other.ID, GameID: 92, Gold: 5}))
	refuse := func(at time.Time, args ...uint32) {
		t.Helper()
		if tx, _, err := f.op(t, at, args...); tx != nil || !refused(err) {
			t.Fatalf("accepted %v: %v", args, err)
		}
	}
	refuse(now, 92, 2, 143)
	_, _, err = f.op(t, now, 90, 2, 151, 1, 1)
	must(t, err)
	for _, args := range [][]uint32{{92, 2}, {92, 2, 143, 1}, {92, 2, 151}, {92, 3, 144}} {
		refuse(now, args...)
	}
	tx, reply, err := f.op(t, now, 92, 2, 143)
	must(t, err)
	if reply.GetId() != 92 || !slices.Equal(reply.Datas, []uint32{10}) {
		t.Fatalf("paid response: %v", reply)
	}
	f.checkBuffs(t, now, tx, 151, 143)
	refuse(now.Add(time.Second), 92, 2, 143)
	refuse(now.Add(-time.Second), 92, 2, 144)
	later := now.Add(time.Hour)
	tx, reply, err = f.op(t, later, 92, 2, 144)
	must(t, err)
	if !slices.Equal(reply.Datas, []uint32{15}) || winterBenefits[144].Effect != "522" {
		t.Fatalf("battle benefit: %v", reply)
	}
	f.checkBuffs(t, later, tx, 151, 144)
	refuse(later, 92, 2, 145)
	tx, _, err = f.op(t, later, 90, 2, 155, 2, 2)
	must(t, err)
	f.checkBuffs(t, later, tx, 155, 144)
	refuse(later, 92, 2, 144)
	tx, _, err = f.op(t, later, 92, 2, 143)
	must(t, err)
	f.checkBuffs(t, later, tx, 155, 143)
	refuse(later, 92, 2, 144)
	last := later.Add(24 * time.Hour)
	f.checkBuffs(t, last, nil, 155, 143)
	refuse(last, 92, 2, 143)
	f.checkBuffs(t, last.Add(time.Second), nil)
	_, reply, err = f.op(t, last.Add(time.Second), 92, 1)
	must(t, err)
	if !slices.Equal(reply.Datas, []uint32{1, 20}) || voteResource(t, g, id, ResourceGold) != 85 {
		t.Fatalf("expired balance: %v", reply)
	}
	_, _, err = f.op(t, last.Add(time.Second), 92, 2, 143)
	must(t, err)
	refuse(last.Add(time.Hour), 92, 2, 145)
	row, ok := mgDataRow(t, g, id, 92)
	if !ok || row.Gold != 20 || row.Count != 0 || len(row.Datas) != 9 || voteResource(t, g, id, ResourceGold) != 80 {
		t.Fatalf("final payment: %+v", row)
	}
}

func TestWinterHarvestRollback(t *testing.T) {
	f := newWinterFixture(t, 7)
	g, id, now := f.game, f.p.ID, f.now
	ctx := t.Context()
	check := func(gold uint32) {
		t.Helper()
		values, err := g.DB.ListMiniGameValues(ctx, db.ListMiniGameValuesParams{CommanderID: id, GameID: 92})
		must(t, err)
		if _, ok := mgDataRow(t, g, id, 92); ok || len(values) != 0 || voteResource(t, g, id, ResourceGold) != gold {
			t.Fatal("failed purchase changed gold, ledger or secretary clock")
		}
		f.checkBuffs(t, now, nil)
	}
	mgSetGold(t, g, id, 4)
	if tx, _, err := f.op(t, now, 92, 2, 145); tx != nil || !refused(err) {
		t.Fatalf("insufficient gold: %v", err)
	}
	check(4)
	mgSetGold(t, g, id, 5)
	manualSQL(t, g, "CREATE TRIGGER fail_wish BEFORE INSERT ON commander_minigame_data WHEN NEW.game_id=92 BEGIN SELECT RAISE(ABORT,'wish rollback'); END")
	tx, _, err := f.op(t, now, 92, 2, 145)
	manualSQL(t, g, "DROP TRIGGER fail_wish")
	if tx != nil || err == nil || !strings.Contains(err.Error(), "wish rollback") {
		t.Fatalf("ledger failure: %v", err)
	}
	check(5)
	tx, _, err = g.commit(ctx, id, func(tx *Tx) error {
		if _, err := miniGameSpecialOp(tx, miniGames[92], true, []uint32{92, 2, 145}, now); err != nil {
			return err
		}
		tx.afterEvents(func() error { return errRefused })
		return nil
	})
	if tx != nil || !refused(err) {
		t.Fatalf("post-push rollback: %v", err)
	}
	check(5)
	other, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 23456, Name: "OtherWinter", StarterShip: f.p.StarterShip, RegisteredAt: now.Unix()})
	must(t, err)
	must(t, g.DB.SaveMiniGameData(ctx, db.SaveMiniGameDataParams{CommanderID: other.ID, GameID: 92, Gold: ^uint32(0) - 4}))
	if tx, _, err = f.op(t, now, 92, 2, 145); tx != nil || !refused(err) {
		t.Fatalf("aggregate overflow: %v", err)
	}
	check(5)
	must(t, g.DB.SaveMiniGameData(ctx, db.SaveMiniGameDataParams{CommanderID: other.ID, GameID: 92, Gold: ^uint32(0) - 5}))
	tx, reply, err := f.op(t, now, 92, 2, 145)
	must(t, err)
	if !slices.Equal(reply.Datas, []uint32{^uint32(0)}) || voteResource(t, g, id, ResourceGold) != 0 {
		t.Fatalf("last possible payment: %v", reply)
	}
	f.checkBuffs(t, now, tx, 145)
}

func TestWinterLessonDuration(t *testing.T) {
	f := newWinterFixture(t, 1)
	g, p, ctx := f.game, f.p, t.Context()
	client := &connection.Client{CommanderID: p.ID}
	ship := addManualFixtureShip(t, g, p.ID, 1)
	var skill, item uint32
	for _, id := range ownableShips[ship.TemplateID].Skills {
		if skillMaxLevel(id) >= 4 {
			skill = id
			break
		}
	}
	for id, book := range lessonBooks {
		if book.time > 0 && book.time%200 == 0 && book.exp == 100 && (item == 0 || id < item) {
			item = id
		}
	}
	if skill == 0 || item == 0 {
		t.Fatal("missing classroom fixture")
	}
	must(t, g.DB.AddShipSkill(ctx, db.AddShipSkillParams{ShipID: ship.ID, SkillID: skill, Level: 1}))
	must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: p.ID, ItemID: item, Count: 4}))
	book := lessonBooks[item]
	full := int64(book.time)
	short := full * 97 / 100
	start := func(want int64) db.CommanderSkillClass {
		t.Helper()
		must(t, g.handleStartLesson(client, &protobuf.CS_22201{
			RoomId: proto.Uint32(1), ShipId: proto.Uint32(ship.ID), SkillPos: proto.Uint32(skill), ItemId: proto.Uint32(item),
		}))
		class, err := g.DB.GetSkillClass(ctx, db.GetSkillClassParams{CommanderID: p.ID, RoomID: 1})
		must(t, err)
		if class.FinishTime-class.StartTime != want || class.Exp != lessonExp(book, skill) {
			t.Fatalf("class %+v, expected duration %d", class, want)
		}
		return class
	}
	reload := func(at time.Time, want db.CommanderSkillClass) {
		t.Helper()
		msg, err := navalAcademy(ctx, g.DB.Queries, p, at)
		must(t, err)
		if len(msg.SkillClassList) != 1 || !proto.Equal(msg.SkillClassList[0], skillClass(want)) {
			t.Fatalf("changed saved class: %v", msg.SkillClassList)
		}
	}
	old := start(full)
	allowed := quickFinishesAllowed(f.now)
	_, _, err := f.op(t, f.now, 92, 2, 143)
	must(t, err)
	reload(f.now, old)
	if quickFinishesAllowed(f.now) != allowed {
		t.Fatal("143 added instant finishes")
	}
	must(t, g.handleEndLesson(client, &protobuf.CS_22203{RoomId: proto.Uint32(1), Type: proto.Uint32(cancelTypeManual)}))
	class := start(short)
	reload(f.now.Add(25*time.Hour), class)
	var earned uint32
	_, _, err = g.commit(ctx, p.ID, func(tx *Tx) error {
		var err error
		earned, err = tx.endLesson(1, time.Unix(class.StartTime+short/2, 0))
		return err
	})
	must(t, err)
	if earned != class.Exp/2 {
		t.Fatalf("partial exp %d, want %d", earned, class.Exp/2)
	}
	continued := start(short)
	quick := &protobuf.CS_22014{Roomid: proto.Uint32(1)}
	if allowed == 0 {
		must(t, g.handleQuickFinishLesson(client, quick))
		reload(f.now, continued)
	}
	// Supply a real skill_learn_time benefit independently of 143.
	buff := openForTest(t, shrineActivity90)
	buff.Type, buff.ConfigID = activityTypeBuff, 103
	activityConfigs[buff.ID] = buff
	if quickFinishesAllowed(f.now) <= allowed {
		t.Fatal("no instant finish fixture")
	}
	must(t, g.handleQuickFinishLesson(client, quick))
	must(t, g.handleQuickFinishLesson(client, quick))
	fields, err := g.DB.GetCommander(ctx, p.ID)
	must(t, err)
	if quickFinishesUsed(fields, time.Now()) != 1 {
		t.Fatal("instant finish was not counted once")
	}
	_, _, err = f.op(t, f.now, 92, 2, 144)
	must(t, err)
	start(full)
	if mgItem(t, g, p.ID, item) != 0 {
		t.Fatal("wrong number of lesson books spent")
	}
}

func TestWinterSecretarySwitch(t *testing.T) {
	for _, route := range []string{"player", "admin"} {
		t.Run(route, func(t *testing.T) {
			f := newWinterFixture(t, 2)
			g, id, ctx := f.game, f.p.ID, t.Context()
			a := addManualFixtureShip(t, g, id, 1)
			b := addManualFixtureShip(t, g, id, 1)
			ll79Secretary(t, g, id, 1, a.ID)
			ll79Secretary(t, g, id, 2, b.ID)
			at := f.now.Add(-7 * time.Hour)
			_, _, err := f.op(t, at, 92, 2, 145)
			must(t, err)
			check := func(first, second uint32) {
				t.Helper()
				for ship, want := range map[uint32]uint32{a.ID: first, b.ID: second} {
					got, err := g.DB.GetShip(ctx, db.GetShipParams{CommanderID: id, ID: ship})
					must(t, err)
					if got.Intimacy != want || got.Energy != 150 || got.Level != 1 {
						t.Fatalf("ship %d: intimacy %d want %d", ship, got.Intimacy, want)
					}
				}
			}
			_, _, err = f.op(t, at.Add(4*time.Hour), 92, 1)
			must(t, err)
			check(5000, 5000)
			swap := func() error {
				if route == "admin" {
					_, err := g.AdminSetLook(ctx, id, AdminLook{Secretaries: []uint32{b.ID, a.ID}})
					return err
				}
				return g.handleChangeSecretaries(&connection.Client{CommanderID: id}, &protobuf.CS_11011{Character: []*protobuf.KVDATA{
					{Key: proto.Uint32(b.ID)}, {Key: proto.Uint32(a.ID)},
				}})
			}
			manualSQL(t, g, "CREATE TRIGGER fail_switch BEFORE INSERT ON commander_secretaries BEGIN SELECT RAISE(ABORT,'switch rollback'); END")
			err = swap()
			manualSQL(t, g, "DROP TRIGGER fail_switch")
			if err == nil || !strings.Contains(err.Error(), "switch rollback") {
				t.Fatalf("switch: %v", err)
			}
			check(5000, 5000)
			must(t, swap())
			check(5100, 5000)
			later := f.now.Add(7 * time.Hour)
			for range 2 {
				must(t, g.DB.InTx(ctx, func(q *db.Queries) error {
					return settleWinterSecretary(ctx, q, id, later, 0)
				}))
				check(5100, 5100)
			}
			_, _, err = f.op(t, later, 92, 2, 144)
			must(t, err)
			_, _, err = f.op(t, later.Add(12*time.Hour), 92, 1)
			must(t, err)
			check(5100, 5100)
		})
	}
}

func TestWinterSecretaryExpiry(t *testing.T) {
	f := newWinterFixture(t, 3)
	g, id, ctx := f.game, f.p.ID, t.Context()
	ship := addManualFixtureShip(t, g, id, 1)
	ll79Secretary(t, g, id, 1, ship.ID)
	key := db.GetShipParams{CommanderID: id, ID: ship.ID}
	check := func(want uint32) {
		t.Helper()
		stored, err := g.DB.GetShip(ctx, key)
		must(t, err)
		if stored.Intimacy != want {
			t.Fatalf("intimacy %d, want %d", stored.Intimacy, want)
		}
	}
	day := 24 * time.Hour
	_, _, err := f.op(t, f.now, 92, 2, 145)
	must(t, err)
	_, _, err = f.op(t, f.now.Add(2*day), 92, 2, 145)
	must(t, err)
	check(5400)
	manualSQL(t, g, "UPDATE ships SET intimacy=8990 WHERE id=?", ship.ID)
	_, _, err = f.op(t, f.now.Add(3*day), 92, 1)
	must(t, err)
	check(9000)
	manualSQL(t, g, "UPDATE ships SET intimacy=12000 WHERE id=?", ship.ID)
	_, _, err = f.op(t, f.now.Add(4*day), 92, 2, 145)
	must(t, err)
	_, _, err = f.op(t, f.now.Add(5*day), 92, 1)
	must(t, err)
	check(12000)
	later := f.now.Add(6 * day)
	_, _, err = f.op(t, later, 92, 2, 145)
	must(t, err)
	manualSQL(t, g, "UPDATE ships SET intimacy=5000 WHERE id=?", ship.ID)
	hub := activityConfigs[51706]
	hub.Time = gamedata.Window{}
	activityConfigs[hub.ID] = hub
	at := later.Add(7 * time.Hour)
	f.checkBuffs(t, at, nil)
	must(t, g.DB.InTx(ctx, func(q *db.Queries) error { return settleWinterSecretary(ctx, q, id, at, 0) }))
	if tx, _, err := f.op(t, at, 92, 2, 144); tx != nil || !refused(err) || voteResource(t, g, id, ResourceGold) != 80 {
		t.Fatalf("stopped payment: %v", err)
	}
	check(5000)
}
