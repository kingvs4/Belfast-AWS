package game

import (
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 82: the 2024 fireworks (5186, type 92) give 飞彩之星 (resource 391) for a
// won 限时特别演习 stage too. wiki (碧蓝海事局2024东煌春节活动专题, 飞彩迎新春):
// "通关 第3章及之后的主线关卡、限时特别演习 可获得「飞彩之星」", 飞彩之星掉落:
// 简单 20、普通 25、困难 30、EX (none). Before 补丁 81 system 8 had no
// settlement, so these were never given (补丁 78).

func TestActBossFireworkStars(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 805031)
	client := &connection.Client{CommanderID: p.ID}
	stars := func() uint32 { return resourceAmount(t, g, p.ID, fwRes) }
	openForTest(t, actBoss81)
	actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[0], scoreS) // 5186 stopped: no stars
	if got := stars(); got != 0 {
		t.Fatalf("fireworks stopped, a boss stage gave %d 飞彩之星", got)
	}
	openForTest(t, fwAct)
	actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[1], scoreC) // a loss: nothing
	if got := stars(); got != 0 {
		t.Fatalf("a loss gave %d 飞彩之星", got)
	}
	for i, want := range []uint32{20, 25, 30} {
		before := stars()
		actBoss81Finish(t, g, client, surface.ID, actBoss81Stages[i], scoreS)
		if got := stars() - before; got != want {
			t.Fatalf("stage %d gave %d 飞彩之星, want %d", actBoss81Stages[i], got, want)
		}
	}
	// the contribution PT stay what 补丁 81 gives: 30 (fireworks stopped) + 30 + 70 + 120
	if got := resourceAmount(t, g, p.ID, 2020); got != 250 {
		t.Fatalf("contribution PT %d, want 250", got)
	}
}
