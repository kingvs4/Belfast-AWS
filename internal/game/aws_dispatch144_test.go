package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 144: five activity types reached only through their inner functions
// so far (castleApply, strongholdOperate, loveLetterApply, townApply,
// town2Apply), never through CS_11202 (handleActivityOperation) and their
// xxxOperation (0% in the coverage of 2026-12-13, tmp\cov144_func.txt). No
// change to the game code. For each: closed, nothing changes; open, a refused
// request changes nothing and the handler doesn't fail; a good one is
// committed. SC_11203 can't be read: the state is read back.

// dp144Switch opens (with window) or closes activity id until the test ends.
func dp144Switch(t *testing.T, id uint32, window gamedata.Window) func(open bool) {
	t.Helper()
	original, ok := activityConfigs[id]
	if !ok {
		t.Fatalf("activity %d is not in the table", id)
	}
	t.Cleanup(func() { activityConfigs[id] = original })
	return func(open bool) {
		config := original
		config.Time = gamedata.Window{}
		if open {
			config.Time = window
		}
		activityConfigs[id] = config
		if _, got := openActivity(id, time.Now()); got != open {
			t.Fatalf("activity %d: open %v, want %v", id, got, open)
		}
	}
}

func dp144Op(t *testing.T, g *Game, c *connection.Client, act, cmd, arg1, arg2 uint32) {
	t.Helper()
	must(t, g.handleActivityOperation(c, ops(act, cmd, arg1, arg2)))
}

var dp144Always = gamedata.Window{Always: true}

func TestDP144Castle(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	if activityConfigs[castleAct].Type != activityTypeCastle {
		t.Fatalf("%d is type %d", castleAct, activityConfigs[castleAct].Type)
	}
	was := castleRoll
	castleRoll = func() uint32 { t.Fatal("rolled"); return 0 }
	t.Cleanup(func() { castleRoll = was })
	dice := func() uint32 {
		t.Helper()
		n, _, err := castleDiceHeld(ctx, g.DB.Queries, c.CommanderID, activityConfigs[castleAct])
		must(t, err)
		return n
	}
	switchTo := dp144Switch(t, castleAct, dp144Always)

	// closed: the first story isn't played
	switchTo(false)
	dp144Op(t, g, c, castleAct, 3, 4561, 0)
	switchTo(true)
	if got := dice(); got != 0 {
		t.Fatalf("closed: %d dice", got)
	}
	// refused: not a castle story, not the one to explore
	dp144Op(t, g, c, castleAct, 3, 4999, 0)
	dp144Op(t, g, c, castleAct, 2, 4566, 0)
	if got := dice(); got != 0 {
		t.Fatalf("refused: %d dice", got)
	}
	// the first story: its die, once
	dp144Op(t, g, c, castleAct, 3, 4561, 0)
	if got := dice(); got != 1 {
		t.Fatalf("first story: %d dice", got)
	}
	dp144Op(t, g, c, castleAct, 3, 4561, 0)
	if got := dice(); got != 1 {
		t.Fatalf("first story again: %d dice", got)
	}
	// the story to explore: stored
	dp144Op(t, g, c, castleAct, 2, 4564, 0)
	state, err := activityState(ctx, g.DB.Queries, c.CommanderID, activityConfigs[castleAct])
	must(t, err)
	if state.Data1 != 4564 {
		t.Fatalf("explored: data1 %d", state.Data1)
	}
}

