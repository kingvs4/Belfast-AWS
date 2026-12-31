package game

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func TestAdminDockBatchLocks(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	a := addManualFixtureShip(t, g, p.ID, 15)
	b := addManualFixtureShip(t, g, p.ID, 20)
	other, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 12346, Name: "Other", StarterShip: 101171, RegisteredAt: 1})
	must(t, err)
	foreign := addManualFixtureShip(t, g, other.ID, 21)
	assertShip := func(want db.Ship, locked bool) {
		t.Helper()
		got, err := adminShip(ctx, g.DB.Queries, want.CommanderID, want.ID)
		must(t, err)
		want.IsLocked = locked
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ship changed: got %+v, want %+v", got, want)
		}
	}
	apply := func(lock *bool, ids ...uint32) error {
		t.Helper()
		_, err := g.SetDockShipsLocked(ctx, p.ID, ids, lock)
		return err
	}
	lock, unlock := proto.Bool(true), proto.Bool(false)
	must(t, apply(lock, a.ID, b.ID, a.ID))
	assertShip(a, true)
	assertShip(b, true)
	must(t, apply(unlock, b.ID))
	must(t, apply(nil, a.ID, b.ID))
	assertShip(a, true)
	assertShip(b, false)
	for _, ids := range [][]uint32{nil, {a.ID, 0}, {a.ID, foreign.ID}} {
		if _, ok := AdminRefusal(apply(unlock, ids...)); !ok {
			t.Fatalf("did not refuse %v", ids)
		}
		assertShip(a, true)
		assertShip(foreign, foreign.IsLocked)
	}
	must(t, apply(lock, b.ID))
	manualSQL(t, g, "UPDATE ships SET propose=123 WHERE id=?", b.ID)
	b.Propose = 123
	if _, ok := AdminRefusal(apply(unlock, a.ID, b.ID)); !ok {
		t.Fatal("oathed ship unlocked")
	}
	assertShip(a, true)
	assertShip(b, true)
	manualSQL(t, g, "UPDATE ships SET propose=0 WHERE id=?", b.ID)
	b.Propose = 0
	manualSQL(t, g, fmt.Sprintf("CREATE TRIGGER fail_lock BEFORE UPDATE OF is_locked ON ships WHEN OLD.id=%d BEGIN SELECT RAISE(ABORT,'dock test'); END", b.ID))
	if err := apply(unlock, a.ID, b.ID); err == nil || !strings.Contains(err.Error(), "dock test") {
		t.Fatalf("second write: %v", err)
	}
	assertShip(a, true)
	assertShip(b, true)
	manualSQL(t, g, "DROP TRIGGER fail_lock")
	must(t, apply(unlock, a.ID, b.ID))
	assertShip(a, false)
	assertShip(b, false)

	info := &protobuf.CURRENTCHAPTERINFO{Id: proto.Uint32(101), MainGroupList: []*protobuf.GROUPINCHAPTER_P13{{
		ShipList: []*protobuf.SHIPINCHAPTER_P13{{Id: proto.Uint32(b.ID)}},
	}}}
	protocol.FillRequired(info)
	must(t, (&chapterSession{info: info}).save(ctx, g.DB.Queries, p.ID))
	if e, ok := AdminRefusal(apply(lock, a.ID, b.ID)); !ok || !strings.Contains(e.Msg, "chapter") {
		t.Fatalf("active chapter: %+v", e)
	}
	assertShip(a, false)
	assertShip(b, false)
}
