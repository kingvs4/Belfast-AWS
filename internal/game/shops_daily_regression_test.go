package game

import (
	"bytes"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
	"google.golang.org/protobuf/proto"
)

// Read the buffered reply without opening a listener or a real connection.
// This helper only reads the buffer after the synchronous handler returns.
func streetReply(t *testing.T, game *Game, commander uint32) *protobuf.SHOPPINGSTREET {
	t.Helper()
	client := &connection.Client{CommanderID: commander}
	if err := game.handleShopStreet(client, &protobuf.CS_22101{}); err != nil {
		t.Fatal(err)
	}
	buffer := reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes()
	frame, err := protocol.ReadFrame(bytes.NewReader(buffer))
	if err != nil {
		t.Fatal(err)
	}
	if protocol.ParseHeader(frame).ID != 22102 || frame[2] != 0 {
		t.Fatalf("unexpected shop reply frame: %v", frame[:protocol.HeaderSize])
	}
	var reply protobuf.SC_22102
	if err := proto.Unmarshal(frame[protocol.HeaderSize:], &reply); err != nil {
		t.Fatal(err)
	}
	return reply.GetStreet()
}

func streetReplyIDs(street *protobuf.SHOPPINGSTREET) []uint32 {
	var ids []uint32
	for _, goods := range street.GetGoodsList() {
		ids = append(ids, goods.GetGoodsId())
	}
	return ids
}

// Keep this regression compatible with the old implementation: it must fail
// because the real handler repeats yesterday's stock, not because an API moved.
func TestStreetDailyRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		game, players := plainFixture(t, 39001)
		if err := loadShopData(); err != nil {
			t.Fatal(err)
		}
		first := streetReply(t, game, players[0].ID)
		second := streetReply(t, game, players[0].ID)
		if !proto.Equal(first, second) || len(first.GetGoodsList()) != 10 {
			t.Fatalf("same-day replies differ or do not contain 10 goods: %v / %v", first, second)
		}
		time.Sleep(24 * time.Hour) // virtual clock only; no wall-clock wait
		next := streetReply(t, game, players[0].ID)
		oldIDs, newIDs := streetReplyIDs(first), streetReplyIDs(next)
		slices.Sort(oldIDs)
		slices.Sort(newIDs)
		if slices.Equal(oldIDs, newIDs) {
			t.Fatalf("server day changed but stock did not: %v", newIDs)
		}
		if len(newIDs) != 10 || len(slices.Compact(newIDs)) != 10 {
			t.Fatalf("next day must have 10 distinct goods: %v", newIDs)
		}
	})
}
