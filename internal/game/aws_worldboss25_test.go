package game

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

const (
	boss25Group   = 970115
	boss25Ship    = 9701151
	boss25Crystal = 21068
)

func TestWorldBoss25SeasonAndLadders(t *testing.T) {
	fullManualFixture(t)
	start := time.Date(2026, time.December, 10, 0, 0, 0, 0, gamedata.Zone())
	end := time.Date(2027, time.March, 11, 23, 59, 59, 0, gamedata.Zone())
	for _, tc := range []struct {
		at   time.Time
		want uint32
	}{
		{start.Add(-time.Second), 24},
		{start, 25}, // 24 is also open on the first day of 25.
		{end.Add(-time.Second), 25},
		{end, 0},
	} {
		if got := currentWorldBoss(tc.at); got != tc.want {
			t.Errorf("at %v got boss %d, want %d", tc.at, got, tc.want)
		}
	}
	if len(worldBossTemplates) != 25 || len(worldBossLevels) != 375 || worldBossTemplates[25].MetaID != boss25Group {
		t.Fatalf("bosses %d levels %d boss 25 %+v", len(worldBossTemplates), len(worldBossLevels), worldBossTemplates[25])
	}
	for id := uint32(1); id <= 25; id++ {
		group := worldBossTemplates[id].MetaID
		cfg := metaShips[group]
		steps := 55
		if id <= 3 {
			steps = 47
		}
		if cfg.Type != metaTypePt || len(cfg.Target) != steps || len(cfg.AwardDisplay) != steps {
			t.Fatalf("boss %d group %d: type %d targets %d awards %d", id, group, cfg.Type, len(cfg.Target), len(cfg.AwardDisplay))
		}
		var targets []uint32
		for i, award := range cfg.AwardDisplay {
			if len(award) != 3 || award[2] == 0 || (i > 0 && cfg.Target[i] <= cfg.Target[i-1]) {
				t.Fatalf("boss %d invalid step %d: %v", id, i, award)
			}
			if award[0] == dropTypeShip {
				if award[1] != group*10+1 || award[2] != 1 {
					t.Fatalf("boss %d at %d: %v", id, cfg.Target[i], award)
				}
				targets = append(targets, cfg.Target[i])
			}
		}
		if !slices.Equal(targets, []uint32{5000, 10000, 15000, 20000, 25000}) {
			t.Fatalf("boss %d ship targets %v", id, targets)
		}
	}
}

