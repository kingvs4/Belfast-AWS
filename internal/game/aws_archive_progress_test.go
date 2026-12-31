package game

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func saveArchiveClears(t *testing.T, g *Game, commander, archive uint32, kept bossRushState) {
	t.Helper()
	data, err := json.Marshal(kept)
	must(t, err)
	must(t, g.DB.SaveActivity(t.Context(), db.SaveActivityParams{
		CommanderID: commander, ActivityID: archive, StrData1: string(data),
	}))
}

func checkArchiveRecord(t *testing.T, g *Game, commander, archive, progress uint32, ok bool) {
	t.Helper()
	client := &connection.Client{CommanderID: commander}
	pp143Record(t, g, client, archive, progress)
	reader := bytes.NewReader(reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes())
	// Task updates can be queued ahead of the reply on a loaded server.
	var reply *protobuf.SC_11217
	for reader.Len() > 0 {
		frame, err := protocol.ReadFrame(reader)
		must(t, err)
		if protocol.ParseHeader(frame).ID != 11217 {
			continue
		}
		if reply != nil {
			t.Fatal("duplicate SC_11217")
		}
		reply = new(protobuf.SC_11217)
		must(t, proto.Unmarshal(frame[protocol.HeaderSize:], reply))
	}
	if reply == nil {
		t.Fatal("missing SC_11217")
	}
	if (reply.GetResult() == 0) != ok {
		t.Fatalf("activity %d progress %d result %d", archive, progress, reply.GetResult())
	}
}

func TestArchiveProgressLegacy(t *testing.T) {
	g, c, _ := pp143Fixture(t)
	id := c.CommanderID
	// Old progress may predate series history. List 4 is shared with other features.
	for _, row := range []db.AddActivityKeyValueParams{
		{CommanderID: id, ActivityID: pmArchive, ListKey: 4, Value: 9},
		{CommanderID: id, ActivityID: pmArchive, ListKey: 4, ItemKey: 1, Value: 200},
		{CommanderID: id, ActivityID: pmMini, ListKey: 4, Value: 66},
	} {
		must(t, g.DB.AddActivityKeyValue(t.Context(), row))
	}
	checkArchiveRecord(t, g, id, pmArchive, 9, true)
	checkArchiveRecord(t, g, id, pmArchive, 33, false)
	pp143Want(t, g, c, "legacy", pmArchive, 9)
	saveArchiveClears(t, g, id, pmArchive, bossRushState{Pass: []uint32{1001001}, Multi: []uint32{1002003}})
	for _, value := range []uint32{0, 10, 32, 34, 66, 100, ^uint32(0)} {
		checkArchiveRecord(t, g, id, pmArchive, value, false)
	}
	checkArchiveRecord(t, g, id, pmArchive, 33, true)
	checkArchiveRecord(t, g, id, pmArchive2, 100, false)
	pp143Want(t, g, c, "first settled series", pmArchive, 33)
	saveArchiveClears(t, g, id, pmArchive, bossRushState{Pass: []uint32{1001001}, Multi: []uint32{1001002}})
	manualSQL(t, g, `CREATE TRIGGER reject_progress BEFORE UPDATE ON commander_activity_key_values
		BEGIN SELECT RAISE(ABORT, 'progress write'); END`)
	err := g.handleRecordPermanentProgress(c, &protobuf.CS_11216{ActId: proto.Uint32(pmArchive), Progress: proto.Uint32(66)})
	if err == nil || refused(err) {
		t.Fatalf("expected database failure: %v", err)
	}
	pp143Want(t, g, c, "rollback", pmArchive, 33)
	manualSQL(t, g, "DROP TRIGGER reject_progress")
	checkArchiveRecord(t, g, id, pmArchive, 66, true)
	checkArchiveRecord(t, g, id, pmArchive, 66, true)
	pp143Want(t, g, c, "retry", pmArchive, 66)
}

func TestArchiveProgressAfterSettlement(t *testing.T) {
	f := newBossRushFixture(t)
	g, c, id := f.g, f.client, f.player.ID
	must(t, g.DB.SaveRemasterState(t.Context(), db.SaveRemasterStateParams{CommanderID: id, Tickets: 10}))
	const series = 1001001
	fleet := &protobuf.GROUPINFO_P11{Id: proto.Uint32(series * 10), ShipList: f.surface[:1]}
	edit := func(groups []*protobuf.GROUPINFO_P11, want []uint32) {
		t.Helper()
		must(t, g.handleEditActivityFleet(c, &protobuf.CS_11204{ActivityId: proto.Uint32(pmArchive), GroupList: groups}))
		fleets, err := bossRushFleets(t.Context(), g.DB.Queries, id, pmArchive, fleet.GetId())
		must(t, err)
		if !slices.Equal(fleets[0], want) {
			t.Fatalf("archive fleet %v, want %v", fleets[0], want)
		}
	}
	edit([]*protobuf.GROUPINFO_P11{fleet}, nil)
	pmStart(t, g, c, pmArchive)
	edit([]*protobuf.GROUPINFO_P11{fleet}, fleet.GetShipList())
	must(t, g.handleActivityOperation(c, &protobuf.CS_11202{
		ActivityId: proto.Uint32(pmArchive), Cmd: proto.Uint32(1), Arg1: proto.Uint32(series), ArgList: []uint32{series * 10},
	}))
	if run := f.run(t); run == nil || run.series != series {
		t.Fatalf("archive start: %+v", run)
	}
	wantArchiveTickets(t, g, id, 9)
	expedition := brExpeditions(t, series)[0]
	f.begin(t, expedition, f.surface[0])
	f.finish(t, expedition, scoreS, f.surface[0])
	checkArchiveRecord(t, g, id, pmArchive, 33, false)
	must(t, g.handleActivityOperation(c, &protobuf.CS_11202{ActivityId: proto.Uint32(pmArchive), Cmd: proto.Uint32(2)}))
	wantArchiveTickets(t, g, id, 9)
	checkArchiveRecord(t, g, id, pmArchive, 33, true)
	checkArchiveRecord(t, g, id, pmArchive, 66, false)
	pp143Want(t, g, c, "claimed", pmArchive, 33)
	saveArchiveClears(t, g, id, pmArchive, bossRushState{Pass: []uint32{series}, Multi: []uint32{1001002}})
	checkArchiveRecord(t, g, id, pmArchive, 66, true)
	pmEnd(t, g, c, pmArchive, permanentStop)
	pmStart(t, g, c, pmArchive2)
	edit(nil, fleet.GetShipList())
	pp143Want(t, g, c, "switched", pmArchive, 66)
	pmEnd(t, g, c, pmArchive2, permanentStop)
	pmStart(t, g, c, pmArchive)
	info := activityPTInfo(t, g, f.player, pmArchive)
	if !slices.Equal(info.GetData2List(), []uint32{series}) || !slices.Equal(info.GetData3List(), []uint32{1001002}) {
		t.Fatalf("reopened: single=%v multi=%v", info.GetData2List(), info.GetData3List())
	}
	checkArchiveRecord(t, g, id, pmArchive, 100, false)
	pp143Want(t, g, c, "resume", pmArchive, 66)
}
