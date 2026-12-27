package game

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 139: the anniversary look back (summary.go), CS_26021 and the
// SC_26022 it answers with (commanderSummary), which no test reached before.
// No change to the game code. The reply can't be read from a client, so the
// fields are checked on commanderSummary and the handler only for not
// failing. Activity 117 is the type 38 one in the data, closed now.

const sm139Act = 117

func sm139Summary(t *testing.T, g *Game, id uint32, now time.Time) *protobuf.SC_26022 {
	t.Helper()
	reply, err := commanderSummary(context.Background(), g.DB.Queries, id, now)
	must(t, err)
	return reply
}

func sm139Ship(t *testing.T, g *Game, id, level, intimacy, propose uint32, name string) db.Ship {
	t.Helper()
	ship, err := g.DB.CreateShip(context.Background(), db.CreateShipParams{
		CommanderID: id, TemplateID: 101171, Level: level, Energy: 150, Intimacy: intimacy, MaxLevel: 125, CreatedAt: 1,
	})
	must(t, err)
	manualSQL(t, g, "UPDATE ships SET propose = ?, name = ? WHERE id = ?", propose, name, ship.ID)
	return ship
}

// sm139Last3 are the last three of ids (sorted) below below.
func sm139Last3(t *testing.T, what string, ids []uint32, below uint32) (uint32, uint32, uint32) {
	t.Helper()
	var under []uint32
	for _, id := range ids {
		if id < below {
			under = append(under, id)
		}
	}
	if len(under) < 3 {
		t.Fatalf("%s: %d below %d", what, len(under), below)
	}
	n := len(under)
	return under[n-3], under[n-2], under[n-1]
}