func TestWorldBoss25SyncAwards(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	ctx := context.Background()
	client := &connection.Client{CommanderID: id}
	cfg := metaShips[boss25Group]
	crystal := metaBreakouts[boss25Ship].Item1
	if got := mp127GroupShips(t, g, id, boss25Group); len(got) != 0 {
		t.Fatalf("expected an empty META group, got %v", got)
	}
	initialGold := voteResource(t, g, id, 1)
	initialItems := map[uint32]uint32{21925: mgItem(t, g, id, 21925)}
	if crystal != boss25Crystal || !storableDrop(dropTypeItem, crystal) || !storableDrop(dropTypeItem, 21925) {
		t.Fatalf("invalid breakout crystal %d or missing sync display item", crystal)
	}
	initialItems[crystal] = mgItem(t, g, id, crystal)
	for _, drop := range cfg.AwardDisplay {
		if len(drop) == 3 && drop[0] == dropTypeItem {
			initialItems[drop[1]] = mgItem(t, g, id, drop[1])
		}
	}

	// Read the login projections again after each claim, including retries.
	check := func(points, claimed, crystals uint32) {
		t.Helper()
		client = &connection.Client{CommanderID: id}
		must(t, g.handleMetaPTData(client, &protobuf.CS_34001{GroupId: []uint32{boss25Group}}))
		if pt, ok := mp127Pt(t, g, id, boss25Group); !ok || pt != points {
			t.Fatalf("sync points %d, want %d", pt, points)
		}
		n := 0
		if claimed > 0 {
			n = slices.Index(cfg.Target, claimed) + 1
			if n == 0 || n > len(cfg.AwardDisplay) {
				t.Fatalf("missing target %d", claimed)
			}
		}
		if got := mp127Claimed(t, g, id, boss25Group); !slices.Equal(got, cfg.Target[:n]) {
			t.Fatalf("group 970115 at %d: claimed %v, want %v", points, got, cfg.Target[:n])
		}
		items, gold := maps.Clone(initialItems), initialGold
		wantShips := 0
		if claimed >= 5000 {
			wantShips = 1
			items[crystal] += crystals
		}
		for _, drop := range cfg.AwardDisplay[:n] {
			switch drop[0] {
			case dropTypeResource:
				gold += drop[2]
			case dropTypeItem:
				items[drop[1]] += drop[2]
			}
		}
		if got := voteResource(t, g, id, 1); got != gold {
			t.Fatalf("at %d gold %d, want %d", points, got, gold)
		}
		for item, want := range items {
			if got := mgItem(t, g, id, item); got != want {
				t.Fatalf("at %d item %d: %d, want %d", points, item, got, want)
			}
		}
		ships, err := g.DB.ListShipsByCommander(ctx, id)
		must(t, err)
		list, err := shipList(ctx, g.DB.Queries, id, ships)
		must(t, err)
		total := 0
		for _, ship := range list.GetShiplist() {
			if shipGroup(ship.GetTemplateId()) != boss25Group {
				continue
			}
			if ship.GetTemplateId() != boss25Ship {
				t.Fatalf("unexpected 970115 template %d", ship.GetTemplateId())
			}
			total++
			template, ok := ownableShip(boss25Ship)
			if !ok || template.GroupType != boss25Group || len(ship.EquipInfoList) != shipEquipSlots {
				t.Fatal("missing template, skin, group or equipment slots at relog")
			}
			for slot, equip := range template.equips() {
				if got := ship.EquipInfoList[slot].GetId(); got != equip {
					t.Fatalf("slot %d: got %d, want %d", slot+1, got, equip)
				}
			}
			if len(ship.SkillIdList) != len(template.Skills) {
				t.Fatalf("skills %v, want %v", ship.SkillIdList, template.Skills)
			}
			for _, skill := range ship.SkillIdList {
				if skill.GetSkillLv() != 1 || !slices.Contains(template.Skills, skill.GetSkillId()) {
					t.Fatalf("unexpected starter skill %v", skill)
				}
			}
		}
		if total != wantShips {
			t.Fatalf("at %d have %d ships in group 970115, want %d", points, total, wantShips)
		}
	}

	mp127SetPt(t, g, id, boss25Group, 4999)
	mp127Award(t, g, client, boss25Group, 5000)
	check(4999, 0, 0)
	// The jump to 20,000 includes both the 15,000 and 20,000 duplicates.
	for _, tc := range []struct {
		target, crystals uint32
	}{{5000, 0}, {10000, 1}, {20000, 3}, {25000, 4}, {70000, 4}} {
		mp127SetPt(t, g, id, boss25Group, tc.target)
		mp127Award(t, g, client, boss25Group, tc.target)
		check(tc.target, tc.target, tc.crystals)
		mp127Award(t, g, client, boss25Group, tc.target)
		check(tc.target, tc.target, tc.crystals)
	}
}

func TestWorldBoss25SyncRollback(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	client := &connection.Client{CommanderID: id}
	mp127SetPt(t, g, id, boss25Group, 25000)
	mp127Award(t, g, client, boss25Group, 300)
	before := mp127Claimed(t, g, id, boss25Group)
	if !slices.Equal(before, []uint32{100, 300}) {
		t.Fatalf("failed to collect the first two rewards: %v", before)
	}
	// Force AddShip to fail after earlier items in this batch.
	original := ownableShips
	ownableShips = maps.Clone(original)
	t.Cleanup(func() { ownableShips = original })
	delete(ownableShips, boss25Ship)
	items, err := g.DB.ListItems(context.Background(), id)
	must(t, err)
	gold := voteResource(t, g, id, 1)
	ships := mp127GroupShips(t, g, id, boss25Group)
	stock := mgItem(t, g, id, boss25Crystal)
	mp127Award(t, g, client, boss25Group, 25000)
	after, err := g.DB.ListItems(context.Background(), id)
	must(t, err)
	if mgItem(t, g, id, boss25Crystal) != stock {
		t.Fatal("failed ship grant changed the crystal balance")
	}
	if !slices.Equal(items, after) || voteResource(t, g, id, 1) != gold || !slices.Equal(mp127GroupShips(t, g, id, boss25Group), ships) {
		t.Fatal("failed ship grant committed part of the batch")
	}
	if got := mp127Claimed(t, g, id, boss25Group); !slices.Equal(got, before) {
		t.Fatalf("failed batch changed claimed targets from %v to %v", before, got)
	}
	if pt, ok := mp127Pt(t, g, id, boss25Group); !ok || pt != 25000 {
		t.Fatalf("after rollback: pt %d, present %v", pt, ok)
	}
}