func TestDP144Stronghold(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	if activityConfigs[strongholdAct].Type != activityTypeStronghold {
		t.Fatalf("%d is type %d", strongholdAct, activityConfigs[strongholdAct].Type)
	}
	var ids []uint32
	for id, row := range strongholdFurnitures {
		if row.Type == 1 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if len(ids) < 2 {
		t.Fatal("fewer than 2 furnitures of stronghold 1")
	}
	first, second := strongholdFurnitures[ids[0]], strongholdFurnitures[ids[1]]
	if _, ok := strongholdFurnitures[99999]; ok {
		t.Fatal("99999 is a furniture")
	}
	// what the first furniture takes, twice (the second time is refused for
	// being made, not for the materials), and what the second one takes
	_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
		for _, row := range []strongholdFurniture{first, first, second} {
			for _, m := range row.Material {
				if m[0] == strongholdRewardKind {
					if err := tx.addAtelierItem(m[1], m[2]); err != nil {
						return err
					}
				} else if err := tx.AddResource(strongholdDormCoins, m[2]); err != nil {
					return err
				}
			}
		}
		return nil
	})
	must(t, err)
	taken := func() uint32 {
		t.Helper()
		lists, err := activityKeyValues(ctx, g.DB.Queries, player.ID)
		must(t, err)
		for _, entry := range lists[strongholdAct][strongholdBagList] {
			if entry.GetKey() == 1 {
				return entry.GetValue()
			}
		}
		return 0
	}
	held := func() []uint32 {
		t.Helper()
		var out []uint32
		for _, m := range first.Material {
			if m[0] == strongholdRewardKind {
				out = append(out, atelierHeld(t, g, player.ID, m[1]))
			} else {
				out = append(out, resourceHeld(t, g, player.ID, strongholdDormCoins))
			}
		}
		return out
	}
	given := held()
	made := func() []uint32 { return state(t, g, player.ID, strongholdAct).Data1List }
	switchTo := dp144Switch(t, strongholdAct, dp144Always)

	// closed: nothing made, nothing taken
	switchTo(false)
	dp144Op(t, g, c, strongholdAct, 1, ids[0], 0)
	if got := made(); len(got) != 0 || !slices.Equal(held(), given) {
		t.Fatalf("closed: made %v, held %v of %v", got, held(), given)
	}
	switchTo(true)
	// refused: not a furniture, a reward at comfort 0
	dp144Op(t, g, c, strongholdAct, 1, 99999, 0)
	dp144Op(t, g, c, strongholdAct, 2, 1, 0)
	if got := made(); len(got) != 0 || !slices.Equal(held(), given) || taken() != 0 {
		t.Fatalf("refused: made %v, held %v of %v, taken %d", got, held(), given, taken())
	}
	// made: stored, its materials taken
	dp144Op(t, g, c, strongholdAct, 1, ids[0], 0)
	if got := made(); !slices.Equal(got, []uint32{ids[0]}) {
		t.Fatalf("made %v", got)
	}
	after := held()
	for i, m := range first.Material {
		if after[i] != given[i]-m[2] {
			t.Fatalf("material %v: %d held, want %d", m, after[i], given[i]-m[2])
		}
	}
	// once each
	dp144Op(t, g, c, strongholdAct, 1, ids[0], 0)
	if got := made(); !slices.Equal(got, []uint32{ids[0]}) || !slices.Equal(held(), after) {
		t.Fatalf("twice: made %v, held %v", got, held())
	}
	// below the first reward's comfort: refused
	rewards, ok := strongholdRewards(activityConfigs[strongholdAct])
	if !ok || len(rewards) == 0 || len(rewards[0]) == 0 {
		t.Fatal("no rewards of stronghold 1")
	}
	if strongholdComfort(made(), 1) >= rewards[0][0].Comfort {
		t.Fatalf("one furniture reaches %d", rewards[0][0].Comfort)
	}
	dp144Op(t, g, c, strongholdAct, 2, 1, 0)
	if got := taken(); got != 0 {
		t.Fatalf("below comfort: taken %d", got)
	}
	// the second furniture: the rewards its comfort reaches, once
	dp144Op(t, g, c, strongholdAct, 1, ids[1], 0)
	if got := made(); !slices.Equal(got, []uint32{ids[0], ids[1]}) {
		t.Fatalf("second: made %v", got)
	}
	comfort := strongholdComfort(made(), 1)
	var want uint32
	for _, reward := range rewards[0] {
		if reward.Comfort <= comfort {
			want++
		}
	}
	if want == 0 || want == uint32(len(rewards[0])) {
		t.Fatalf("comfort %d reaches %d of %d rewards", comfort, want, len(rewards[0]))
	}
	dp144Op(t, g, c, strongholdAct, 2, 1, 0)
	if got := taken(); got != want {
		t.Fatalf("claimed: taken %d, want %d", got, want)
	}
	dp144Op(t, g, c, strongholdAct, 2, 1, 0)
	if got := taken(); got != want {
		t.Fatalf("claimed again: taken %d, want %d", got, want)
	}
}

