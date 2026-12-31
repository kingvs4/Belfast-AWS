package game

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

func TestShop51216LoanOwnership(t *testing.T) {
	const shop, loan, template = 51216, 51228, 801101
	for _, scenario := range []string{"convert", "buy outright", "expired loan"} {
		t.Run(scenario, func(t *testing.T) {
			g, player, _ := fullManualFixture(t)
			ctx := context.Background()
			id := player.ID
			client := &connection.Client{CommanderID: id}
			must(t, g.DB.AddCommonFlag(ctx, db.AddCommonFlagParams{CommanderID: id, FlagID: 1000011}))
			closed := activityConfigs[loan]
			if closed.ConfigID != template || closed.Time.Open(time.Now()) || activityConfigs[shop].Time.Open(time.Now()) {
				t.Fatal("expected the stopped shop and loan for 801101")
			}
			openForTest(t, shop)
			openForTest(t, loan)
			cr128Give(t, g, id, 66142, 1000)
			buy := func(goods, count uint32) {
				t.Helper()
				must(t, g.handleActivityOperation(client, ops(shop, 1, goods, count)))
			}
			check := func(converted, bought uint32, copies int) {
				t.Helper()
				purchases := monthZeroPurchases(t, g, id)
				if purchases[4501] != converted || purchases[4502] != bought {
					t.Fatalf("purchases %v, want 4501 x%d and 4502 x%d", purchases, converted, bought)
				}
				if got := walletPT(t, g, id, 66142); got != 1000-200*converted-300*bought {
					t.Fatalf("unexpected balance %d", got)
				}
				if walletPT(t, g, id, 66143) != converted || rf126Ships(t, g, id, template) != copies {
					t.Fatalf("want %d conversions and %d ships", converted, copies)
				}
				ships, err := g.DB.ListShipsByCommander(ctx, id)
				must(t, err)
				for _, row := range ships {
					if row.TemplateID == template && (row.IsLocked != (bought == 1) || row.Intimacy != 8100) {
						t.Fatalf("ship %d: locked=%v intimacy=%d", row.ID, row.IsLocked, row.Intimacy)
					}
				}
			}
			buy(4501, 1)
			buy(4502, 2)
			check(0, 0, 0)
			if scenario == "buy outright" {
				buy(4502, 1)
				check(0, 1, 1)
				buy(4502, 1)
				check(0, 1, 1)
				activityConfigs[loan] = closed
				n, err := g.expireLentShips(ctx, id, time.Now())
				must(t, err)
				if n != 0 {
					t.Fatal("returned a purchased ship")
				}
				check(0, 1, 1)
				return
			}

			must(t, g.handleActivityOperation(client, ops(loan, 1, 0, 0)))
			lent := state(t, g, id, loan)
			if lent.Data1 != 1 || lent.Data2 == 0 {
				t.Fatalf("missing loan: %+v", lent)
			}
			buy(4502, 1)
			buy(4501, 2)
			check(0, 0, 1)
			if scenario == "expired loan" {
				activityConfigs[loan] = closed
				buy(4501, 1) // stale data2 before the next login
				check(0, 0, 1)
				n, err := g.expireLentShips(ctx, id, time.Now())
				must(t, err)
				if n != 1 || state(t, g, id, loan).Data2 != 0 {
					t.Fatalf("expected the temporary ship back, returned %d", n)
				}
				check(0, 0, 0)
				return
			}

			buy(4501, 1)
			check(1, 0, 1)
			client = &connection.Client{CommanderID: id}
			buy(4501, 1)
			must(t, g.handleActivityOperation(client, ops(loan, 1, 0, 0)))
			info := activityPTInfo(t, g, player, loan)
			if info.GetData1() != 2 || info.GetData2() != lent.Data2 {
				t.Fatalf("conversion did not persist: %v", info)
			}
			activityConfigs[loan] = closed
			n, err := g.expireLentShips(ctx, id, time.Now())
			must(t, err)
			if n != 0 {
				t.Fatal("returned a converted loan")
			}
			check(1, 0, 1)
			ships, err := g.DB.ListShipsByCommander(ctx, id)
			must(t, err)
			list, err := shipList(ctx, g.DB.Queries, id, ships)
			must(t, err)
			for _, ship := range list.GetShiplist() {
				if ship.GetId() == lent.Data2 && ship.GetTemplateId() == template && ship.GetActivityNpc() == 0 {
					return
				}
			}
			t.Fatal("original hull missing or still marked as borrowed at relog")
		})
	}
}

func TestShop51216MetaExchange(t *testing.T) {
	const shop, goods = 51216, 4506
	for _, tc := range []struct {
		name     string
		template uint32
		held     uint32
		material uint32
		extra    uint32
	}{
		{"base", 9705111, 0, 4, 0},
		{"partial", 9705112, 0, 3, 10},
		{"partial with stock", 9705112, 1, 2, 20},
		{"enough stock", 9705113, 3, 0, 40},
		{"full stars", 9705114, 0, 0, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, player, _ := fullManualFixture(t)
			id := player.ID
			client := &connection.Client{CommanderID: id}
			openForTest(t, shop)
			cr128Give(t, g, id, 66141, 12000)
			buy := func(count uint32) {
				t.Helper()
				must(t, g.handleActivityOperation(client, ops(shop, 1, goods, count)))
			}
			check := func(purchased, material, extra uint32) {
				t.Helper()
				if got := monthZeroPurchases(t, g, id)[goods]; got != purchased {
					t.Fatalf("purchases %d, want %d", got, purchased)
				}
				if got := walletPT(t, g, id, 66141); got != 12000-2000*purchased {
					t.Fatalf("balance %d after %d goods", got, purchased)
				}
				if got, sub := mgItem(t, g, id, 21069), mgItem(t, g, id, 21000); got != material || sub != extra {
					t.Fatalf("material %d substitute %d, want %d and %d", got, sub, material, extra)
				}
			}
			buy(1) // no ship
			check(0, 0, 0)
			afGiveShip(t, g, id, tc.template)
			if tc.held > 0 {
				must(t, g.DB.AddItem(context.Background(), db.AddItemParams{CommanderID: id, ItemID: 21069, Count: tc.held}))
			}
			// The chain is read after payment. A missing link must roll it back.
			saved := metaBreakouts
			metaBreakouts = maps.Clone(saved)
			t.Cleanup(func() { metaBreakouts = saved })
			delete(metaBreakouts, tc.template)
			buy(1)
			check(0, tc.held, 0)
			metaBreakouts = saved
			buy(5)
			check(0, tc.held, 0)
			buy(4)
			check(4, tc.held+tc.material, tc.extra)
			buy(1)
			check(4, tc.held+tc.material, tc.extra)
		})
	}
}
