package game

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func TestCNDropPackTables(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	var virtual map[uint32]struct {
		Rates json.RawMessage `json:"combination_display"`
	}
	must(t, gamedata.Load("item_virtual_data_statistics", &virtual)())
	boxes, entries := 0, 0
	_, _, err := g.commit(t.Context(), p.ID, func(tx *Tx) error {
		for id, pack := range dropPacks {
			if pack.SkinBox == 0 {
				continue
			}
			boxes++
			box := itemUses[pack.SkinBox]
			if box.usage != usageDrop || len(box.contents) != 7 || !slices.Equal(box.contents[0], []uint32{dropTypeItem, id, 1}) {
				t.Fatalf("%d: wrong contents for %d", id, pack.SkinBox)
			}
			var rates [][2]uint32
			must(t, json.Unmarshal(virtual[id].Rates, &rates))
			if len(rates) != len(pack.Groups) {
				t.Fatalf("%d: %d rates for %d groups", id, len(rates), len(pack.Groups))
			}
			seen := map[uint32]bool{}
			for _, group := range pack.Groups {
				if len(group.Pool) != 1 || len(group.Pool[0]) != 3 {
					t.Fatalf("%d: invalid group %+v", id, group)
				}
				skin := group.Pool[0][1]
				if seen[skin] || !slices.Contains(rates, [2]uint32{skin, group.Weight}) {
					t.Fatalf("%d: wrong weight or duplicate skin %d", id, skin)
				}
				seen[skin] = true
				entries++
			}
			if err := tx.AddItem(pack.SkinBox, 1); err != nil {
				return err
			}
			drops, err := tx.useItem(pack.SkinBox, 1, nil)
			if err != nil || len(drops) < 6 {
				t.Fatalf("%d: open %d got %v, %v", id, pack.SkinBox, drops, err)
			}
		}
		return nil
	})
	must(t, err)
	if boxes != 42 || entries != 329 || msItem(t, g, p.ID, 20001) < 42*20 {
		t.Fatalf("boxes=%d entries=%d", boxes, entries)
	}
	for _, id := range []uint32{81240, 81241} {
		if msItem(t, g, p.ID, id) != 0 {
			t.Fatalf("box %d was not spent", id)
		}
	}
}

// Keep a real price and real extras while making every draw hit this skin.
func forceSkinOutcome(t *testing.T, pool, skin uint32) {
	t.Helper()
	original := dropPacks[pool]
	t.Cleanup(func() { dropPacks[pool] = original })
	for _, group := range original.Groups {
		if group.Pool[0][1] == skin {
			group.Weight = 10000
			dropPacks[pool] = dropPack{SkinBox: original.SkinBox, Groups: []packGroup{group}}
			return
		}
	}
	t.Fatalf("missing skin %d in pool %d", skin, pool)
}

