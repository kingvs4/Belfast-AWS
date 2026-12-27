package game

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 88 (2026-12-11, D142): the buff training of the type 74 PT pages
// 5308 (IdolV3PtPage) and 50806 (DOAPtPage). 5308: pt 407, targets 100, 300,
// 500, 700, 1000, ...; buff_group [[26,27,28],[29,30,31],[32,33,34]];
// target_buff [3,6,10,14,18,22]; drop_display gives item 30355 for 28/31/34.

const ptbtActivity = 5308

// ptbtBuffTime sets the buff_time of activity id's activity_event_pt row
// until the test ends (both real ones are over).
func ptbtBuffTime(t *testing.T, id uint32, raw string) {
	t.Helper()
	configID := activityConfigs[id].ConfigID
	original := eventPtConfigs[configID]
	changed := original
	changed.BuffTime = json.RawMessage(raw)
	eventPtConfigs[configID] = changed
	t.Cleanup(func() { eventPtConfigs[configID] = original })
}

func TestPTBuffTrainPagesAreImplemented(t *testing.T) {
	fullManualFixture(t)
	for _, id := range []uint32{5308, 50806} {
		config := activityConfigs[id]
		pt, ok := ptBuffEligible(config)
		groups := ptBuffGroups(pt)
		if !ok || groups == nil {
			t.Fatalf("activity %d: the buff page must be implemented", id)
		}
		// one training per target_buff level, two per group of three buffs
		trainings := 0
		for _, group := range groups {
			trainings += len(group) - 1
		}
		if trainings != len(ptBuffTargets(pt)) {
			t.Errorf("activity %d: %d trainings, %d target_buff levels", id, trainings, len(ptBuffTargets(pt)))
		}
	}
}

func TestPTBuffTrainFollowsCanTrain(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, ptbtActivity)
	ptbtBuffTime(t, ptbtActivity, `"always"`)
	op := func(cmd, arg1, arg2 uint32) {
		t.Helper()
		_ = game.handleActivityOperation(client, ops(ptbtActivity, cmd, arg1, arg2))
	}
	lists := func() ([]uint32, []uint32) {
		t.Helper()
		info := activityPTInfo(t, game, player, ptbtActivity)
		if info.StrData1 != nil {
			t.Fatalf("str_data1 %q is on the wire", info.GetStrData1())
		}
		return info.GetData2List(), info.GetData3List()
	}

	if trained, buffs := lists(); len(trained) != 0 || !slices.Equal(buffs, []uint32{26, 29, 32}) {
		t.Fatalf("at the start data2_list %v data3_list %v", trained, buffs)
	}
	op(3, 3, 27) // level 0: target_buff 3 needs level 2
	if state(t, game, player.ID, ptbtActivity).StrData1 != "" {
		t.Fatal("trained before the level")
	}

	ptbGain(t, game, player.ID, 407, 300)
	op(4, 300, 0) // claims 100, 300: level 2
	if got := state(t, game, player.ID, ptbtActivity).Data1List; !slices.Equal(got, []uint32{100, 300}) {
		t.Fatalf("PT claims on a buff page: %v", got)
	}
	op(3, 6, 27)  // not the level CanTrain gives
	op(3, 3, 28)  // skips a buff
	op(3, 3, 34)  // another group's buff two steps up
	op(3, 3, 0)   // no buff
	op(3, 3, 999) // not a buff of the page
	if trained, _ := lists(); len(trained) != 0 {
		t.Fatalf("a bad training was taken: %v", trained)
	}
	op(3, 3, 27)
	if trained, buffs := lists(); !slices.Equal(trained, []uint32{3}) || !slices.Equal(buffs, []uint32{27, 29, 32}) {
		t.Fatalf("after the first training data2_list %v data3_list %v", trained, buffs)
	}
	op(3, 3, 30) // level 3 is trained; 6 needs level 5
	if trained, _ := lists(); len(trained) != 1 {
		t.Fatalf("trained twice: %v", trained)
	}

	before := msItem(t, game, player.ID, 30355)
	ptbGain(t, game, player.ID, 407, 700)
	op(4, 1000, 0) // level 5
	op(3, 6, 28)   // group 1's last buff: its drop_display
	trained, buffs := lists()
	if !slices.Equal(trained, []uint32{3, 6}) || !slices.Equal(buffs, []uint32{28, 29, 32}) {
		t.Fatalf("after the second training data2_list %v data3_list %v", trained, buffs)
	}
	if got := msItem(t, game, player.ID, 30355); got != before+1 {
		t.Fatalf("item 30355: %d, want %d", got, before+1)
	}

	ptbtBuffTime(t, ptbtActivity, `"stop"`)
	ptbGain(t, game, player.ID, 407, 2000)
	op(4, 3000, 0) // level 9
	op(3, 10, 30)
	if trained, _ := lists(); len(trained) != 2 {
		t.Fatalf("trained after buff_time: %v", trained)
	}
}

func TestPTBuffInTimeReadsBuffTime(t *testing.T) {
	fullManualFixture(t)
	zone := gamedata.Zone()
	end := json.RawMessage(`[[2024, 5, 9], [23, 59, 59]]`)
	if !ptBuffInTime(end, time.Date(2024, 5, 9, 23, 59, 58, 0, zone)) {
		t.Fatal("a second before buff_time ends must train")
	}
	if ptBuffInTime(end, time.Date(2024, 5, 10, 0, 0, 0, 0, zone)) {
		t.Fatal("after buff_time must not train")
	}
	now := time.Now()
	if !ptBuffInTime(json.RawMessage(`"always"`), now) || ptBuffInTime(json.RawMessage(`"stop"`), now) || ptBuffInTime(json.RawMessage(`""`), now) {
		t.Fatal("always / stop / empty")
	}
	// the real rows are over: with today's data the training is refused
	for _, id := range []uint32{5308, 50806} {
		if ptBuffInTime(eventPtConfigs[activityConfigs[id].ConfigID].BuffTime, now) {
			t.Errorf("activity %d: buff_time is not over", id)
		}
	}
}
