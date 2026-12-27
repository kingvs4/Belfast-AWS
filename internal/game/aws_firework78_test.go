package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 78 (2026-12-11): the fireworks' data1 is the makes left (2 a day, kept
// over), and 飞彩之星 drops from the main line chapter bosses (wiki).

func fwGive(t *testing.T, game *Game, commander, amount uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.AddResource(fwRes, amount) }); err != nil {
		t.Fatal(err)
	}
}

func TestFireworkMakesTwoADay(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, fwAct)
	openForTest(t, fwPT)
	rule, ok := fireworkRuleOf(activityConfigs[fwAct])
	if !ok || rule.perDay != 2 {
		t.Fatalf("rule %+v ok=%v, want perDay 2 (config_data[1])", rule, ok)
	}
	fwGive(t, game, player.ID, 10*fwCost)
	fire := func(item uint32) {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(fwAct, 1, item, 0)); err != nil {
			t.Fatal(err)
		}
	}
	makes := func(want uint32, when string) {
		t.Helper()
		if got := activityPTInfo(t, game, player, fwAct).GetData1(); got != want {
			t.Fatalf("%s: data1 %d, want %d makes left", when, got, want)
		}
	}
	makes(2, "day 1")
	fire(rule.all[0])
	fire(rule.all[1])
	fire(rule.all[2]) // the third of day 1: 今日制作次数已用完
	if st := state(t, game, player.ID, fwAct); !slices.Equal(st.Data1List, rule.all[:2]) {
		t.Fatalf("day 1 unlocked %v, want only 2", st.Data1List)
	}
	if got := fwResource(t, game, player.ID); got != 8*fwCost {
		t.Fatalf("resource %d, want %d (the refused make costs nothing)", got, 8*fwCost)
	}
	makes(0, "day 1 after 2")
	// two days later (day 3): 6 makes in all, 2 used, kept over
	msStart(t, fwAct, 2)
	makes(4, "day 3")
	fire(rule.all[2])
	makes(3, "day 3 after a make")
	// a firework a reward gives uses a make too (drop.lua [25]: data1 - 1)
	if err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, rule.all[5], 1)})
	}); err != nil {
		t.Fatal(err)
	}
	makes(2, "day 3 after a reward")
	// from day 7 every firework can be made: 14 - 4 held
	msStart(t, fwAct, 30)
	makes(10, "day 31")
}

func TestFireworkStarsByChapter(t *testing.T) {
	for chapter, want := range map[uint32]uint32{
		101: 0, 204: 0, 301: 70, 404: 80, 1101: 150, 1504: 190, 1601: 0,
		10301: 70, 11504: 190, 1870001: 0,
	} {
		if got := fireworkChapterStars(chapter); got != want {
			t.Errorf("chapter %d: %d stars, want %d", chapter, got, want)
		}
	}
}

func TestFireworkStarsOnlyWhileOpen(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	drops := func() []*protobuf.DROPINFO {
		t.Helper()
		var got []*protobuf.DROPINFO
		if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
			var err error
			got, err = tx.fireworkDrops(nil, 301, time.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := drops(); len(got) != 0 {
		t.Fatalf("5186 stopped, chapter 3 gave %v", got)
	}
	openForTest(t, fwAct)
	got := drops()
	if len(got) != 1 || !proto.Equal(got[0], dropInfo(dropTypeResource, fwRes, 70)) {
		t.Fatalf("5186 open, chapter 3 gave %v, want 70 of resource %d", got, fwRes)
	}
}

// a real main line boss win (chapter 804, 第八章) gives 120 飞彩之星 while 5186 runs
func TestFireworkStarsFromAMainLineBoss(t *testing.T) {
	g, p, surface, boss, fleet := shipBossFixture(t, 805031)
	openForTest(t, fwAct)
	finishBossBattle(t, g, p, surface, boss, fleet, 100)
	if got := resourceAmount(t, g, p.ID, fwRes); got != 120 {
		t.Fatalf("飞彩之星 %d after a chapter 8 boss, want 120", got)
	}
}
