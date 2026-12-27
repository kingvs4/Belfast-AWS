package game

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 127 (2026-12-12): the META Sync Point ladder (metapt.go). Before this
// no test called its entries: CS_34001 (handleMetaPTData) and CS_34003
// (handleMetaPTAward). The data: ship_strengthen_meta 970108 is type 1 (a
// Sync Point META ship), 55 targets 100, 300, 500, 700, 1000, ... 5000 (the
// 13th), ... 70000 with 55 award_display entries, the first 13
// [2 21131 5] [1 1 3000] [2 21131 5] [2 21131 10] [1 1 3000] [2 21121 10]
// [2 21131 15] [2 15008 300] [2 21121 15] [2 21131 20] [2 15008 300]
// [2 21121 20] [4 9701081 1]; 970109 is type 1 as well, 970207 type 2,
// 970101 type 3.

const (
	mp127Group   = 970108
	mp127Other   = 970109
	mp127Ship    = 9701081
	mp127Crystal = 21049 // 970108's ship_transform.exclusive_item and ship_meta_breakout.item1
	mp127Common  = 21000 // ship_transform.common_item
	mp127Type2   = 970207
	mp127Type3   = 970101
)

func mp127Claimed(t *testing.T, g *Game, commander, group uint32) []uint32 {
	t.Helper()
	awards, err := g.DB.ListMetaPtAwards(context.Background(), commander)
	must(t, err)
	var out []uint32
	for _, award := range awards {
		if award.GroupID == group {
			out = append(out, award.Target)
		}
	}
	return out
}

func mp127Pt(t *testing.T, g *Game, commander, group uint32) (uint32, bool) {
	t.Helper()
	pts, err := g.DB.ListMetaPts(context.Background(), commander)
	must(t, err)
	for _, row := range pts {
		if row.GroupID == group {
			return row.Pt, true
		}
	}
	return 0, false
}

func mp127SetPt(t *testing.T, g *Game, commander, group, pt uint32) {
	t.Helper()
	manualSQL(t, g, "INSERT INTO meta_pts (commander_id, group_id, pt) VALUES (?, ?, ?) ON CONFLICT (commander_id, group_id) DO UPDATE SET pt = excluded.pt", commander, group, pt)
}

func mp127Award(t *testing.T, g *Game, client *connection.Client, group, target uint32) {
	t.Helper()
	must(t, g.handleMetaPTAward(client, &protobuf.CS_34003{GroupId: proto.Uint32(group), TargetPt: proto.Uint32(target)}))
}

// mp127Holdings is what the ladder's first 13 steps give.
type mp127Holdings struct {
	i21131, i21121, res1 uint32
	ships                int
}

func mp127Hold(t *testing.T, g *Game, commander uint32) mp127Holdings {
	t.Helper()
	return mp127Holdings{mgItem(t, g, commander, 21131), mgItem(t, g, commander, 21121), voteResource(t, g, commander, 1), rf126Ships(t, g, commander, mp127Ship)}
}

