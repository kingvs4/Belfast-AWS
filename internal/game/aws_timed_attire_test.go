package game

import (
	"bytes"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func checkAttireApply(t *testing.T, g *Game, commander, kind, id uint32, success bool) {
	t.Helper()
	c := &connection.Client{CommanderID: commander}
	must(t, g.handleAttireApply(c, &protobuf.CS_11005{Type: proto.Uint32(kind), Id: proto.Uint32(id)}))
	buffer := reflect.ValueOf(c).Elem().FieldByName("writeBuffer").Bytes()
	frame, err := protocol.ReadFrame(bytes.NewReader(buffer))
	must(t, err)
	var reply protobuf.SC_11006
	must(t, proto.Unmarshal(frame[protocol.HeaderSize:], &reply))
	if protocol.ParseHeader(frame).ID != 11006 || (reply.GetResult() == 0) != success {
		t.Fatalf("apply %d/%d: result %d, want success=%v", kind, id, reply.GetResult(), success)
	}
}

func TestTimedAttireLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, p, _ := fullManualFixture(t)
		ctx := t.Context()
		const frame = 300
		const period = 30 * 24 * time.Hour
		start := time.Now()
		grant := func(kind uint32) {
			t.Helper()
			_, err := g.GrantCosmetics(ctx, p.ID, []*protobuf.DROPINFO{dropInfo(kind, frame, 1)})
			must(t, err)
		}
		check := func(icon, chat uint32, icons, chats int) {
			t.Helper()
			info, err := g.playerInfo(ctx, p, nil)
			must(t, err)
			if len(info.GetIconFrameList()) != icons || len(info.GetChatFrameList()) != chats ||
				info.GetDisplay().GetIconFrame() != icon || info.GetDisplay().GetChatFrame() != chat {
				t.Fatalf("login at %v: %v %v %v", time.Now(), info.GetDisplay(), info.GetIconFrameList(), info.GetChatFrameList())
			}
			look, err := g.AdminGetLook(ctx, p.ID)
			must(t, err)
			if look.IconFrame != icon || look.ChatFrame != chat || slices.Contains(look.IconFrames, frame) != (icons == 1) || slices.Contains(look.ChatFrames, frame) != (chats == 1) {
				t.Fatalf("admin look: %+v", look)
			}
			archive, err := g.AdminArchiveFrames(ctx, p.ID)
			must(t, err)
			if len(archive) != icons+chats {
				t.Fatalf("archive: %+v", archive)
			}
		}
		grant(dropTypeIconFrame)
		grant(dropTypeChatFrame)
		checkAttireApply(t, g, p.ID, attireTypeIconFrame, frame, true)
		checkAttireApply(t, g, p.ID, attireTypeChatFrame, frame, true)
		time.Sleep(24 * time.Hour)
		_, err := g.AddArchiveFrame(ctx, p.ID, dropTypeIconFrame, frame)
		must(t, err)
		check(frame, frame, 1, 1)
		owned, err := attireFrames(ctx, g.DB.Queries, p.ID)
		must(t, err)
		if int64(owned.icons[0].GetTime()) != start.Add(2*period).Unix() || int64(owned.chats[0].GetTime()) != start.Add(period).Unix() {
			t.Fatalf("renewal: icons=%v chats=%v", owned.icons, owned.chats)
		}
		time.Sleep(time.Until(start.Add(period - time.Second)))
		check(frame, frame, 1, 1)
		time.Sleep(time.Second)
		check(frame, 0, 1, 0)
		checkAttireApply(t, g, p.ID, attireTypeChatFrame, frame, false)
		if _, err := g.WearArchiveFrame(ctx, p.ID, dropTypeChatFrame, frame); err == nil {
			t.Fatal("wore expired chat frame")
		}
		time.Sleep(2 * time.Hour)
		grant(dropTypeChatFrame)
		check(frame, 0, 1, 1)
		owned, err = attireFrames(ctx, g.DB.Queries, p.ID)
		must(t, err)
		if int64(owned.chats[0].GetTime()) != time.Now().Add(period).Unix() {
			t.Fatalf("regrant: %v", owned.chats)
		}
		checkAttireApply(t, g, p.ID, attireTypeChatFrame, frame, true)
		time.Sleep(time.Until(start.Add(2 * period)))
		check(0, frame, 0, 1)
		checkAttireApply(t, g, p.ID, attireTypeIconFrame, frame, false)
		_, err = g.RemoveArchiveFrame(ctx, p.ID, dropTypeChatFrame, frame)
		must(t, err)
		grant(dropTypeChatFrame)
		check(0, 0, 0, 1)
	})
}

func TestTimedAttireLegacyAndRollback(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	const id = 301
	must(t, g.DB.AddAttireFrame(ctx, db.AddAttireFrameParams{CommanderID: p.ID, DropType: dropTypeIconFrame, FrameID: id}))
	_, err := g.AddArchiveFrame(ctx, p.ID, dropTypeIconFrame, id)
	must(t, err)
	checkAttireApply(t, g, p.ID, attireTypeIconFrame, id, true)
	manualSQL(t, g, `CREATE TRIGGER prevent_expiry BEFORE INSERT ON attire_frame_expiry
		BEGIN SELECT RAISE(ABORT, 'expiry interrupted'); END`)
	_, err = g.AddArchiveFrame(ctx, p.ID, dropTypeChatFrame, id)
	if err == nil || !strings.Contains(err.Error(), "expiry interrupted") {
		t.Fatalf("expiry write: %v", err)
	}
	checkAttireApply(t, g, p.ID, attireTypeChatFrame, id, false)
	manualSQL(t, g, "DROP TRIGGER prevent_expiry")
	_, err = g.AddArchiveFrame(ctx, p.ID, dropTypeChatFrame, id)
	must(t, err)
	owned, err := attireFrames(ctx, g.DB.Queries, p.ID)
	must(t, err)
	if len(owned.icons) != 1 || owned.icons[0].GetTime() != math.MaxUint32 || len(owned.chats) != 1 || int64(owned.chats[0].GetTime()) <= time.Now().Unix() {
		t.Fatalf("old and new: %v %v", owned.icons, owned.chats)
	}
	end, err := g.DB.GetAttireFrameEnd(ctx, db.GetAttireFrameEndParams{CommanderID: p.ID, DropType: dropTypeIconFrame, FrameID: id})
	must(t, err)
	if end != 0 {
		t.Fatalf("permanent grant changed to %d", end)
	}
}