func TestDP144LoveLetter(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	if activityConfigs[llInvite].Type != activityTypeLoveLetterUp {
		t.Fatalf("%d is type %d", llInvite, activityConfigs[llInvite].Type)
	}
	now := time.Now()
	switchTo := dp144Switch(t, llInvite, gamedata.Window{Start: startOfDay(now).AddDate(0, 0, -2), End: now.AddDate(0, 0, 3)})
	defaultGroup, err := loveDefaultGroup(ctx, g.DB.Queries, player)
	must(t, err)
	group := llGroup(defaultGroup)
	if group == 0 || loverCharacters[999999999].ExpUp != 0 {
		t.Fatalf("group %d", group)
	}
	invited := func() (uint32, uint32) {
		t.Helper()
		st, err := loveInviteState(ctx, g.DB.Queries, player, activityConfigs[llInvite])
		must(t, err)
		return st.Data1, st.Data3
	}

	// closed: no change
	switchTo(false)
	dp144Op(t, g, c, llInvite, 1, group, 0)
	switchTo(true)
	if d1, d3 := invited(); d1 != defaultGroup || d3 != 0 {
		t.Fatalf("closed: data1 %d data3 %d", d1, d3)
	}
	// refused: an unknown group, another cmd
	dp144Op(t, g, c, llInvite, 1, 999999999, 0)
	dp144Op(t, g, c, llInvite, 2, group, 0)
	if d1, d3 := invited(); d1 != defaultGroup || d3 != 0 {
		t.Fatalf("refused: data1 %d data3 %d", d1, d3)
	}
	// a change: stored
	dp144Op(t, g, c, llInvite, 1, group, 0)
	if d1, d3 := invited(); d1 != group || d3 != 1 {
		t.Fatalf("changed: data1 %d data3 %d", d1, d3)
	}
}

func TestDP144Town(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	if activityConfigs[townActivity97].Type != activityTypeTown {
		t.Fatalf("%d is type %d", townActivity97, activityConfigs[townActivity97].Type)
	}
	llTaskActivity(t, townTasks97)
	switchTo := dp144Switch(t, townActivity97, dp144Always)
	town := func() townState {
		t.Helper()
		st, err := loadTown(ctx, g.DB.Queries, player.ID, activityConfigs[townActivity97], uint32(time.Now().Unix()))
		must(t, err)
		return st
	}

	// closed: the ranch isn't built
	switchTo(false)
	dp144Op(t, g, c, townActivity97, 2, 1, 0)
	switchTo(true)
	if st := town(); st.row.Data1 != 0 || st.places[2] != 0 {
		t.Fatalf("closed: exp %d places %v", st.row.Data1, st.places)
	}
	// refused: an unknown workplace, LV.2 without the gold, the town without the exp
	dp144Op(t, g, c, townActivity97, 2, 999, 0)
	dp144Op(t, g, c, townActivity97, 2, 2, 0)
	dp144Op(t, g, c, townActivity97, 1, 0, 0)
	if st := town(); st.row.Data1 != 0 || st.places[2] != 0 {
		t.Fatalf("refused: exp %d places %v", st.row.Data1, st.places)
	}
	// the ranch LV.1: free, its 10 exp
	dp144Op(t, g, c, townActivity97, 2, 1, 0)
	if st := town(); st.row.Data1 != 10 || st.places[2] == 0 {
		t.Fatalf("ranch LV.1: exp %d places %v", st.row.Data1, st.places)
	}
	// LV.2 held but its gold not there yet (a few seconds of the pile)
	if st := town(); st.total(uint32(time.Now().Unix())) >= townWorks[2].Gold || townWorks[2].TownLevel > st.level() {
		t.Fatalf("LV.2: total %d of %d", st.total(uint32(time.Now().Unix())), townWorks[2].Gold)
	}
	dp144Op(t, g, c, townActivity97, 2, 2, 0)
	if st := town(); st.places[2] == 0 || st.places[3] != 0 || st.row.Data1 != 10 {
		t.Fatalf("LV.2 without the gold: exp %d places %v", st.row.Data1, st.places)
	}
	// the gold (65011, x1000): the town still lacks the exp
	must(t, g.tx(ctx, c, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, 65011, 200)})
	}))
	level := townLevels[1]
	if st := town(); st.total(uint32(time.Now().Unix())) < level.Gold+townWorks[2].Gold+townWorks[3].Gold || st.row.Data1 >= level.Exp || level.Story != 0 {
		t.Fatalf("given: total %d exp %d, LV.1 %+v", st.total(uint32(time.Now().Unix())), st.row.Data1, level)
	}
	dp144Op(t, g, c, townActivity97, 1, 0, 0)
	if st := town(); st.level() != 1 {
		t.Fatalf("town without the exp: level %d", st.level())
	}
	// LV.2, LV.3: their exp; then the town
	dp144Op(t, g, c, townActivity97, 2, 2, 0)
	dp144Op(t, g, c, townActivity97, 2, 3, 0)
	if st := town(); st.places[4] == 0 || st.row.Data1 != 10+townWorks[2].ExpDisplay+townWorks[3].ExpDisplay || st.row.Data1 < level.Exp {
		t.Fatalf("ranch LV.3: exp %d places %v", st.row.Data1, st.places)
	}
	dp144Op(t, g, c, townActivity97, 1, 0, 0)
	if st := town(); st.level() != 2 {
		t.Fatalf("town: level %d", st.level())
	}
}