func TestCNDropPackTrialBatchAndReopen(t *testing.T) {
	must(t, LoadGameData())
	path := filepath.Join(t.TempDir(), "boxes.db")
	store, err := db.Open(path)
	must(t, err)
	g := &Game{DB: store}
	t.Cleanup(func() { must(t, g.DB.Close()) })
	p, err := g.DB.CreateCommander(t.Context(), db.CreateCommanderParams{
		AccountID: 1, Name: "Boxes", StarterShip: 101171, RegisteredAt: time.Now().Unix(),
	})
	must(t, err)
	const box, skin = 81203, 204011
	forceSkinOutcome(t, 86203, skin)
	_, _, err = g.commit(t.Context(), p.ID, func(tx *Tx) error {
		if err := tx.AddTimedSkin(skin, 3600, time.Now()); err != nil {
			return err
		}
		return tx.AddItem(box, 3)
	})
	must(t, err)
	open := func(n uint32) ([]*protobuf.DROPINFO, error) {
		var drops []*protobuf.DROPINFO
		_, _, err := g.commit(t.Context(), p.ID, func(tx *Tx) error {
			var useErr error
			drops, useErr = tx.useItem(box, n, nil)
			return useErr
		})
		return drops, err
	}
	paid := resourceAmount(t, g, p.ID, ResourceGem)
	free := resourceAmount(t, g, p.ID, ResourceFreeGem)
	cubes := msItem(t, g, p.ID, ItemWisdomCube)
	for _, n := range []uint32{0, 4, ^uint32(0)} {
		if drops, err := open(n); !refused(err) || len(drops) != 0 {
			t.Fatalf("count %d: %v, %v", n, drops, err)
		}
	}
	manualSQL(t, g, "CREATE TRIGGER fail_box BEFORE INSERT ON commander_items WHEN NEW.item_id=15003 BEGIN SELECT RAISE(ABORT,'box rollback'); END")
	drops, err := open(2)
	manualSQL(t, g, "DROP TRIGGER fail_box")
	if err == nil || !strings.Contains(err.Error(), "box rollback") || len(drops) != 0 ||
		msItem(t, g, p.ID, box) != 3 || spOwned(t, g, p.ID)[skin] == 0 || msItem(t, g, p.ID, ItemWisdomCube) != cubes ||
		resourceAmount(t, g, p.ID, ResourceGem) != paid || resourceAmount(t, g, p.ID, ResourceFreeGem) != free {
		t.Fatalf("partial award after failed grant: %v %v", drops, err)
	}
	drops, err = open(2)
	must(t, err)
	if len(drops) != 8 || !proto.Equal(drops[0], dropInfo(dropTypeSkin, skin, 1)) ||
		!proto.Equal(drops[1], dropInfo(dropTypeResource, ResourceFreeGem, 780)) {
		t.Fatalf("first skin and same-batch duplicate: %v", drops)
	}
	must(t, g.DB.Close())
	reopened, err := db.Open(path)
	must(t, err)
	g.DB = reopened
	if end, ok := spOwned(t, g, p.ID)[skin]; !ok || end != 0 || msItem(t, g, p.ID, box) != 1 {
		t.Fatal("permanent upgrade or inventory lost across reopen")
	}
	client := &connection.Client{CommanderID: p.ID}
	req := &protobuf.CS_15002{Id: proto.Uint32(box), Count: proto.Uint32(1)}
	must(t, g.handleUseItem(client, req))
	must(t, g.handleUseItem(client, req)) // already consumed
	if msItem(t, g, p.ID, box) != 0 || msItem(t, g, p.ID, ItemWisdomCube) != cubes+60 ||
		resourceAmount(t, g, p.ID, ResourceGem) != paid+3*2024 || resourceAmount(t, g, p.ID, ResourceFreeGem) != free+2*780 {
		t.Fatal("wrong currency, fixed extras or replay after reopening")
	}
}

func TestCNDropPackVariantAndBadData(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	const box, pool = 81237, 86229
	forceSkinOutcome(t, pool, 102361)
	_, _, err := g.commit(t.Context(), p.ID, func(tx *Tx) error {
		if err := tx.AddSkin(102362); err != nil {
			return err
		}
		return tx.AddItem(box, 1)
	})
	must(t, err)
	open := func() ([]*protobuf.DROPINFO, error) {
		var drops []*protobuf.DROPINFO
		_, _, err := g.commit(t.Context(), p.ID, func(tx *Tx) error {
			var useErr error
			drops, useErr = tx.useItem(box, 1, nil)
			return useErr
		})
		return drops, err
	}
	pack := dropPacks[pool]
	for _, bad := range []dropPack{
		{SkinBox: box + 1, Groups: pack.Groups},
		{SkinBox: box, Groups: []packGroup{{9999, pack.Groups[0].Pool}}},
		{SkinBox: box, Groups: []packGroup{{10000, [][]uint32{{dropTypeSkin, 0, 1}}}}},
	} {
		dropPacks[pool] = bad
		if drops, err := open(); !errors.Is(err, errRefused) || len(drops) != 0 || msItem(t, g, p.ID, box) != 1 {
			t.Fatalf("bad pool %v accepted: %v %v", bad, drops, err)
		}
	}
	dropPacks[pool] = pack
	before := resourceAmount(t, g, p.ID, ResourceFreeGem)
	drops, err := open()
	must(t, err)
	if len(drops) != 6 || !proto.Equal(drops[0], dropInfo(dropTypeResource, ResourceFreeGem, 2026+1100)) ||
		resourceAmount(t, g, p.ID, ResourceFreeGem) != before+2026+1100 || len(spOwned(t, g, p.ID)) != 1 {
		t.Fatalf("change-skin group compensation: %v", drops)
	}
}