func TestWorldBoss25SyncRetryAfterCrystalRollback(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	id := player.ID
	cfg := metaShips[boss25Group]
	start := slices.Index(cfg.Target, 5000) + 1
	end := slices.Index(cfg.Target, 25000) + 1
	if start == 0 || end <= start || end > len(cfg.AwardDisplay) {
		t.Fatal("missing 5,000 to 25,000 sync interval")
	}
	mp127SetPt(t, g, id, boss25Group, 25000)
	mp127Award(t, g, &connection.Client{CommanderID: id}, boss25Group, 5000)
	if got := mp127GroupShips(t, g, id, boss25Group); !slices.Equal(got, []uint32{boss25Ship}) {
		t.Fatalf("expected the first hull, got %v", got)
	}
	ships, err := g.DB.ListShipsByCommander(ctx, id)
	must(t, err)
	bag := func() map[uint32]uint32 {
		t.Helper()
		rows, err := g.DB.ListItems(ctx, id)
		must(t, err)
		items := make(map[uint32]uint32, len(rows))
		for _, row := range rows {
			items[row.ItemID] = row.Count
		}
		return items
	}
	wantItems := bag()
	if wantItems[boss25Crystal] != 0 {
		t.Fatal("unexpected crystal before the first duplicate")
	}
	wantGold := voteResource(t, g, id, ResourceGold)
	check := func(level int) {
		t.Helper()
		if got := mp127Claimed(t, g, id, boss25Group); !slices.Equal(got, cfg.Target[:level]) {
			t.Fatalf("claimed %v, want %v", got, cfg.Target[:level])
		}
		if pt, ok := mp127Pt(t, g, id, boss25Group); !ok || pt != 25000 {
			t.Fatalf("sync points %d, present %v", pt, ok)
		}
		gotShips, err := g.DB.ListShipsByCommander(ctx, id)
		must(t, err)
		if !slices.Equal(ships, gotShips) {
			t.Fatal("duplicate rewards changed the dock")
		}
		if got := bag(); !maps.Equal(got, wantItems) {
			t.Fatalf("items %v, want %v", got, wantItems)
		}
		if got := voteResource(t, g, id, ResourceGold); got != wantGold {
			t.Fatalf("gold %d, want %d", got, wantGold)
		}
	}
	check(start)

	// The second UPSERT must see the first crystal inside this transaction.
	manualSQL(t, g, fmt.Sprintf(`CREATE TRIGGER fail_second_crystal BEFORE UPDATE OF count ON commander_items
		WHEN OLD.item_id = %d AND OLD.count = 1 AND NEW.count = 2
		BEGIN SELECT RAISE(ABORT, 'second crystal blocked'); END`, boss25Crystal))
	err = g.handleMetaPTAward(&connection.Client{CommanderID: id}, &protobuf.CS_34003{
		GroupId: proto.Uint32(boss25Group), TargetPt: proto.Uint32(25000),
	})
	manualSQL(t, g, "DROP TRIGGER fail_second_crystal")
	if err == nil || !strings.Contains(err.Error(), "second crystal blocked") {
		t.Fatalf("expected failure at the second crystal, got %v", err)
	}
	check(start)

	for _, drop := range cfg.AwardDisplay[start:end] {
		switch drop[0] {
		case dropTypeItem:
			wantItems[drop[1]] += drop[2]
		case dropTypeResource:
			wantGold += drop[2]
		}
	}
	wantItems[boss25Crystal] += 4
	for range 2 {
		mp127Award(t, g, &connection.Client{CommanderID: id}, boss25Group, 25000)
		check(end)
	}
}