func TestDP144Town2(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	if activityConfigs[town2Activity98].Type != activityTypeTown2 {
		t.Fatalf("%d is type %d", town2Activity98, activityConfigs[town2Activity98].Type)
	}
	llTaskActivity(t, town2Tasks98)
	switchTo := dp144Switch(t, town2Activity98, dp144Always)
	town := func() town2State {
		t.Helper()
		st, err := loadTown2(ctx, g.DB.Queries, player.ID, activityConfigs[town2Activity98], uint32(time.Now().Unix()))
		must(t, err)
		return st
	}

	// no gold: the 酒楼 upgrade refused
	switchTo(true)
	dp144Op(t, g, c, town2Activity98, 2, 1, 0)
	if st := town(); st.places[2] != 0 {
		t.Fatalf("no gold: places %v", st.places)
	}
	must(t, g.tx(ctx, c, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, 66011, 1500)})
	}))
	if st := town(); st.gold != 1500 {
		t.Fatalf("given: gold %d", st.gold)
	}
	// closed: no upgrade
	switchTo(false)
	dp144Op(t, g, c, town2Activity98, 2, 1, 0)
	switchTo(true)
	if st := town(); st.gold != 1500 || st.places[2] != 0 {
		t.Fatalf("closed: gold %d places %v", st.gold, st.places)
	}
	// refused: an unknown workplace
	dp144Op(t, g, c, town2Activity98, 2, 999, 0)
	if st := town(); st.gold != 1500 || st.places[2] != 0 {
		t.Fatalf("refused: gold %d places %v", st.gold, st.places)
	}
	// 酒楼 LV.1: 1000 taken, stored
	dp144Op(t, g, c, town2Activity98, 2, 1, 0)
	if st := town(); st.gold != 500 || st.places[2] == 0 {
		t.Fatalf("酒楼 LV.1: gold %d places %v", st.gold, st.places)
	}
	// LV.2 wants town level 2: the gold is there, the level isn't
	give := func(n uint32) {
		t.Helper()
		must(t, g.tx(ctx, c, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, 66011, n)})
		}))
	}
	give(1500)
	cost := uint64(town2Works[2].Upgrade[0][2])
	if st := town(); st.held() < cost || st.level() != 1 || town2Works[2].TownLevel != 2 {
		t.Fatalf("before LV.2: held %d of %d, level %d, wants %d", st.held(), cost, st.level(), town2Works[2].TownLevel)
	}
	dp144Op(t, g, c, town2Activity98, 2, 2, 0)
	if st := town(); st.gold != 2000 || st.places[2] == 0 || st.places[3] != 0 {
		t.Fatalf("town level 1: gold %d places %v", st.gold, st.places)
	}
	// level 2 (8000 ever got): LV.2 taken from the gold
	give(6000)
	if st := town(); st.level() != 2 || st.held() < cost {
		t.Fatalf("given: level %d held %d", st.level(), st.held())
	}
	dp144Op(t, g, c, town2Activity98, 2, 2, 0)
	if st := town(); st.gold != 8000-cost || st.places[2] != 0 || st.places[3] == 0 {
		t.Fatalf("酒楼 LV.2: gold %d places %v", st.gold, st.places)
	}
}