func TestMP127DataAndRefusals(t *testing.T) {
	// the fixture loads the data
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}

	config, ok := metaShips[mp127Group]
	if !ok || config.Type != metaTypePt || len(config.Target) != 55 || len(config.AwardDisplay) != 55 {
		t.Fatalf("970108 is %+v (known %v)", config, ok)
	}
	if want := []uint32{100, 300, 500, 700, 1000}; !reflect.DeepEqual(config.Target[:5], want) || config.Target[12] != 5000 || config.Target[54] != 70000 {
		t.Fatalf("970108 targets %v", config.Target)
	}
	wantAwards := [][]uint32{{2, 21131, 5}, {1, 1, 3000}, {2, 21131, 5}, {2, 21131, 10}, {1, 1, 3000}, {2, 21121, 10}, {2, 21131, 15}, {2, 15008, 300}, {2, 21121, 15}, {2, 21131, 20}, {2, 15008, 300}, {2, 21121, 20}, {4, mp127Ship, 1}}
	if !reflect.DeepEqual(config.AwardDisplay[:13], wantAwards) {
		t.Fatalf("970108 first 13 awards %v", config.AwardDisplay[:13])
	}
	if metaShips[mp127Other].Type != metaTypePt || metaShips[mp127Type2].Type != 2 || metaShips[mp127Type3].Type != 3 {
		t.Fatalf("types %d %d %d", metaShips[mp127Other].Type, metaShips[mp127Type2].Type, metaShips[mp127Type3].Type)
	}

	// CS_34001 only reads
	must(t, g.handleMetaPTData(client, &protobuf.CS_34001{GroupId: []uint32{mp127Group, 999999, mp127Type2}}))
	if _, ok := mp127Pt(t, g, id, mp127Group); ok {
		t.Fatal("CS_34001 stored a pt row")
	}

	hold := mp127Hold(t, g, id)
	nothing := func(name string) {
		t.Helper()
		for _, group := range []uint32{mp127Group, 999999, mp127Type2, mp127Type3} {
			if got := mp127Claimed(t, g, id, group); len(got) != 0 {
				t.Fatalf("%s: group %d claimed %v", name, group, got)
			}
		}
		if got := mp127Hold(t, g, id); got != hold {
			t.Fatalf("%s: holdings %+v, want %+v", name, got, hold)
		}
	}

	mp127Award(t, g, client, mp127Group, 100)
	nothing("no pt row")
	for _, group := range []uint32{999999, mp127Type2, mp127Type3} {
		mp127SetPt(t, g, id, group, 100000)
		mp127Award(t, g, client, group, 100)
		nothing("not a Sync Point group")
	}
	mp127SetPt(t, g, id, mp127Group, 299)
	mp127Award(t, g, client, mp127Group, 300)
	nothing("a point short")
	mp127SetPt(t, g, id, mp127Group, 100000)
	mp127Award(t, g, client, mp127Group, 400)
	nothing("a target off the ladder")
	mp127Award(t, g, client, mp127Group, 0)
	nothing("target 0")
	mp127Award(t, g, client, mp127Group, 100001)
	nothing("a target past the ladder")
}

func TestMP127AwardLadder(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	config := metaShips[mp127Group]

	// another group's claimed steps don't count for this one
	manualSQL(t, g, "INSERT INTO meta_pt_awards (commander_id, group_id, target) VALUES (?, ?, 100), (?, ?, 300)", id, mp127Other, id, mp127Other)

	h0 := mp127Hold(t, g, id)
	initial := mgItem(t, g, id, mp127Crystal)
	mp127SetPt(t, g, id, mp127Group, 300)
	mp127Award(t, g, client, mp127Group, 300)
	if got := mp127Claimed(t, g, id, mp127Group); !reflect.DeepEqual(got, []uint32{100, 300}) {
		t.Fatalf("claimed %v at 300, want [100 300]", got)
	}
	h1 := mp127Hold(t, g, id)
	if want := (mp127Holdings{h0.i21131 + 5, h0.i21121, h0.res1 + 3000, h0.ships}); h1 != want {
		t.Fatalf("after steps 0-1 %+v, want %+v", h1, want)
	}
	if pt, _ := mp127Pt(t, g, id, mp127Group); pt != 300 {
		t.Fatalf("pt %d after the claim, want 300 (not spent)", pt)
	}

	// a step taken already, or one below it
	for _, target := range []uint32{300, 100} {
		mp127Award(t, g, client, mp127Group, target)
		if got := mp127Claimed(t, g, id, mp127Group); len(got) != 2 || mp127Hold(t, g, id) != h1 {
			t.Fatalf("claimed %d again: %v", target, got)
		}
	}
	if got := mp127Claimed(t, g, id, mp127Other); !reflect.DeepEqual(got, []uint32{100, 300}) {
		t.Fatalf("the other group's steps %v", got)
	}

	// steps 2-12 at once, the META ship among them
	mp127SetPt(t, g, id, mp127Group, 5000)
	mp127Award(t, g, client, mp127Group, 5000)
	if got := mp127Claimed(t, g, id, mp127Group); !reflect.DeepEqual(got, config.Target[:13]) {
		t.Fatalf("claimed %v at 5000, want %v", got, config.Target[:13])
	}
	h2 := mp127Hold(t, g, id)
	if want := (mp127Holdings{h1.i21131 + 50, h1.i21121 + 45, h1.res1 + 3000, h1.ships + 1}); h2 != want {
		t.Fatalf("after steps 2-12 %+v, want %+v", h2, want)
	}

	if stock := mgItem(t, g, id, mp127Crystal); stock != initial {
		t.Fatalf("first ship gave crystals: %d -> %d", initial, stock)
	}

	// the whole ladder, then nothing more
	mp127SetPt(t, g, id, mp127Group, 70000)
	mp127Award(t, g, client, mp127Group, 70000)
	if got := mp127Claimed(t, g, id, mp127Group); !reflect.DeepEqual(got, config.Target) {
		t.Fatalf("claimed %d steps at 70000, want all 55", len(got))
	}
	h3 := mp127Hold(t, g, id)
	if h3.ships != h2.ships || mgItem(t, g, id, mp127Crystal) != initial+4 {
		t.Fatalf("full ladder: %d ships, %d crystals", h3.ships, mgItem(t, g, id, mp127Crystal))
	}
	mp127Award(t, g, client, mp127Group, 70000)
	if stock := mgItem(t, g, id, mp127Crystal); stock != initial+4 {
		t.Fatalf("retry changed crystal balance to %d", stock)
	}
	if got := mp127Claimed(t, g, id, mp127Group); len(got) != 55 || mp127Hold(t, g, id) != h3 {
		t.Fatalf("claimed past the ladder: %d steps", len(got))
	}
}

