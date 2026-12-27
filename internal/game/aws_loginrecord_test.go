package game

import (
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 40 (2026-12-07): the login record (type 141, 998001) counts the month
// sign-ins (activityloginrecord.go). A month sign-in activity (type 8) is
// opened for the test.

const lrRecord = 998001

func lrMonthSign(t *testing.T) uint32 {
	t.Helper()
	id := uint32(0)
	for cid, config := range activityConfigs {
		if config.Type == activityTypeMonthSign && (id == 0 || cid < id) {
			id = cid
		}
	}
	if id == 0 {
		t.Fatal("no month sign-in activity in the table")
	}
	return id
}

// lrWindow gives the record the window [start, end] until the test ends.
func lrWindow(t *testing.T, start, end time.Time) {
	t.Helper()
	original := activityConfigs[lrRecord]
	changed := original
	changed.Time = gamedata.Window{Start: start, End: end}
	activityConfigs[lrRecord] = changed
	t.Cleanup(func() { activityConfigs[lrRecord] = original })
}

func TestLoginRecordCountsMonthSignIns(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	if activityConfigs[lrRecord].Type != activityTypeLoginRecord {
		t.Fatalf("%d is not a login record", lrRecord)
	}
	sign := lrMonthSign(t)
	openForTest(t, sign)
	now := time.Now()
	lrWindow(t, now.Add(-time.Hour), now.Add(24*time.Hour))

	_ = game.handleActivityOperation(client, ops(sign, 1, 0, 0))
	if got := state(t, game, player.ID, sign).Data1List; len(got) != 1 {
		t.Fatalf("the month sign-in did not go through: %v", got)
	}
	if st := state(t, game, player.ID, lrRecord); st.Data1 != 1 || st.Data2 != 1 || st.Data3 != 1 {
		t.Fatalf("after one sign-in: %d %d %d", st.Data1, st.Data2, st.Data3)
	}
	if info := activityPTInfo(t, game, player, lrRecord); info.GetData1() != 1 || info.GetData2() != 1 || info.GetData3() != 1 {
		t.Fatalf("SC_11200: %d %d %d", info.GetData1(), info.GetData2(), info.GetData3())
	}
	// the same day again is refused by the month sign-in itself: nothing more is counted
	_ = game.handleActivityOperation(client, ops(sign, 1, 0, 0))
	if st := state(t, game, player.ID, lrRecord); st.Data1 != 1 {
		t.Fatalf("a refused sign-in counted: data1 %d", st.Data1)
	}
}

// a record whose window is over counts nothing
func TestLoginRecordNotRunningCountsNothing(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	sign := lrMonthSign(t)
	openForTest(t, sign)
	now := time.Now()
	lrWindow(t, now.Add(-72*time.Hour), now.Add(-48*time.Hour))

	_ = game.handleActivityOperation(client, ops(sign, 1, 0, 0))
	if got := state(t, game, player.ID, sign).Data1List; len(got) != 1 {
		t.Fatalf("the month sign-in did not go through: %v", got)
	}
	if st := state(t, game, player.ID, lrRecord); st.Data1 != 0 || st.Data2 != 0 || st.Data3 != 0 {
		t.Fatalf("a finished record counted: %d %d %d", st.Data1, st.Data2, st.Data3)
	}
}
