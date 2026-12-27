package game

import "testing"

// 补丁 75（2026-12-10，G 项回头重读自拟）：活动 51401（真理学院的转校生，限定建造池 4）
// 两艘 UP 舰的建造时间改用 wiki 页原文：莫洛托夫 01:32:00、锡诺普 06:00:00；
// 原先 data/CN/server/build_times.json 里是自拟的各 7200 秒。仅静态证据，未实机。

func TestLimitedBuild51401BuildTimesFromWiki(t *testing.T) {
	fullManualFixture(t)
	want := map[uint32]uint32{702131: 92 * 60, 705101: 6 * 3600}
	for template, seconds := range want {
		if got := buildTimes[template]; got != seconds {
			t.Fatalf("ship %d builds in %d s, the wiki page says %d s", template, got, seconds)
		}
	}
}