// TestMP127TypeChecked: every type 2 / 3 row has an empty ladder, so with
// the data as it is the target is never found anyway; the type check is
// tested on a type 2 entry given 970108's ladder for the test.
func TestMP127TypeChecked(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	ladder, ok := metaShips[mp127Group]
	old, known := metaShips[mp127Type2]
	if !ok || !known || old.Type != 2 || len(old.Target) != 0 || len(old.AwardDisplay) != 0 {
		t.Fatalf("970207 is %+v (known %v)", old, known)
	}
	t.Cleanup(func() { metaShips[mp127Type2] = old })
	swapped := old
	swapped.Target, swapped.AwardDisplay = ladder.Target, ladder.AwardDisplay
	metaShips[mp127Type2] = swapped
	mp127SetPt(t, g, id, mp127Type2, 100000)
	h0 := mp127Hold(t, g, id)

	mp127Award(t, g, client, mp127Type2, 300)
	if got := mp127Claimed(t, g, id, mp127Type2); len(got) != 0 || mp127Hold(t, g, id) != h0 {
		t.Fatalf("type 2 with a ladder claimed %v", got)
	}
	// the same entry as type 1 is given: the swap itself works
	swapped.Type = metaTypePt
	metaShips[mp127Type2] = swapped
	mp127Award(t, g, client, mp127Type2, 300)
	if got := mp127Claimed(t, g, id, mp127Type2); !reflect.DeepEqual(got, []uint32{100, 300}) {
		t.Fatalf("type 1 control claimed %v, want [100 300]", got)
	}
}

func TestMP127AwardBeyondDisplay(t *testing.T) {
	// the fixture loads the data, so the entry is swapped after it
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	old, ok := metaShips[mp127Group]
	if !ok || len(old.Target) < 3 || len(old.AwardDisplay) < 3 {
		t.Fatalf("970108 is %+v (known %v)", old, ok)
	}
	short := old
	short.AwardDisplay = old.AwardDisplay[:2:2]
	metaShips[mp127Group] = short
	t.Cleanup(func() { metaShips[mp127Group] = old })
	mp127SetPt(t, g, id, mp127Group, 5000)
	h0 := mp127Hold(t, g, id)

	// a target past the award_display entries: refused
	mp127Award(t, g, client, mp127Group, 500)
	if got := mp127Claimed(t, g, id, mp127Group); len(got) != 0 || mp127Hold(t, g, id) != h0 {
		t.Fatalf("claimed past award_display: %v", got)
	}
	// the last one with an award: given
	mp127Award(t, g, client, mp127Group, 300)
	if got := mp127Claimed(t, g, id, mp127Group); !reflect.DeepEqual(got, []uint32{100, 300}) {
		t.Fatalf("claimed %v at 300, want [100 300]", got)
	}
}

