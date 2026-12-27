package game

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 118 (2026-12-12): CS_26160 (activitystore.go, upstream's, untested
// until now): a running ACTIVITY_TYPE_STORE_DATE (113) activity keeps
// int_value in data1 and str_value in str_data1, SC_11200 brings them back.
// 51114 (the 2026 monopoly car's name, always) and 5322 (the liner's name,
// stop) are the data's two type 113 activities.

const (
	storeCarAct   = 51114
	storeLinerAct = 5322
)

func storeData(t *testing.T, game *Game, client *connection.Client, act, value uint32, text string) {
	t.Helper()
	req := &protobuf.CS_26160{ActId: proto.Uint32(act), IntValue: proto.Uint32(value), StrValue: proto.String(text)}
	if err := game.handleActivityStoreData(client, req); err != nil {
		t.Fatal(err)
	}
}

// storedRow is the commander's row of activity act, false without one.
func storedRow(t *testing.T, game *Game, commander, act uint32) (db.CommanderActivity, bool) {
	t.Helper()
	row, err := game.DB.GetActivity(context.Background(), db.GetActivityParams{CommanderID: commander, ActivityID: act})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return row, true
}

func storeFixture(t *testing.T) (*Game, db.Commander, *connection.Client) {
	t.Helper()
	game, player, _ := fullManualFixture(t)
	for id, open := range map[uint32]bool{storeCarAct: true, storeLinerAct: false} {
		config, ok := activityConfigs[id]
		if !ok || config.Type != activityTypeStoreData {
			t.Fatalf("activity %d: type %d, want %d", id, config.Type, activityTypeStoreData)
		}
		if _, got := openActivity(id, time.Now()); got != open {
			t.Fatalf("activity %d open %v, want %v (the premise of the checks)", id, got, open)
		}
	}
	if maxStoredTextLength != 20 {
		t.Fatalf("the length cap is %d, want 20", maxStoredTextLength)
	}
	return game, player, &connection.Client{CommanderID: player.ID}
}

func TestActivityStoreData(t *testing.T) {
	game, player, client := storeFixture(t)
	check := func(step string, data1 uint32, text string) {
		t.Helper()
		row, ok := storedRow(t, game, player.ID, storeCarAct)
		if !ok || row.Data1 != data1 || row.StrData1 != text {
			t.Fatalf("%s: row %v data1 %d str %q, want %d %q", step, ok, row.Data1, row.StrData1, data1, text)
		}
		info := activityPTInfo(t, game, player, storeCarAct)
		if info.GetData1() != data1 || info.GetStrData1() != text {
			t.Fatalf("%s: SC_11200 data1 %d str %q, want %d %q", step, info.GetData1(), info.GetStrData1(), data1, text)
		}
	}

	// stored, and shown in SC_11200
	storeData(t, game, client, storeCarAct, 3, "闪电号")
	check("first", 3, "闪电号")

	// again: overwritten
	storeData(t, game, client, storeCarAct, 0, "Thunder")
	check("overwritten", 0, "Thunder")

	// the cap counts characters, not bytes: 20 of 3 bytes each go through
	twenty := strings.Repeat("车", 20)
	storeData(t, game, client, storeCarAct, 5, twenty)
	check("20 characters", 5, twenty)

	// refused, the row kept: 21 characters, a string that isn't UTF-8
	storeData(t, game, client, storeCarAct, 9, strings.Repeat("a", 21))
	storeData(t, game, client, storeCarAct, 9, "bad\xffname")
	check("refused", 5, twenty)

	// an empty one is stored: str_data1 left out of SC_11200
	storeData(t, game, client, storeCarAct, 7, "")
	check("empty", 7, "")
	if activityPTInfo(t, game, player, storeCarAct).StrData1 != nil {
		t.Fatal("an empty str_data1 is sent")
	}
}

func TestActivityStoreDataRefused(t *testing.T) {
	game, player, client := storeFixture(t)
	// an open activity of another type (the vote stage, opened here)
	openForTest(t, voteAct)
	if activityConfigs[voteAct].Type == activityTypeStoreData {
		t.Fatalf("activity %d is a type 113 one", voteAct)
	}
	for _, act := range []uint32{storeLinerAct, voteAct, 999999999} {
		storeData(t, game, client, act, 4, "name")
		if row, ok := storedRow(t, game, player.ID, act); ok {
			t.Fatalf("activity %d refused, yet its row is data1 %d str %q", act, row.Data1, row.StrData1)
		}
	}
}
