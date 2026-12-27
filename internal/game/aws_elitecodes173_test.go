package game

import (
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 173: elite fleets and equip code sharing.
type elite173 struct {
	g     *Game
	c     *connection.Client
	group uint32
}

func elite173Fixture(t *testing.T) *elite173 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	_, err := g.DB.CreateShip(t.Context(), db.CreateShipParams{
		CommanderID: player.ID, TemplateID: player.StarterShip, Level: 1,
		Energy: 150, Intimacy: 5000, MaxLevel: 100, CreatedAt: 1,
	})
	must(t, err)
	manualSQL(t, g, "INSERT INTO commander_ship_groups(commander_id,group_id,star,intimacy_max,lv_max) VALUES(?,?,1,5000,1)", player.ID, shipGroup(player.StarterShip))
	return &elite173{g: g, c: &connection.Client{CommanderID: player.ID}, group: shipGroup(player.StarterShip)}
}

func (f *elite173) code() string {
	return "gear123&" + strconv.FormatUint(uint64(f.group), 32) + "&1&2"
}

func (f *elite173) codes(t *testing.T) int {
	t.Helper()
	rows, err := f.g.DB.ListRecentEquipCodes(t.Context(), db.ListRecentEquipCodesParams{
		LikedSince: 0, GroupID: f.group, SharedSince: 0, MaxRows: 100,
	})
	must(t, err)
	return len(rows)
}

func TestElite173CustomFleet(t *testing.T) {
	f := elite173Fixture(t)
	// Unknown chapter refused.
	must(t, f.g.handleUpdateCustomFleet(f.c, &protobuf.CS_13107{
		Id: proto.Uint32(999999999), Fleet: &protobuf.FLEET_INFO{Id: proto.Uint32(0)},
	}))
	// A real chapter with an empty fleet is saved under its formation.
	var chapterID uint32
	var formation uint32
	for id, template := range chapterTemplates {
		if template != nil {
			chapterID, formation = id, template.formation
			break
		}
	}
	if chapterID == 0 {
		t.Fatal("no chapter template")
	}
	must(t, f.g.handleUpdateCustomFleet(f.c, &protobuf.CS_13107{
		Id: proto.Uint32(chapterID), Fleet: &protobuf.FLEET_INFO{Id: proto.Uint32(0)},
	}))
	fleets, err := eliteFleets(t.Context(), f.g.DB.Queries, f.c.CommanderID, nil)
	must(t, err)
	if len(fleets) != 1 || fleets[0].GetId() != formation {
		t.Fatalf("elite fleets %+v formation %d", fleets, formation)
	}
	// Duplicate ship in fleet refused, saved fleet unchanged.
	ship, err := f.g.DB.CreateShip(t.Context(), db.CreateShipParams{
		CommanderID: f.c.CommanderID, TemplateID: 101171, Level: 1,
		Energy: 150, Intimacy: 5000, MaxLevel: 100, CreatedAt: 1,
	})
	must(t, err)
	dup := &protobuf.FLEET_INFO{Id: proto.Uint32(0), SupportTeam: []*protobuf.TEAM_INFO{
		{ShipList: []uint32{ship.ID, ship.ID}},
	}}
	must(t, f.g.handleUpdateCustomFleet(f.c, &protobuf.CS_13107{
		Id: proto.Uint32(chapterID), Fleet: dup,
	}))
	// Removing a ship not in any fleet succeeds, list stays.
	must(t, f.g.handleRemoveEliteTargetShip(f.c, &protobuf.CS_13111{ShipId: proto.Uint32(ship.ID)}))
	must(t, f.g.handleRemoveEliteTargetShip(f.c, &protobuf.CS_13111{ShipId: proto.Uint32(999999)}))
	fleets, err = eliteFleets(t.Context(), f.g.DB.Queries, f.c.CommanderID, []db.Ship{ship})
	must(t, err)
	if len(fleets) != 1 {
		t.Fatalf("fleets after remove %+v", fleets)
	}
}