func mp127GroupShips(t *testing.T, g *Game, id, group uint32) []uint32 {
	t.Helper()
	rows, err := g.DB.ListShipsByCommander(context.Background(), id)
	must(t, err)
	var templates []uint32
	for _, row := range rows {
		if shipGroup(row.TemplateID) == group {
			templates = append(templates, row.TemplateID)
		}
	}
	return templates
}

func TestMP127CrystalClaims(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ships    []uint32
		stock    uint32
		steps    []uint32
		balances []uint32
	}{
		{"one request", nil, 0, []uint32{25000}, []uint32{4}},
		{"step by step", nil, 0, []uint32{5000, 10000, 15000, 20000, 25000}, []uint32{0, 1, 2, 3, 4}},
		{"cross two steps", nil, 0, []uint32{10000, 20000, 25000}, []uint32{1, 3, 4}},
		{"already owned", []uint32{mp127Ship}, 0, []uint32{5000}, []uint32{1}},
		{"limit broken with stock", []uint32{9701082}, 1, []uint32{5000, 10000}, []uint32{2, 3}},
		{"legacy copies", []uint32{mp127Ship, mp127Ship}, 0, []uint32{5000}, []uint32{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, p, _ := fullManualFixture(t)
			id := p.ID
			ctx := context.Background()
			for _, template := range tc.ships {
				afGiveShip(t, g, id, template)
			}
			if tc.stock > 0 {
				must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: id, ItemID: mp127Crystal, Count: tc.stock}))
			}
			wantShips := tc.ships
			if len(wantShips) == 0 {
				wantShips = []uint32{mp127Ship}
			}
			syncItem := mgItem(t, g, id, 21919)
			cfg := metaShips[mp127Group]
			client := &connection.Client{CommanderID: id}
			for i, target := range tc.steps {
				mp127SetPt(t, g, id, mp127Group, target)
				for range 2 {
					mp127Award(t, g, client, mp127Group, target)
					client = &connection.Client{CommanderID: id}
					must(t, g.handleMetaPTData(client, &protobuf.CS_34001{GroupId: []uint32{mp127Group}}))
					if got := mp127GroupShips(t, g, id, mp127Group); !slices.Equal(got, wantShips) {
						t.Fatalf("at %d: ships %v, want %v", target, got, wantShips)
					}
					if got := mgItem(t, g, id, mp127Crystal); got != tc.balances[i] || mgItem(t, g, id, 21919) != syncItem {
						t.Fatalf("at %d: crystals %d, want %d, sync item %d", target, got, tc.balances[i], mgItem(t, g, id, 21919))
					}
					if pt, ok := mp127Pt(t, g, id, mp127Group); !ok || pt != target {
						t.Fatalf("at %d: points %d, present %v", target, pt, ok)
					}
					n := slices.Index(cfg.Target, target) + 1
					if got := mp127Claimed(t, g, id, mp127Group); n == 0 || !slices.Equal(got, cfg.Target[:n]) {
						t.Fatalf("at %d: claimed %v", target, got)
					}
				}
			}
		})
	}
}