// TestWorldBoss25Growth spends the crystals on the hull obtained in the
// same 25,000-point claim. All materials except the last 3,000 gold come
// from the ladder. Only the ship level is advanced by the fixture.
func TestWorldBoss25Growth(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	ctx := context.Background()
	client := &connection.Client{CommanderID: id}
	mp127SetPt(t, g, id, boss25Group, 25000)
	mp127Award(t, g, client, boss25Group, 25000)
	ships, err := g.DB.ListShipsByCommander(ctx, id)
	must(t, err)
	var hull uint32
	for _, ship := range ships {
		if shipGroup(ship.TemplateID) == boss25Group {
			if hull != 0 || ship.TemplateID != boss25Ship {
				t.Fatalf("unexpected extra hull or template %d", ship.TemplateID)
			}
			hull = ship.ID
		}
	}
	if hull == 0 || mgItem(t, g, id, boss25Crystal) != 4 {
		t.Fatal("25,000-point claim must give one ship and four crystals")
	}
	base, ok := ownableShip(boss25Ship)
	if !ok || base.defaultSkin != 9701150 || !shipSkins[base.defaultSkin].words || base.equips() != [3]uint32{} || len(base.Skills) != 0 {
		t.Fatal("unexpected starter skin, words, equipment or skills")
	}

	research := []uint32{802440, 802450, 802460}
	if !slices.Equal(metaTacticsSkills[boss25Ship], research) {
		t.Fatalf("research skills %v", metaTacticsSkills[boss25Ship])
	}
	for _, skill := range research {
		if metaSkillMaxLevel(skill) != 10 || len(metaSkillTasksByLevel[skill]) != 9 {
			t.Fatalf("incomplete research for %d", skill)
		}
		for level := uint32(1); level < 10; level++ {
			if metaSkillTasksByLevel[skill][level].NeedExp == 0 {
				t.Fatalf("skill %d has no cost for level %d", skill, level)
			}
		}
		must(t, g.handleMetaTacticsUnlock(client, &protobuf.CS_63311{
			ShipId: proto.Uint32(hull), SkillId: proto.Uint32(skill), Index: proto.Uint32(1),
		}))
	}
	for _, item := range []uint32{16003, 16023} {
		if got := mgItem(t, g, id, item); got != 0 {
			t.Fatalf("unlock material %d: %d left", item, got)
		}
	}

	// The first 37 steps supply only 280 of the 444 torpedo materials.
	// Collect the remaining items from the ladder before repairing the hull.
	mp127SetPt(t, g, id, boss25Group, 70000)
	mp127Award(t, g, client, boss25Group, 70000)
	if mgItem(t, g, id, 21131) != 460 || mgItem(t, g, id, 21121) != 220 || mgItem(t, g, id, boss25Crystal) != 4 {
		t.Fatal("unexpected repair materials or crystals at 70,000 points")
	}
	cfg := metaShips[boss25Group]
	for _, list := range cfg.repairs() {
		for _, node := range list {
			must(t, g.handleMetaRepair(client, &protobuf.CS_63301{ShipId: proto.Uint32(hull), RepairId: proto.Uint32(node)}))
		}
	}
	done, err := g.DB.ListMetaRepairs(ctx, hull)
	must(t, err)
	if _, exp := metaRepairLevels(cfg, done); len(done) != 50 || exp != 5000 {
		t.Fatalf("completed %d repairs for %d exp", len(done), exp)
	}

	if torpedo, reload := mgItem(t, g, id, 21131), mgItem(t, g, id, 21121); torpedo != 16 || reload != 4 {
		t.Fatalf("after repairs: torpedo %d, reload %d", torpedo, reload)
	}
	must(t, g.DB.AddResource(ctx, db.AddResourceParams{CommanderID: id, ResourceID: ResourceGold, Amount: 3000}))
	energy := &protobuf.CS_63303{ShipId: proto.Uint32(hull)}
	for _, tc := range []struct {
		level, next, gold, crystals, barrage uint32
	}{
		{10, 9701152, 1000, 1, 802471},
		{30, 9701153, 3000, 1, 802471},
		{70, 9701154, 10000, 2, 802472},
	} {
		gold := voteResource(t, g, id, ResourceGold)
		stock := mgItem(t, g, id, boss25Crystal)
		setLevel := func(level uint32) {
			manualSQL(t, g, "UPDATE ships SET level = ? WHERE id = ? AND commander_id = ?", level, hull, id)
		}
		setLevel(tc.level - 1)
		must(t, g.handleMetaEnergy(client, energy))
		if voteResource(t, g, id, ResourceGold) != gold || mgItem(t, g, id, boss25Crystal) != stock {
			t.Fatalf("early activation at level %d spent resources", tc.level-1)
		}
		setLevel(tc.level)
		must(t, g.handleMetaEnergy(client, energy))
		if voteResource(t, g, id, ResourceGold) != gold-tc.gold || mgItem(t, g, id, boss25Crystal) != stock-tc.crystals {
			t.Fatalf("wrong activation cost at level %d", tc.level)
		}
		ship, err := g.DB.GetShip(ctx, db.GetShipParams{CommanderID: id, ID: hull})
		must(t, err)
		if ship.TemplateID != tc.next {
			t.Fatalf("level %d: template %d, want %d", tc.level, ship.TemplateID, tc.next)
		}
		rows, err := g.DB.ListShipSkillsByCommander(ctx, id)
		must(t, err)
		var got []uint32
		for _, row := range rows {
			if row.ShipID == hull {
				got = append(got, row.SkillID)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, append(slices.Clone(research), tc.barrage)) {
			t.Fatalf("template %d skills %v", tc.next, got)
		}
	}
	mp127Award(t, g, &connection.Client{CommanderID: id}, boss25Group, 70000)
	if got := mp127GroupShips(t, g, id, boss25Group); !slices.Equal(got, []uint32{9701154}) || mgItem(t, g, id, boss25Crystal) != 0 {
		t.Fatalf("retry after full activation: hulls %v, crystals %d", got, mgItem(t, g, id, boss25Crystal))
	}
}