func TestCNDropPackUnownedSkinBoxes(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	boxes := map[uint32]uint32{81212: 680, 81215: 680, 81219: 680, 81229: 1080, 81234: 680, 81420: 1080}
	before := resourceAmount(t, g, p.ID, ResourceFreeGem)
	_, _, err := g.commit(t.Context(), p.ID, func(tx *Tx) error {
		for id, gems := range boxes {
			use := itemUses[id]
			if use.usage != usageRandomSkin || use.skin.gems != gems || len(use.skin.skins) == 0 {
				t.Fatalf("unexpected box %d", id)
			}
			for _, skin := range use.skin.skins {
				if err := tx.AddSkin(skin); err != nil {
					return err
				}
			}
			if err := tx.AddItem(id, 1); err != nil {
				return err
			}
			drops, err := tx.useItem(id, 1, nil)
			if err != nil || len(drops) != 4 || !proto.Equal(drops[0], dropInfo(dropTypeResource, ResourceFreeGem, gems)) {
				t.Fatalf("all owned %d: %v %v", id, drops, err)
			}
		}
		return nil
	})
	must(t, err)
	if resourceAmount(t, g, p.ID, ResourceFreeGem) != before+4*680+2*1080 {
		t.Fatal("wrong all-owned payout")
	}
}

func TestCNGuildSupplyDraw(t *testing.T) {
	fullManualFixture(t)
	pack, ok := guildSupplyPacks[53000]
	if !ok || guildSupplyDrop != 53000 || guildSupplyMax != 3 || guildSupplyDuration != 14*86400 {
		t.Fatalf("unexpected supply config: %v, %d, %d, %d", ok, guildSupplyDrop, guildSupplyMax, guildSupplyDuration)
	}
	if _, present := dropPacks[53000]; present {
		t.Fatal("guild supplies leaked into ordinary item pools")
	}
	for _, kind := range []uint32{dropTypeItem, dropTypeVItem} {
		for _, drop := range resolveContent(nil, kind, 53000, 2) {
			if drop.GetType() == dropTypeResource || drop.GetId() == 17990 {
				t.Fatalf("equipment placeholder produced a guild drop: %v", drop)
			}
		}
	}

	// Test every subset at the last hit and first miss of each interval.
	// The two coin draws must be independent even though their IDs match.
	rates := [...]uint32{4000, 1000, 500, 20, 10}
	for mask := 0; mask < 1<<len(rates); mask++ {
		calls := 0
		drops := pack.draw(3, func(limit uint32) uint32 {
			if limit != 10000 {
				t.Fatalf("wrong roll bound %d", limit)
			}
			i := calls % len(rates)
			calls++
			if mask&(1<<i) != 0 {
				return rates[i] - 1
			}
			return rates[i]
		})
		if calls != 15 {
			t.Fatalf("mask %d: got %d rolls", mask, calls)
		}
		want := map[uint32]uint32{8: 90}
		for i, id := range []uint32{8, 8, 9, 14, 17990} {
			if mask&(1<<i) != 0 {
				want[id] += []uint32{30, 30, 30, 3, 3}[i]
			}
		}
		for _, drop := range drops {
			kind := uint32(dropTypeResource)
			if drop.GetId() == 17990 {
				kind = dropTypeItem
			}
			if drop.GetType() != kind || drop.GetNumber() == 0 || drop.GetNumber() != want[drop.GetId()] {
				t.Fatalf("mask %d: unexpected or unmerged reward %v", mask, drop)
			}
			delete(want, drop.GetId())
		}
		if len(want) != 0 {
			t.Fatalf("mask %d: missing %v", mask, want)
		}
	}

	invalid := func(limit uint32) uint32 {
		t.Fatal("invalid supply table reached RNG")
		return 0
	}
	if pack.draw(0, invalid) != nil || pack.draw(4, invalid) != nil {
		t.Fatal("out-of-range days")
	}
	for _, bad := range []guildSupplyBonus{
		{0, []uint32{2, 17990, 1}}, {10001, []uint32{2, 17990, 1}},
		{10, []uint32{2, 17990}}, {10, []uint32{2, 17990, 0}},
		{10, []uint32{1, 4, 1}}, {10, []uint32{2, 53000, 1}},
		{10, []uint32{2, 17990, math.MaxUint32}},
	} {
		broken := pack
		broken.Bonuses = slices.Clone(pack.Bonuses)
		broken.Bonuses[4] = bad
		if broken.draw(3, invalid) != nil {
			t.Fatalf("accepted invalid bonus %+v", bad)
		}
	}
}