func TestMP127DropListAndNewShips(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	cfg := metaShips[mp127Group]
	// A first claim spanning four ship steps, followed by a duplicate only.
	for _, tc := range []struct {
		from, to uint32
		pushes   int
	}{
		{0, 20000, 1},
		{20000, 25000, 0},
	} {
		start := slices.Index(cfg.Target, tc.from) + 1
		end := slices.Index(cfg.Target, tc.to) + 1
		if end <= start {
			t.Fatalf("missing ladder interval %d..%d", tc.from, tc.to)
		}
		raw := cfg.AwardDisplay[start:end]
		drops := configDrops(raw)
		tx, _, err := g.commit(context.Background(), p.ID, func(tx *Tx) error {
			return tx.grantMetaPTDrops(mp127Group, drops)
		})
		must(t, err)
		if len(tx.newShips) != tc.pushes || (tc.pushes == 1 && tx.newShips[0].GetTemplateId() != mp127Ship) {
			t.Fatalf("at %d: new ships %v", tc.to, tx.newShips)
		}
		if len(drops) != len(raw) {
			t.Fatalf("at %d: got %d drops, want %d", tc.to, len(drops), len(raw))
		}
		for i, entry := range raw {
			if !proto.Equal(drops[i], dropInfo(entry[0], entry[1], entry[2])) {
				t.Fatalf("reply entry %d: %v, want %v", i, drops[i], entry)
			}
		}
	}
	if stock := mgItem(t, g, p.ID, mp127Crystal); stock != 4 {
		t.Fatalf("got %d crystals, want 4", stock)
	}
}

func TestMP127CrystalRollback(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	id := p.ID
	ctx := context.Background()
	client := &connection.Client{CommanderID: id}
	mp127SetPt(t, g, id, mp127Group, 25000)
	mp127Award(t, g, client, mp127Group, 300)
	before := mp127Hold(t, g, id)
	items, err := g.DB.ListItems(ctx, id)
	must(t, err)

	// Force a failure at 15,000 after both the first hull and a crystal.
	original := metaShips[mp127Group]
	bad := original
	bad.AwardDisplay = slices.Clone(original.AwardDisplay)
	i := slices.Index(original.Target, 15000)
	if i < 0 {
		t.Fatal("970108 has no 15,000 step")
	}
	bad.AwardDisplay[i] = []uint32{dropTypeShip, mp127Ship, 2}
	t.Cleanup(func() { metaShips[mp127Group] = original })
	metaShips[mp127Group] = bad
	mp127Award(t, g, client, mp127Group, 25000)
	metaShips[mp127Group] = original

	after, err := g.DB.ListItems(ctx, id)
	must(t, err)
	if !slices.Equal(items, after) || mp127Hold(t, g, id) != before || mgItem(t, g, id, mp127Crystal) != 0 {
		t.Fatal("a failed batch left ships, crystals, items or gold behind")
	}
	if got := mp127Claimed(t, g, id, mp127Group); !slices.Equal(got, []uint32{100, 300}) {
		t.Fatalf("claimed after rollback: %v", got)
	}
	if pt, ok := mp127Pt(t, g, id, mp127Group); !ok || pt != 25000 {
		t.Fatalf("points after rollback: %d, present %v", pt, ok)
	}
	mp127Award(t, g, &connection.Client{CommanderID: id}, mp127Group, 25000)
	if got := mp127GroupShips(t, g, id, mp127Group); !slices.Equal(got, []uint32{mp127Ship}) || mgItem(t, g, id, mp127Crystal) != 4 {
		t.Fatalf("retry after rollback: ships %v, crystals %d", got, mgItem(t, g, id, mp127Crystal))
	}
}

func TestMP127CrystalGuards(t *testing.T) {
	for _, tc := range []struct {
		name      string
		templates []uint32
		stock     uint32
		target    uint32
	}{
		{"mixed legacy stages", []uint32{mp127Ship, 9701082}, 0, 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, p, _ := fullManualFixture(t)
			ctx := context.Background()
			for _, template := range tc.templates {
				afGiveShip(t, g, p.ID, template)
			}
			if tc.stock > 0 {
				must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: p.ID, ItemID: mp127Crystal, Count: tc.stock}))
			}
			mp127SetPt(t, g, p.ID, mp127Group, tc.target)
			before, err := g.DB.ListItems(ctx, p.ID)
			must(t, err)
			gold := voteResource(t, g, p.ID, 1)
			mp127Award(t, g, &connection.Client{CommanderID: p.ID}, mp127Group, tc.target)
			after, err := g.DB.ListItems(ctx, p.ID)
			must(t, err)
			if !slices.Equal(before, after) || voteResource(t, g, p.ID, 1) != gold {
				t.Fatal("unresolved conversion altered the bag or gold")
			}
			if got := mp127GroupShips(t, g, p.ID, mp127Group); !slices.Equal(got, tc.templates) {
				t.Fatalf("existing ships changed to %v", got)
			}
			if got := mp127Claimed(t, g, p.ID, mp127Group); len(got) != 0 {
				t.Fatalf("unresolved conversion claimed %v", got)
			}
		})
	}
}

