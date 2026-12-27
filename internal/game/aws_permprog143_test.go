package game

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 143: a boss rush archive's progress (permanentprogress.go), CS_11216
// handleRecordPermanentProgress and the progress list of SC_11210
// (permanentProgress), which no test called by name before (the best-only rule
// of recordPermanentProgress is missinghandlers_test.go's). No change to the
// game code. SC_11217 can't be read: what is checked is the list read back.
// 50521 and 50522 are the archives of the data (group 2000); the group edges
// are configs of the test's own.

func pp143Fixture(t *testing.T) (*Game, *connection.Client, *connection.Client) {
	t.Helper()
	g, players := plainFixture(t, 43101, 43102)
	must(t, loadPermanentData())
	for _, id := range []uint32{50521, 50522} {
		if permanentType(id) != permanentTypeRemaster {
			t.Fatalf("%d is not an archive", id)
		}
	}
	return g, &connection.Client{CommanderID: players[0].ID}, &connection.Client{CommanderID: players[1].ID}
}

func pp143Record(t *testing.T, g *Game, c *connection.Client, id, progress uint32) {
	t.Helper()
	must(t, g.handleRecordPermanentProgress(c, &protobuf.CS_11216{ActId: proto.Uint32(id), Progress: proto.Uint32(progress)}))
}

// pp143Progress is the progress list as key, value pairs; SC_11210 carries
// the same.
func pp143Progress(t *testing.T, g *Game, c *connection.Client) []uint32 {
	t.Helper()
	ctx := context.Background()
	list, err := permanentProgress(ctx, g.DB.Queries, c.CommanderID)
	must(t, err)
	state, err := permanentState(ctx, g.DB.Queries, c.CommanderID)
	must(t, err)
	out := []uint32{}
	for i, entry := range list {
		out = append(out, entry.GetKey(), entry.GetValue())
		if i >= len(state.GetProgress()) || !proto.Equal(state.GetProgress()[i], entry) {
			t.Fatalf("SC_11210 progress %v, list %v", state.GetProgress(), list)
		}
	}
	if len(state.GetProgress()) != len(list) {
		t.Fatalf("SC_11210 progress %v, list %v", state.GetProgress(), list)
	}
	return out
}

func pp143Want(t *testing.T, g *Game, c *connection.Client, what string, want ...uint32) {
	t.Helper()
	if want == nil {
		want = []uint32{}
	}
	if got := pp143Progress(t, g, c); !slices.Equal(got, want) {
		t.Fatalf("%s: progress %v, want %v", what, got, want)
	}
}

func TestPP143Handler(t *testing.T) {
	g, c, other := pp143Fixture(t)
	var normal uint32
	for id := range permanentActivities {
		if permanentType(id) == permanentTypeNormal {
			normal = id
			break
		}
	}
	if normal == 0 || permanentType(999999) != 0 {
		t.Fatalf("normal %d, 999999 type %d", normal, permanentType(999999))
	}
	pp143Want(t, g, c, "before")

	// another list of the same activity: neither shown nor the best
	must(t, g.DB.AddActivityKeyValue(context.Background(), db.AddActivityKeyValueParams{
		CommanderID: c.CommanderID, ActivityID: 50521, ListKey: permanentProgressList - 1, ItemKey: 0, Value: 100,
	}))
	pp143Want(t, g, c, "another list")

	// recorded the later archive first: the list is by id
	pp143Record(t, g, c, 50522, 7)
	pp143Record(t, g, c, 50521, 3)
	pp143Want(t, g, c, "two archives", 50521, 3, 50522, 7)
	// lower, refused ones: no change
	pp143Record(t, g, c, 50521, 2)
	pp143Record(t, g, c, 50521, 0)
	pp143Record(t, g, c, normal, 4)
	pp143Record(t, g, c, 999999, 4)
	pp143Want(t, g, c, "lower and refused", 50521, 3, 50522, 7)
	// higher: the best
	pp143Record(t, g, c, 50521, 9)
	pp143Want(t, g, c, "higher", 50521, 9, 50522, 7)

	// the other commander's is their own
	pp143Want(t, g, other, "other commander")
	pp143Record(t, g, other, 50521, 1)
	pp143Want(t, g, other, "other commander's own", 50521, 1)
	pp143Want(t, g, c, "after the other's", 50521, 9, 50522, 7)
}

func TestPP143Groups(t *testing.T) {
	g, c, _ := pp143Fixture(t)
	edges := map[uint32]uint32{99001: 2999, 99002: 1999, 99003: 3000, 99004: 0}
	for id, group := range edges {
		if _, ok := permanentActivities[id]; ok {
			t.Fatalf("%d is in the data", id)
		}
		permanentActivities[id] = permanentActivityConfig{ActivityGroup: group}
	}
	t.Cleanup(func() {
		for id := range edges {
			delete(permanentActivities, id)
		}
	})
	if permanentType(99001) != permanentTypeRemaster || permanentType(99002) != permanentTypeNormal || permanentType(99003) != 0 || permanentType(99004) != 0 {
		t.Fatalf("types %d %d %d %d", permanentType(99001), permanentType(99002), permanentType(99003), permanentType(99004))
	}
	// 2999 is an archive's group; 1999, 3000 and 0 aren't
	for _, id := range []uint32{99001, 99002, 99003, 99004} {
		pp143Record(t, g, c, id, 5)
	}
	pp143Want(t, g, c, "group edges", 99001, 5)
}
