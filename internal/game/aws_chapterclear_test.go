package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 38 (2026-12-07): the first clear reward of SP1–SP4 of 假日航线·闪耀海滨
// (chapters 2020001–2020004, server/chapter_clear_drops.json), the hot spring
// coin among them (65749, 6030's coin).

func TestChapterClearRowsPointAtRealThings(t *testing.T) {
	fullManualFixture(t)
	if len(chapterClearRewards) != 4 {
		t.Fatalf("%d chapters in chapter_clear_drops.json", len(chapterClearRewards))
	}
	for id, drops := range chapterClearRewards {
		if _, ok := chapterTemplates[id]; !ok {
			t.Fatalf("chapter %d is not in chapter_template", id)
		}
		coins := uint32(0)
		for _, drop := range drops {
			switch drop[0] {
			case dropTypeVItem:
				if _, ok := vitemLinks[drop[1]]; !ok {
					t.Fatalf("chapter %d: virtual item %d is not in the table", id, drop[1])
				}
				if drop[1] == 65749 {
					coins += drop[2]
				}
			case dropTypeItem:
				if _, ok := itemUses[drop[1]]; !ok {
					t.Fatalf("chapter %d: item %d is not in the table", id, drop[1])
				}
			}
		}
		if coins != 1 {
			t.Fatalf("chapter %d gives %d hot spring coins, want 1", id, coins)
		}
	}
	// 6030's own coin is the one that links to it
	if rule, ok := springRuleOf(activityConfigs[6030]); !ok || rule.Coin != 65749 {
		t.Fatalf("6030: %+v ok=%v", rule, ok)
	}
	if rule, ok := springRuleOf(activityConfigs[4981]); !ok || rule.Coin != 59486 {
		t.Fatalf("4981: %+v ok=%v", rule, ok)
	}
}

// the first defeat of a chapter's boss brings the reward, the second does not
func TestChapterClearFirstBossDefeatOnly(t *testing.T) {
	g, p, surface, _, fleet := shipBossFixture(t, 805031)
	client := &connection.Client{CommanderID: p.ID}
	const chapter = 2020001
	template := chapterTemplates[chapter]
	if template == nil || len(template.bosses) == 0 {
		t.Skip("chapter 2020001 has no boss in the fixture's data")
	}
	boss := template.bosses[0]
	coins := func() uint32 { return walletPT(t, g, p.ID, 65749) }
	memory := func() uint32 { return walletPT(t, g, p.ID, 65747) }

	fight := func(hp uint32) {
		t.Helper()
		ctx := context.Background()
		if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}); err != nil {
			t.Fatal(err)
		}
		session, err := loadChapter(ctx, g.DB.Queries, p.ID)
		if err != nil || session == nil {
			t.Fatalf("no session: %v", err)
		}
		main := session.info.MainGroupList[0]
		setCell(session.cell(main.GetPos().GetRow(), main.GetPos().GetColumn()), attachBoss, boss, cellFlagActive)
		if err := session.save(ctx, g.DB.Queries, p.ID); err != nil {
			t.Fatal(err)
		}
		if err := g.handleBeginStage(client, &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(boss), ShipIdList: []uint32{surface.ID}}); err != nil {
			t.Fatal(err)
		}
		finish := &protobuf.CS_40003{System: proto.Uint32(systemScenario), Data: proto.Uint32(boss), Score: proto.Uint32(scoreS),
			Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(surface.ID), HpRest: proto.Uint32(hp), DamageCause: proto.Uint32(100)}}}
		if err := g.handleFinishStage(client, finish); err != nil {
			t.Fatal(err)
		}
	}
	fight(9000)
	if coins() != 1 || memory() != 200 {
		t.Fatalf("after the first clear: %d coins, %d memories; want 1 and 200", coins(), memory())
	}
	fight(9000)
	if coins() != 1 || memory() != 200 {
		t.Fatalf("after the second clear: %d coins, %d memories; want 1 and 200 still", coins(), memory())
	}
}