func TestMP127CommonConversion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		templates  []uint32
		stock      uint32
		target     uint32
		crystals   uint32
		commonItem uint32
	}{
		{"full stars", []uint32{9701084}, 0, 5000, 0, 10},
		{"stock already enough", []uint32{9701083}, 2, 5000, 2, 10},
		{"stock reaches max in batch", []uint32{9701083}, 1, 10000, 2, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, p, _ := fullManualFixture(t)
			ctx := context.Background()
			for _, template := range tc.templates {
				afGiveShip(t, g, p.ID, template)
			}
			if tc.stock > 0 {
				must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: p.ID, ItemID: mp127Crystal, Count: tc.stock}))
			}
			mp127SetPt(t, g, p.ID, mp127Group, tc.target)
			mp127Award(t, g, &connection.Client{CommanderID: p.ID}, mp127Group, tc.target)
			if got := mp127GroupShips(t, g, p.ID, mp127Group); !slices.Equal(got, tc.templates) {
				t.Fatalf("ships %v, want %v", got, tc.templates)
			}
			if got := mgItem(t, g, p.ID, mp127Crystal); got != tc.crystals {
				t.Fatalf("crystals %d, want %d", got, tc.crystals)
			}
			if got := mgItem(t, g, p.ID, mp127Common); got != tc.commonItem {
				t.Fatalf("common conversion item %d, want %d", got, tc.commonItem)
			}
			cfg := metaShips[mp127Group]
			n := slices.Index(cfg.Target, tc.target) + 1
			if got := mp127Claimed(t, g, p.ID, mp127Group); n == 0 || !slices.Equal(got, cfg.Target[:n]) {
				t.Fatalf("claimed %v, want %v", got, cfg.Target[:n])
			}
		})
	}
}

func TestMP127RejectsInvalidTransformAndClaimGap(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	id := p.ID
	client := &connection.Client{CommanderID: id}
	mp127SetPt(t, g, id, mp127Group, 10000)
	original := metaShipTransforms[mp127Group]
	t.Cleanup(func() { metaShipTransforms[mp127Group] = original })
	before := mp127Hold(t, g, id)
	for _, cfg := range []metaShipTransform{
		{},
		{ExclusiveItem: [][]uint32{{dropTypeItem, 21919, 1}}},
	} {
		metaShipTransforms[mp127Group] = cfg
		mp127Award(t, g, client, mp127Group, 10000)
		if got := mp127Claimed(t, g, id, mp127Group); len(got) != 0 || mp127Hold(t, g, id) != before {
			t.Fatalf("bad transform %v committed steps %v or rewards", cfg, got)
		}
		if mgItem(t, g, id, mp127Crystal) != 0 || mgItem(t, g, id, 21919) != 0 {
			t.Fatal("bad transform credited a crystal or sync item")
		}
	}
	metaShipTransforms[mp127Group] = original
	// A later claim alone cannot stand for a prefix of length one.
	manualSQL(t, g, "INSERT INTO meta_pt_awards (commander_id, group_id, target) VALUES (?, ?, 5000)", id, mp127Group)
	mp127Award(t, g, client, mp127Group, 300)
	if got := mp127Claimed(t, g, id, mp127Group); !slices.Equal(got, []uint32{5000}) || mp127Hold(t, g, id) != before {
		t.Fatalf("non-contiguous history changed: %v", got)
	}
}
