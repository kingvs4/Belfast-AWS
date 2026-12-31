package game

import (
	"bytes"
	"reflect"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func TestCNVoteRewardChatFrame(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	claimChat := func(success bool) {
		t.Helper()
		client := &connection.Client{CommanderID: p.ID}
		must(t, g.handleActivityOperation(client, awardReq(51167, 1, 4)))
		reader := bytes.NewReader(reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes())
		for reader.Len() > 0 {
			frame, err := protocol.ReadFrame(reader)
			must(t, err)
			if protocol.ParseHeader(frame).ID != 11203 {
				continue
			}
			var reply protobuf.SC_11203
			must(t, proto.Unmarshal(frame[protocol.HeaderSize:], &reply))
			var want [][3]uint32
			if success {
				want = [][3]uint32{{15, 613, 1}}
			}
			if (reply.GetResult() == 0) != success || !slices.Equal(dropsOf(reply.GetAwardList()), want) {
				t.Fatalf("vote milestone: %v", &reply)
			}
			return
		}
		t.Fatal("missing SC_11203")
	}
	cr128Give(t, g, p.ID, 66134, 3)
	claimChat(false)
	checkAttireApply(t, g, p.ID, attireTypeChatFrame, 613, false)
	cr128Give(t, g, p.ID, 66134, 4)
	claimChat(true)
	claimChat(false)
	checkAttireApply(t, g, p.ID, attireTypeChatFrame, 613, true)
	checkAttireApply(t, g, p.ID, attireTypeIconFrame, 613, false)
	info, err := g.playerInfo(t.Context(), p, nil)
	must(t, err)
	frames := info.GetChatFrameList()
	if len(frames) != 1 || frames[0].GetId() != 613 || frames[0].GetTime() != 0 || info.GetDisplay().GetChatFrame() != 613 {
		t.Fatalf("SC_11003: %v %v", info.GetDisplay(), frames)
	}
}

func TestCNRewardFrameLegacy(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	catalog := ArchiveFrameCatalog()
	if !slices.Contains(catalog[ArchiveChatFrame], 613) || !slices.Contains(catalog[ArchiveIconFrame], 616) {
		t.Fatal("missing reward frame in catalog")
	}
	// A claim already persisted before the template was imported.
	must(t, g.DB.AddAttireFrame(ctx, db.AddAttireFrameParams{CommanderID: p.ID, DropType: dropTypeChatFrame, FrameID: 613}))
	checkAttireApply(t, g, p.ID, attireTypeChatFrame, 613, true)
	checkAttireApply(t, g, p.ID, attireTypeIconFrame, 616, false)
	_, err := g.GrantCosmetics(ctx, p.ID, []*protobuf.DROPINFO{dropInfo(dropTypeIconFrame, 616, 1)})
	must(t, err)
	checkAttireApply(t, g, p.ID, attireTypeIconFrame, 616, true)
	info, err := g.playerInfo(ctx, p, nil)
	must(t, err)
	icons := info.GetIconFrameList()
	if len(icons) != 1 || icons[0].GetId() != 616 || icons[0].GetTime() != 0 || info.GetDisplay().GetIconFrame() != 616 || info.GetDisplay().GetChatFrame() != 613 {
		t.Fatalf("SC_11003: %v %v", info.GetDisplay(), icons)
	}
}