func TestSM139Summary(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	now := time.Now()
	ctx := context.Background()
	registered := uint32(player.RegisteredAt)
	empty := &protobuf.SC_26022{
		Result: result(nil), RegisterDate: proto.Uint32(registered), GuildName: proto.String(""), ChapterId: proto.Uint32(0),
		MarryNumber: proto.Uint32(0), MedalNumber: proto.Uint32(0), FurnitureNumber: proto.Uint32(0), FurnitureWorth: proto.Uint32(0),
		CharacterId: proto.Uint32(0), FirstLadyId: proto.Uint32(0), FirstLadyName: proto.String(""), FirstLadyTime: proto.Uint32(0),
		FirstOnline: proto.Uint32(registered), WorldMaxTask: proto.Uint32(0), CollectNum: proto.Uint32(0), Combat: proto.Uint32(0),
		ShipNumTotal: proto.Uint32(0), ShipNum_120: proto.Uint32(0), ShipNum_125: proto.Uint32(0), Love200Num: proto.Uint32(0),
		SkinNum: proto.Uint32(0), SkinShipNum: proto.Uint32(0),
	}
	// a new commander: nothing but the register date
	if got := sm139Summary(t, g, id, now); !proto.Equal(got, empty) {
		t.Fatalf("empty: %v", got)
	}

	// chapters: the last scenario one cleared; not one at 50, not another
	// kind's, not one with no template
	var scenario, other []uint32
	for _, c := range slices.Sorted(maps.Keys(chapterTemplates)) {
		if tpl := chapterTemplates[c]; tpl != nil {
			if mapChapters[tpl.mapID].kind == mapTypeScenario {
				scenario = append(scenario, c)
			} else {
				other = append(other, c)
			}
		}
	}
	if len(other) == 0 || chapterTemplates[999999] != nil {
		t.Fatalf("chapters: %d others, 999999 %v", len(other), chapterTemplates[999999])
	}
	otherChapter := other[len(other)-1]
	ca, cb, cc := sm139Last3(t, "scenario chapters", scenario, otherChapter)
	for _, r := range [][2]uint32{{ca, 100}, {cb, 100}, {cc, 50}, {otherChapter, 100}, {999999, 100}} {
		manualSQL(t, g, "INSERT INTO chapter_progress(commander_id, chapter_id, progress) VALUES(?, ?, ?)", id, r[0], r[1])
	}

	// ships: 119 / 120 / 125 / 1, affinity 199.99 / 200; two oathed, the
	// first the earlier one
	s1 := sm139Ship(t, g, id, 119, 19999, 0, "")
	s2 := sm139Ship(t, g, id, 120, 20000, 2000, "Other")
	s3 := sm139Ship(t, g, id, 125, 10000, 1000, "Bride")
	s4 := sm139Ship(t, g, id, 1, 0, 0, "")
	power := 0.0
	for _, s := range []db.Ship{s1, s2, s3, s4} {
		power += shipCombatPower(db.GuildOperationShip{TemplateID: s.TemplateID, Level: s.Level})
	}
	if power <= 0 {
		t.Fatalf("power %v", power)
	}

	// the secretary at position 0, whatever the order they were stored in
	manualSQL(t, g, "INSERT INTO commander_secretaries(commander_id, position, ship_id, phantom_id) VALUES(?, 1, 999999, 0)", id)
	manualSQL(t, g, "INSERT INTO commander_secretaries(commander_id, position, ship_id, phantom_id) VALUES(?, 0, ?, 0)", id, s2.ID)

	// the guild, two medals
	manualSQL(t, g, "INSERT INTO guilds(name, policy, faction, created_at) VALUES('SM139', 1, 1, 1)")
	manualSQL(t, g, "INSERT INTO guild_members(commander_id, guild_id, duty, join_time) VALUES(?, (SELECT id FROM guilds WHERE name = 'SM139'), 1, 1)", id)
	manualSQL(t, g, "INSERT INTO commander_trophy_claims(commander_id, trophy_id, claimed_at) VALUES(?, 1, 1), (?, 2, 1)", id, id)

	// furniture: two priced ones and one the shop doesn't have
	var priced []uint32
	shopIDs := slices.Sorted(maps.Keys(furnitureShop))
	for _, f := range shopIDs {
		if furnitureShop[f].DormIconPrice > 0 {
			priced = append(priced, f)
		}
	}
	if len(priced) < 2 {
		t.Fatalf("priced furniture %v", priced)
	}
	unsold := shopIDs[len(shopIDs)-1] + 1
	for _, r := range [][2]uint32{{priced[0], 3}, {priced[1], 2}, {unsold, 4}} {
		manualSQL(t, g, "INSERT INTO commander_furniture(commander_id, furniture_id, count) VALUES(?, ?, ?)", id, r[0], r[1])
	}
	worth := 3*furnitureShop[priced[0]].DormIconPrice + 2*furnitureShop[priced[1]].DormIconPrice

	// world tasks: the last main one submitted; not one accepted only, not
	// a submitted side one
	var mains, sides []uint32
	for _, w := range slices.Sorted(maps.Keys(worldTasks)) {
		if worldTasks[w].Type == worldTaskTypeMain {
			mains = append(mains, w)
		} else {
			sides = append(sides, w)
		}
	}
	if len(sides) == 0 {
		t.Fatal("no side world task")
	}
	side := sides[len(sides)-1]
	wa, wb, wc := sm139Last3(t, "main world tasks", mains, side)
	raw, err := json.Marshal(worldState{Tasks: []worldTask{
		{ID: wa, SubmitTime: 1}, {ID: wb, SubmitTime: 1}, {ID: wc, AcceptTime: 1}, {ID: side, SubmitTime: 1},
	}})
	must(t, err)
	must(t, g.DB.SaveWorldState(ctx, db.SaveWorldStateParams{CommanderID: id, State: raw}))

	// archive groups: two the collection rate counts, one it doesn't
	var ranked []uint32
	for _, r := range slices.Sorted(maps.Keys(rankedGroups)) {
		if rankedGroups[r] {
			ranked = append(ranked, r)
		}
	}
	if len(ranked) < 2 || rankedGroups[999999] {
		t.Fatalf("ranked groups %d", len(ranked))
	}
	manualSQL(t, g, "DELETE FROM commander_ship_groups WHERE commander_id = ?", id)
	for _, r := range []uint32{ranked[0], ranked[1], 999999} {
		manualSQL(t, g, "INSERT INTO commander_ship_groups(commander_id, group_id, intimacy_max, lv_max) VALUES(?, ?, 0, 0)", id, r)
	}

	// skins: two of one ship, one of another; a timed one and an expired
	// one don't count
	byGroup := map[uint32][]uint32{}
	for _, s := range slices.Sorted(maps.Keys(shipSkins)) {
		if group := shipSkins[s].group; group != 0 {
			byGroup[group] = append(byGroup[group], s)
		}
	}
	var pair, single, timed, expired uint32
	for _, group := range slices.Sorted(maps.Keys(byGroup)) {
		switch {
		case pair == 0 && len(byGroup[group]) >= 2:
			pair = group
		case single == 0:
			single = group
		case timed == 0:
			timed = group
		case expired == 0:
			expired = group
		}
	}
	if pair == 0 || single == 0 || timed == 0 || expired == 0 {
		t.Fatalf("skin groups %d %d %d %d", pair, single, timed, expired)
	}
	for _, r := range [][2]int64{
		{int64(byGroup[pair][0]), 0}, {int64(byGroup[pair][1]), 0}, {int64(byGroup[single][0]), 0},
		{int64(byGroup[timed][0]), now.Unix() + 3600}, {int64(byGroup[expired][0]), now.Unix() - 10},
	} {
		manualSQL(t, g, "INSERT INTO commander_skins(commander_id, skin_id, end_time) VALUES(?, ?, ?)", id, r[0], r[1])
	}

	want := proto.Clone(empty).(*protobuf.SC_26022)
	want.GuildName = proto.String("SM139")
	want.ChapterId = proto.Uint32(cb)
	want.MarryNumber = proto.Uint32(2)
	want.FirstLadyId = proto.Uint32(101171)
	want.FirstLadyName = proto.String("Bride")
	want.FirstLadyTime = proto.Uint32(1000)
	want.MedalNumber = proto.Uint32(2)
	want.FurnitureNumber = proto.Uint32(9)
	want.FurnitureWorth = proto.Uint32(worth)
	want.CharacterId = proto.Uint32(s2.TemplateID)
	want.WorldMaxTask = proto.Uint32(wb)
	want.CollectNum = proto.Uint32(2)
	want.Combat = proto.Uint32(uint32(power))
	want.ShipNumTotal = proto.Uint32(4)
	want.ShipNum_120 = proto.Uint32(2)
	want.ShipNum_125 = proto.Uint32(1)
	want.Love200Num = proto.Uint32(1)
	want.SkinNum = proto.Uint32(3)
	want.SkinShipNum = proto.Uint32(2)
	if got := sm139Summary(t, g, id, now); !proto.Equal(got, want) {
		t.Fatalf("summary:\n got %v\nwant %v", got, want)
	}

	// the secretary's ship gone: no character
	manualSQL(t, g, "UPDATE commander_secretaries SET ship_id = 999998 WHERE commander_id = ? AND position = 0", id)
	if got := sm139Summary(t, g, id, now); got.GetCharacterId() != 0 {
		t.Fatalf("no secretary ship: %v", got.GetCharacterId())
	}
}

func TestSM139Handler(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	if activityConfigs[sm139Act].Type != activityTypeSummary {
		t.Fatalf("%d is type %d", sm139Act, activityConfigs[sm139Act].Type)
	}
	if _, open := openActivity(sm139Act, time.Now()); open {
		t.Fatalf("%d is open", sm139Act)
	}
	req := func(act uint32) *protobuf.CS_26021 { return &protobuf.CS_26021{ActId: proto.Uint32(act)} }
	// closed, unknown: refused without failing
	must(t, g.handleGetSummaryInfo(c, req(sm139Act)))
	must(t, g.handleGetSummaryInfo(c, req(999999)))
	// open: answered
	openForTest(t, sm139Act)
	must(t, g.handleGetSummaryInfo(c, req(sm139Act)))
}