func TestCodes173ShareRequest(t *testing.T) {
	f := elite173Fixture(t)
	share := func(group uint32, code string) {
		t.Helper()
		must(t, f.g.handleShareEquipCode(f.c, &protobuf.CS_17603{
			Shipgroup: proto.Uint32(group), Eqcode: proto.String(code),
		}))
	}
	// Invalid codes and unowned group refused, nothing stored.
	share(f.group, "not-a-code")
	share(f.group, "gear&"+strconv.FormatUint(uint64(f.group), 32)+"&1&1")
	share(f.group, "gear&"+strconv.FormatUint(uint64(f.group), 32)+"&0&2")
	share(999999, "gear&"+strconv.FormatUint(999999, 32)+"&1&2")
	if got := f.codes(t); got != 0 {
		t.Fatalf("refused shares stored %d", got)
	}
	// Request for unowned group refused, owned succeeds empty.
	must(t, f.g.handleRequestEquipCodes(f.c, &protobuf.CS_17601{Shipgroup: proto.Uint32(999999)}))
	must(t, f.g.handleRequestEquipCodes(f.c, &protobuf.CS_17601{Shipgroup: proto.Uint32(f.group)}))
	share(f.group, f.code())
	if got := f.codes(t); got != 1 {
		t.Fatalf("shared codes %d, want 1", got)
	}
	// Same group again today refused.
	share(f.group, f.code())
	if got := f.codes(t); got != 1 {
		t.Fatalf("second share stored %d", got)
	}
	must(t, f.g.handleRequestEquipCodes(f.c, &protobuf.CS_17601{Shipgroup: proto.Uint32(f.group)}))
}

func TestCodes173LikeReport(t *testing.T) {
	f := elite173Fixture(t)
	must(t, f.g.handleShareEquipCode(f.c, &protobuf.CS_17603{
		Shipgroup: proto.Uint32(f.group), Eqcode: proto.String(f.code()),
	}))
	rows, err := f.g.DB.ListRecentEquipCodes(t.Context(), db.ListRecentEquipCodesParams{
		LikedSince: 0, GroupID: f.group, SharedSince: 0, MaxRows: 10,
	})
	must(t, err)
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	id := rows[0].ID
	like := func(shareID, group uint32) {
		t.Helper()
		must(t, f.g.handleLikeEquipCode(f.c, &protobuf.CS_17605{
			Shareid: proto.Uint32(shareID), Shipgroup: proto.Uint32(group),
		}))
	}
	// Unknown code / wrong group refused.
	like(999999, f.group)
	like(id, 999999)
	like(id, f.group)
	like(id, f.group) // once a day
	rows, err = f.g.DB.ListRecentEquipCodes(t.Context(), db.ListRecentEquipCodesParams{
		LikedSince: 0, GroupID: f.group, SharedSince: 0, MaxRows: 10,
	})
	must(t, err)
	if rows[0].Likes != 1 {
		t.Fatalf("likes %d, want 1", rows[0].Likes)
	}
	report := func(shareID, group, typ uint32) {
		t.Helper()
		must(t, f.g.handleReportEquipCode(f.c, &protobuf.CS_17607{
			Shareid: proto.Uint32(shareID), Shipgroup: proto.Uint32(group), ReportType: proto.Uint32(typ),
		}))
	}
	report(id, f.group, 999999)
	report(999999, f.group, equipCodeReportNonsense)
	report(id, 999999, equipCodeReportNonsense)
	report(id, f.group, equipCodeReportNonsense)
	report(id, f.group, equipCodeReportOutdated)
	rows, err = f.g.DB.ListRecentEquipCodes(t.Context(), db.ListRecentEquipCodesParams{
		LikedSince: 0, GroupID: f.group, SharedSince: 0, MaxRows: 10,
	})
	must(t, err)
	if rows[0].Reports != 1 {
		t.Fatalf("reports %d, want 1 (latest per commander)", rows[0].Reports)
	}
}