func guildSupplyReply(t *testing.T, g *Game, id uint32) *protobuf.SC_62010 {
	t.Helper()
	client := &connection.Client{CommanderID: id}
	must(t, g.handleGuildSupplyAward(client, &protobuf.CS_62009{}))
	reader := bytes.NewReader(reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes())
	for reader.Len() > 0 {
		frame, err := protocol.ReadFrame(reader)
		must(t, err)
		if protocol.ParseHeader(frame).ID == 62010 {
			reply := new(protobuf.SC_62010)
			must(t, proto.Unmarshal(frame[protocol.HeaderSize:], reply))
			return reply
		}
	}
	t.Fatal("missing SC_62010")
	return nil
}

func TestCNGuildSupplyClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, p, _ := fullManualFixture(t)
		ctx := t.Context()
		time.Sleep(time.Until(time.Date(2026, 12, 10, 12, 0, 0, 0, gamedata.Zone())))
		now := serverNow()
		guild, err := g.DB.CreateGuild(ctx, db.CreateGuildParams{Name: "Supply", Policy: 1, Faction: 1, Manifesto: "x", CreatedAt: 1})
		must(t, err)
		must(t, g.DB.CreateGuildUser(ctx, p.ID))
		finish := uint32(now.Add(24 * time.Hour).Unix())
		manualSQL(t, g, "INSERT INTO guild_logistics(guild_id, benefit_finish_time) VALUES (?, ?)", guild, finish)
		// Track old balances, bought gems and the colliding item ID.
		must(t, g.DB.AddResource(ctx, db.AddResourceParams{CommanderID: p.ID, ResourceID: 8, Amount: 17}))
		must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: p.ID, ItemID: 17990, Count: 2}))
		balances := func() [6]uint32 {
			return [6]uint32{
				resourceAmount(t, g, p.ID, 8), resourceAmount(t, g, p.ID, 9),
				resourceAmount(t, g, p.ID, 14), msItem(t, g, p.ID, 17990),
				resourceAmount(t, g, p.ID, 4), msItem(t, g, p.ID, 53000),
			}
		}
		benefit := func() uint32 {
			user, err := g.DB.GetGuildUser(ctx, p.ID)
			must(t, err)
			return user.BenefitTime
		}
		refuse := func() {
			t.Helper()
			before, day := balances(), benefit()
			reply := guildSupplyReply(t, g, p.ID)
			if reply.GetResult() == 0 || len(reply.GetDropList()) != 0 || benefit() != day || balances() != before {
				t.Fatalf("refusal changed state: %v", reply)
			}
		}
		refuse() // outside the guild
		must(t, g.DB.AddGuildMember(ctx, db.AddGuildMemberParams{CommanderID: p.ID, GuildID: guild, Duty: guildDutyOrdinary, JoinTime: uint32(now.Unix())}))
		refuse() // joined today
		manualSQL(t, g, "UPDATE guild_members SET duty=?, join_time=1 WHERE commander_id=?", guildDutyRecruit, p.ID)
		refuse()
		manualSQL(t, g, "UPDATE guild_members SET duty=? WHERE commander_id=?", guildDutyOrdinary, p.ID)

		const id = 53000
		original, present := guildSupplyPacks[id]
		if !present || len(original.Bonuses) != 5 {
			t.Fatal("missing CN guild table")
		}
		t.Cleanup(func() {
			guildSupplyPacks[id] = original
			delete(dropPacks, id)
		})
		delete(guildSupplyPacks, id)
		refuse()
		dropPacks[id] = dropPack{Fixed: [][]uint32{{dropTypeItem, ItemWisdomCube, 1}}}
		refuse() // same-numbered ordinary packs cannot replace a missing CN supply
		guildSupplyPacks[id] = guildSupplyPack{Coins: 30, Bonuses: original.Bonuses[:4]}
		refuse()

		// Exercise all writes deterministically, including the rare bag item.
		all := original
		all.Bonuses = slices.Clone(original.Bonuses)
		for i := range all.Bonuses {
			all.Bonuses[i].Chance = 10000
		}
		guildSupplyPacks[id] = all
		before := balances()
		manualSQL(t, g, "UPDATE commander_resources SET amount=? WHERE commander_id=? AND resource_id=8", uint32(math.MaxUint32), p.ID)
		refuse()
		manualSQL(t, g, "UPDATE commander_resources SET amount=? WHERE commander_id=? AND resource_id=8", before[0], p.ID)
		manualSQL(t, g, "UPDATE commander_items SET count=? WHERE commander_id=? AND item_id=17990", uint32(math.MaxUint32), p.ID)
		refuse()
		manualSQL(t, g, "UPDATE commander_items SET count=? WHERE commander_id=? AND item_id=17990", before[3], p.ID)
		manualSQL(t, g, "CREATE TRIGGER fail_supply BEFORE UPDATE OF benefit_time ON guild_users BEGIN SELECT RAISE(ABORT,'supply rollback'); END")
		err = g.handleGuildSupplyAward(&connection.Client{CommanderID: p.ID}, &protobuf.CS_62009{})
		manualSQL(t, g, "DROP TRIGGER fail_supply")
		if err == nil || !strings.Contains(err.Error(), "supply rollback") || benefit() != 0 || balances() != before {
			t.Fatalf("failed supply claim leaked: %v", err)
		}
		reply := guildSupplyReply(t, g, p.ID)
		want := []*protobuf.DROPINFO{dropInfo(1, 8, 150), dropInfo(1, 9, 30), dropInfo(1, 14, 3), dropInfo(2, 17990, 3)}
		if reply.GetResult() != 0 || !slices.EqualFunc(reply.GetDropList(), want, func(a, b *protobuf.DROPINFO) bool { return proto.Equal(a, b) }) {
			t.Fatalf("wrong three-day reply %v", reply)
		}
		if benefit() != uint32(startOfDay(now).Unix()) || balances() != [6]uint32{before[0] + 150, before[1] + 30, before[2] + 3, before[3] + 3, before[4], before[5]} {
			t.Fatalf("retry credited %v from %v at %d", balances(), before, benefit())
		}
		refuse()

		// Claim the last day after expiry with the real rates. The reply
		// and the balances must reflect exactly the same random outcomes.
		guildSupplyPacks[id] = original
		time.Sleep(48 * time.Hour)
		expected := balances()
		reply = guildSupplyReply(t, g, p.ID)
		if reply.GetResult() != 0 || benefit() != finish {
			t.Fatalf("expired supply: %v at %d", reply, benefit())
		}
		for _, drop := range reply.GetDropList() {
			i, ok := map[uint32]int{8: 0, 9: 1, 14: 2, 17990: 3}[drop.GetId()]
			if !ok {
				t.Fatalf("unexpected drop %v", drop)
			}
			expected[i] += drop.GetNumber()
		}
		if expected[0] < before[0]+180 || expected[0] > before[0]+200 || balances() != expected {
			t.Fatalf("last day mismatch %v, got %v, want %v", reply, balances(), expected)
		}
		refuse()
	})
}

