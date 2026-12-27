package game

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 169: real-money charge refusal, refund info, Akashi taps and
// general-blueprint quick exchange.
type charge169 struct {
	g *Game
	c *connection.Client
}

func charge169Fixture(t *testing.T) *charge169 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return &charge169{g: g, c: &connection.Client{CommanderID: player.ID}}
}

func (f *charge169) items(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.ListItems(t.Context(), f.c.CommanderID)
	must(t, err)
	for _, row := range rows {
		if row.ItemID == id {
			return row.Count
		}
	}
	return 0
}

func (f *charge169) grant(t *testing.T, fn func(tx *Tx) error) {
	t.Helper()
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, fn)
	must(t, err)
}

func TestCharge169Refusals(t *testing.T) {
	f := charge169Fixture(t)
	// No payment provider: every real-money entry is answered, never an
	// error to the caller, and nothing is stored or granted.
	for _, shop := range []uint32{0, 1, 999999} {
		must(t, f.g.handleCharge(f.c, &protobuf.CS_11501{
			ShopId: proto.Uint32(shop), Device: proto.Uint32(0),
		}))
		must(t, f.g.handleRefundCharge(f.c, &protobuf.CS_11513{
			ShopId: proto.Uint32(shop), Device: proto.Uint32(1),
		}))
	}
	// Unknown pay ids confirm/fail without granting gems.
	must(t, f.g.handleChargeConfirm(f.c, &protobuf.CS_11504{
		PayId: proto.String("nope"), PayIdBili: proto.String(""),
	}))
	must(t, f.g.handleChargeConfirm(f.c, &protobuf.CS_11504{
		PayId: proto.String(""), PayIdBili: proto.String(""),
	}))
	must(t, f.g.handleChargeFailed(f.c, &protobuf.CS_11510{
		PayId: proto.String("nope"), Code: proto.Uint32(1),
	}))
	// Refund info is always the empty list, whatever type is asked.
	for _, typ := range []uint32{0, 1, 999999} {
		must(t, f.g.handleRefundInfo(f.c, &protobuf.CS_11023{Type: proto.Uint32(typ)}))
	}
	exp, err := chargeExp(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if exp != 0 {
		t.Fatalf("charge refusals stored exp %d", exp)
	}
}

func TestCharge169ClickMingShi(t *testing.T) {
	f := charge169Fixture(t)
	tap := func() {
		t.Helper()
		must(t, f.g.handleClickMingShi(f.c, &protobuf.CS_11506{State: proto.Uint32(0)}))
	}
	exp := func() uint32 {
		t.Helper()
		got, err := chargeExp(t.Context(), f.g.DB.Queries, f.c.CommanderID)
		must(t, err)
		return got
	}
	if got := exp(); got != 0 {
		t.Fatalf("initial exp %d", got)
	}
	tap()
	if got := exp(); got != mingShiExp {
		t.Fatalf("after one tap exp %d, want %d", got, mingShiExp)
	}
	tap()
	if got := exp(); got != 2*mingShiExp {
		t.Fatalf("after two taps exp %d, want %d", got, 2*mingShiExp)
	}
	// Third tap the same server day is refused and adds nothing.
	tap()
	tap()
	if got := exp(); got != 2*mingShiExp {
		t.Fatalf("past daily limit exp %d, want %d", got, 2*mingShiExp)
	}
	row, err := f.g.DB.GetChargeExp(t.Context(), f.c.CommanderID)
	must(t, err)
	if row.Taps != mingShiDailyTaps {
		t.Fatalf("taps %d, want %d", row.Taps, mingShiDailyTaps)
	}
	// A row tapped on an earlier server day resets the count: the next
	// tap succeeds again and keeps the accumulated exp.
	yesterday := time.Now().AddDate(0, 0, -2).Unix()
	f.grant(t, func(tx *Tx) error {
		return tx.SaveChargeExp(context.Background(), db.SaveChargeExpParams{
			CommanderID: f.c.CommanderID, Exp: row.Exp, Taps: mingShiDailyTaps, TappedAt: yesterday,
		})
	})
	tap()
	if got := exp(); got != 3*mingShiExp {
		t.Fatalf("after day reset exp %d, want %d", got, 3*mingShiExp)
	}
	row, err = f.g.DB.GetChargeExp(t.Context(), f.c.CommanderID)
	must(t, err)
	if row.Taps != 1 {
		t.Fatalf("taps after reset %d, want 1", row.Taps)
	}
}

func TestBlueprint169QuickExchange(t *testing.T) {
	f := charge169Fixture(t)
	general, err := generalBlueprints()
	must(t, err)
	if len(general) == 0 {
		t.Fatal("no general blueprints")
	}
	box := general[0] // 42000, choices include [2 42001 1]
	use, ok := itemUses[box]
	if !ok || len(use.choices) == 0 {
		t.Fatalf("general blueprint %d use %+v", box, use)
	}
	choice := use.choices[0]
	if len(choice) < 3 || choice[0] != dropTypeItem {
		t.Fatalf("choice %v", choice)
	}
	picked := choice[1]
	exchange := func(entries ...*protobuf.CS_15002) {
		t.Helper()
		must(t, f.g.handleQuickExchangeBlueprint(f.c, &protobuf.CS_15012{UseList: entries}))
	}
	entry := func(id, count uint32, arg []uint32) *protobuf.CS_15002 {
		return &protobuf.CS_15002{Id: proto.Uint32(id), Count: proto.Uint32(count), Arg: arg}
	}
	// Empty list succeeds and changes nothing.
	exchange()
	// Non-general item, bad choice and zero count are refused, nothing spent.
	f.grant(t, func(tx *Tx) error { return tx.AddItem(box, 3) })
	beforeBox, beforePicked := f.items(t, box), f.items(t, picked)
	exchange(entry(999999, 1, choice))
	exchange(entry(box, 1, []uint32{2, 999999, 1}))
	exchange(entry(box, 0, choice))
	exchange(entry(box, 1, nil))
	if f.items(t, box) != beforeBox || f.items(t, picked) != beforePicked {
		t.Fatalf("refused exchange changed items box %d->%d picked %d->%d",
			beforeBox, f.items(t, box), beforePicked, f.items(t, picked))
	}
	// Count beyond holdings is refused whole.
	exchange(entry(box, beforeBox+1, choice))
	if f.items(t, box) != beforeBox || f.items(t, picked) != beforePicked {
		t.Fatalf("over-count exchange changed items")
	}
	// One good entry: one box spent, choice count granted.
	exchange(entry(box, 1, choice))
	if got := f.items(t, box); got != beforeBox-1 {
		t.Fatalf("box %d, want %d", got, beforeBox-1)
	}
	if got := f.items(t, picked); got != beforePicked+choice[2] {
		t.Fatalf("picked %d, want %d", got, beforePicked+choice[2])
	}
	// Mixed list: refused entry leaves the good one to go through
	// (each entry is its own transaction).
	exchange(entry(999999, 1, choice), entry(box, 2, choice))
	if got := f.items(t, box); got != beforeBox-3 {
		t.Fatalf("box after mixed %d, want %d", got, beforeBox-3)
	}
	if got := f.items(t, picked); got != beforePicked+3*choice[2] {
		t.Fatalf("picked after mixed %d, want %d", got, beforePicked+3*choice[2])
	}
}
