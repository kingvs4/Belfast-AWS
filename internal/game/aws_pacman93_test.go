package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 93 (2026-12-11): ACTIVITY_TYPE_REVERSE_PACMAN (137), activity 51131.
// cmd 1 hire / 2 gift / 3 won level / 4 story pick; the lists come back as
// date1_key_value_list 1 (items), 2 (best times), 3 (favorability).

const (
	pacmanActivity93 = uint32(51131)
	pacmanInterview  = uint32(68694)
	pacmanGift       = uint32(68695)
)

func pacmanLists93(t *testing.T, info *protobuf.ACTIVITYINFO) map[uint32]map[uint32]uint32 {
	t.Helper()
	lists := map[uint32]map[uint32]uint32{}
	for _, list := range info.GetDate1KeyValueList() {
		lists[list.GetKey()] = map[uint32]uint32{}
		for _, kv := range list.GetValueList() {
			lists[list.GetKey()][kv.GetKey()] = kv.GetValue()
		}
	}
	return lists
}

func TestReversePacmanData(t *testing.T) {
	fullManualFixture(t)
	if len(pacmanCharacters) != 124 || len(pacmanLevels) != 28 {
		t.Fatalf("rows: %d characters, %d levels", len(pacmanCharacters), len(pacmanLevels))
	}
	c := pacmanCharacters[1]
	if len(c.Need) != 2 || c.Need[0] != pacmanInterview || c.Need[1] != 1 || c.LovePoint != 1 || c.maxLove() != 9 || c.UnlockStoryID != 0 {
		t.Fatalf("role 1 %+v", c)
	}
	if pacmanCharacters[2].UnlockStoryID != 2066001 {
		t.Fatalf("role 2 story %d", pacmanCharacters[2].UnlockStoryID)
	}
	for id, ch := range pacmanCharacters {
		for _, love := range []uint32{1, 3, 5, 7, 9} {
			if ch.optionalAt(love) {
				t.Fatalf("role %d has an optional story at %d", id, love)
			}
		}
	}
	l := pacmanLevels[1]
	if l.TimeLimit != 45 || len(l.FirstClearReward) != 2 || l.FirstClearReward[1][1] != pacmanGift || l.FirstClearReward[1][2] != 5 {
		t.Fatalf("level 1 %+v", l)
	}
	if l.unlocked(time.Date(2026, 9, 7, 23, 0, 0, 0, gamedata.Zone())) || !l.unlocked(time.Date(2026, 9, 8, 0, 0, 0, 0, gamedata.Zone())) {
		t.Fatal("level 1 unlock date")
	}
	if pacmanItemActivity(pacmanInterview) != pacmanActivity93 || pacmanItemActivity(pacmanGift) != pacmanActivity93 || pacmanItemActivity(vitemRemasterTicket) != 0 {
		t.Fatal("item links")
	}
	if _, ok := pacmanClientOf(activityConfigs[cpActivity]); ok {
		t.Fatal("another type read as a reverse pacman")
	}
}

func TestReversePacmanFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	// closed: nothing happens
	if err := game.handleActivityOperation(client, ops(pacmanActivity93, 3, 1, 30)); err != nil {
		t.Fatal(err)
	}
	open := openForTest(t, pacmanActivity93)
	if lists := pacmanLists93(t, activityPTInfo(t, game, player, pacmanActivity93)); len(lists) != 3 || len(lists[2]) != 0 {
		t.Fatalf("stored while closed: %v", lists)
	}
	now := time.Now()
	apply := func(cmd, arg1, arg2 uint32) ([]*protobuf.DROPINFO, error) {
		t.Helper()
		drops, err := game.reversePacmanApply(client, open, ops(pacmanActivity93, cmd, arg1, arg2), now)
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return drops, err
	}
	mustRefuse := func(cmd, arg1, arg2 uint32, why string) {
		t.Helper()
		if _, err := apply(cmd, arg1, arg2); !refused(err) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	mustPass := func(cmd, arg1, arg2 uint32, why string) []*protobuf.DROPINFO {
		t.Helper()
		drops, err := apply(cmd, arg1, arg2)
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		return drops
	}
	lists := func() map[uint32]map[uint32]uint32 {
		t.Helper()
		info := activityPTInfo(t, game, player, pacmanActivity93)
		if info.StrData1 != nil {
			t.Fatalf("str_data1 sent: %v", info.GetStrData1())
		}
		return pacmanLists93(t, info)
	}
	counter := func(sub, target uint32) uint32 {
		t.Helper()
		v, _ := game.DB.GetTaskCounter(ctx, db.GetTaskCounterParams{CommanderID: player.ID, SubType: sub, Target: target})
		return v
	}
	give := func(item, count uint32) {
		t.Helper()
		if err := game.tx(ctx, client, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, item, count)})
		}); err != nil {
			t.Fatal(err)
		}
	}

	// the items a task / the shop gives land in list 1, not the wallet
	give(pacmanInterview, 2)
	give(pacmanGift, 1)
	if got := lists()[1]; got[pacmanInterview] != 2 || got[pacmanGift] != 1 {
		t.Fatalf("list 1 %v", got)
	}
	if w, _ := game.DB.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: player.ID, ItemID: pacmanInterview}); w != 0 {
		t.Fatalf("wallet holds %d", w)
	}

	// hire
	mustRefuse(1, 101, 0, "a monster")
	mustRefuse(1, 99, 0, "an unknown role")
	mustPass(1, 1, 0, "role 1")
	mustRefuse(1, 1, 0, "role 1 again")
	mustRefuse(1, 2, 0, "role 2 before its story")
	if err := game.DB.AddStory(ctx, db.AddStoryParams{CommanderID: player.ID, StoryID: 2066001}); err != nil {
		t.Fatal(err)
	}
	mustPass(1, 2, 0, "role 2 after its story")
	if err := game.DB.AddStory(ctx, db.AddStoryParams{CommanderID: player.ID, StoryID: 2066002}); err != nil {
		t.Fatal(err)
	}
	mustRefuse(1, 3, 0, "role 3 without a letter")
	got := lists()
	if got[1][pacmanInterview] != 0 || got[3][1] != 1 || got[3][2] != 1 || len(got[3]) != 2 {
		t.Fatalf("after hires %v", got)
	}
	if c := counter(taskSubPacmanHire, 0); c != 2 {
		t.Fatalf("434 counter %d", c)
	}

	// gift
	mustRefuse(2, 3, pacmanGift, "a role not hired")
	mustRefuse(2, 1, pacmanInterview, "not the gift item")
	mustPass(2, 1, pacmanGift, "gift role 1")
	mustRefuse(2, 1, pacmanGift, "no gift left")
	give(pacmanGift, 20)
	for love := uint32(2); love < 9; love++ {
		mustPass(2, 1, pacmanGift, "gift to the max")
	}
	mustRefuse(2, 1, pacmanGift, "at the max")
	if got := lists(); got[3][1] != 9 || got[1][pacmanGift] != 13 {
		t.Fatalf("after gifts %v", got)
	}

	// story picks: no role has an optional story
	mustRefuse(4, 2, 0, "role 2 at 1")
	mustRefuse(4, 1, 0, "role 1 at 9")

	// levels
	mustRefuse(3, 99, 30, "an unknown level")
	drops := mustPass(3, 1, 30, "level 1 first clear")
	if len(drops) != 2 || drops[0].GetType() != dropTypeResource || drops[0].GetId() != 750 || drops[0].GetNumber() != 250 ||
		drops[1].GetType() != dropTypeVItem || drops[1].GetId() != pacmanGift || drops[1].GetNumber() != 5 {
		t.Fatalf("first clear drops %v", drops)
	}
	if c := counter(taskSubPacmanStage, 1); c != 1 {
		t.Fatalf("436 counter %d", c)
	}
	if d := mustPass(3, 1, 40, "level 1 slower"); len(d) != 0 {
		t.Fatalf("slower clear gave %v", d)
	}
	if got := lists(); got[2][1] != 30 || got[1][pacmanGift] != 18 {
		t.Fatalf("after a slower clear %v", got)
	}
	if d := mustPass(3, 1, 20, "level 1 faster"); len(d) != 0 {
		t.Fatalf("faster clear gave %v", d)
	}
	if c := counter(taskSubPacmanStage, 1); c != 1 {
		t.Fatalf("436 counter after replays %d", c)
	}
	// through the dispatch
	if err := game.handleActivityOperation(client, ops(pacmanActivity93, 3, 21, 33)); err != nil {
		t.Fatal(err)
	}
	if got := lists(); got[2][1] != 20 || got[2][21] != 33 || len(got[2]) != 2 || got[1][pacmanGift] != 19 {
		t.Fatalf("best times %v", got)
	}
	if _, err := game.reversePacmanApply(client, open, ops(pacmanActivity93, 3, 2, 10), time.Date(2026, 9, 1, 0, 0, 0, 0, gamedata.Zone())); !refused(err) {
		t.Fatalf("level 2 before its date: %v", err)
	}
	mustRefuse(5, 1, 0, "cmd 5")
}