// Independent expectations for the CN compatibility table, including both T4 IDs.
var mysteryItems = map[uint32][]uint32{
	54031: {30011, 30021, 30031, 30041},
	54032: {30012, 30022, 30032, 30042},
	54033: {30013, 30023, 30033, 30043},
	54034: {30014, 30024, 30034, 30044},
	54035: {30015, 30025, 30035, 30045},
	54039: {30014, 30024, 30034, 30044},
	54049: {18001, 18011, 18021, 18031},
	54050: {18002, 18012, 18022, 18032},
	54051: {18003, 18013, 18023, 18033},
}

func mysteryInventory(t *testing.T, g *Game, commander, pack uint32) uint32 {
	t.Helper()
	var total uint32
	for _, item := range mysteryItems[pack] {
		total += msItem(t, g, commander, item)
	}
	return total
}

func checkMysteryDraw(t *testing.T, drops []*protobuf.DROPINFO, pack, want uint32) {
	t.Helper()
	var total uint32
	for _, drop := range drops {
		if drop.GetType() != dropTypeItem || !slices.Contains(mysteryItems[pack], drop.GetId()) || drop.GetNumber() == 0 {
			t.Fatalf("unexpected drop for %d: %v", pack, drop)
		}
		total += drop.GetNumber()
	}
	if total != want {
		t.Fatalf("pack %d: got %v, want %d units", pack, drops, want)
	}
}

func hideMysteryPacks(t *testing.T, ids ...uint32) func() {
	t.Helper()
	saved := map[uint32]dropPack{}
	restore := func() {
		for id, pack := range saved {
			dropPacks[id] = pack
		}
	}
	t.Cleanup(restore)
	for _, id := range ids {
		pack, ok := dropPacks[id]
		if !ok {
			t.Fatalf("missing original pack %d", id)
		}
		saved[id] = pack
		delete(dropPacks, id)
	}
	return restore
}

func TestCNMysteryPools(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	for id, want := range mysteryItems {
		pack := dropPacks[id]
		if !pack.validMysteryPool() || pack.Groups[0].Weight != 100 {
			t.Fatalf("pool %d: %+v", id, pack)
		}
		for i, item := range want {
			if !slices.Equal(pack.Groups[0].Pool[i], []uint32{dropTypeItem, item, 1}) {
				t.Fatalf("pool %d, slot %d: %+v", id, i, pack)
			}
		}
		for _, kind := range []uint32{dropTypeItem, dropTypeVItem} {
			checkMysteryDraw(t, resolveContent(nil, kind, id, 17), id, 17)
		}
	}
	_, _, err := g.commit(t.Context(), p.ID, func(tx *Tx) error {
		if err := tx.AddItem(40009, 2); err != nil {
			return err
		}
		drops, err := tx.useItem(40009, 2, nil)
		if err != nil {
			return err
		}
		for _, drop := range drops {
			if drop.GetId() == 54033 {
				t.Fatal("unresolved tech box in gift reply")
			}
		}
		return nil
	})
	must(t, err)
	if mysteryInventory(t, g, p.ID, 54033) != 4 || msItem(t, g, p.ID, 40009) != 0 {
		t.Fatal("gift pack did not spend two and grant four T3 boxes")
	}
}

func TestCNMysteryCommissions(t *testing.T) {
	fullManualFixture(t)
	for _, test := range []struct {
		id, pool, regular, great uint32
	}{
		{20110, 54050, 2, 2}, {20113, 54034, 1, 1},
		{30106, 54049, 0, 1}, {10305, 54033, 0, 1}, {10105, 54032, 0, 1},
	} {
		for great, want := range map[bool]uint32{false: test.regular, true: test.great} {
			var items []*protobuf.DROPINFO
			for _, drop := range commissionRewards[test.id].roll(great) {
				if drop.GetType() == dropTypeItem {
					items = append(items, drop)
				}
			}
			checkMysteryDraw(t, items, test.pool, want)
		}
	}
}

func TestCNMysteryActivityRollback(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	must(t, g.DB.SetCommanderExp(t.Context(), db.SetCommanderExpParams{Level: 5, ID: p.ID}))
	client := &connection.Client{CommanderID: p.ID}
	claim := func() error {
		return g.activityAwardOperation(client, activityConfigs[4], awardReq(4, 1, 5))
	}
	cubes := msItem(t, g, p.ID, 15003)
	restore := hideMysteryPacks(t, 54032)
	must(t, claim())
	// A bad outcome must always reject the whole claim, even if not drawn.
	dropPacks[54032] = dropPack{Groups: []packGroup{{Weight: 100, Pool: [][]uint32{
		{2, 30012, 1}, {2, 30022, 1}, {2, 30032, 1}, {2, 30042, 0},
	}}}}
	must(t, claim())
	restore()
	manualSQL(t, g, "CREATE TRIGGER fail_mystery BEFORE INSERT ON commander_items WHEN NEW.item_id IN (30012,30022,30032,30042) BEGIN SELECT RAISE(ABORT,'mystery rollback'); END")
	err := claim()
	manualSQL(t, g, "DROP TRIGGER fail_mystery")
	if err == nil || !strings.Contains(err.Error(), "mystery rollback") || len(state(t, g, p.ID, 4).Data1List) != 0 ||
		msItem(t, g, p.ID, 15003) != cubes || mysteryInventory(t, g, p.ID, 54032) != 0 {
		t.Fatalf("failed level claim committed: %v", err)
	}
	must(t, claim())
	must(t, claim())
	if msItem(t, g, p.ID, 15003) != cubes+2 || mysteryInventory(t, g, p.ID, 54032) != 2 ||
		msItem(t, g, p.ID, 54032) != 0 || !slices.Equal(state(t, g, p.ID, 4).Data1List, db.IDList{5}) {
		t.Fatal("level claim retry or replay")
	}
}
