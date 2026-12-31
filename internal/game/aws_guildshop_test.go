package game

import (
	"bytes"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func guildShopReply(t *testing.T, g *Game, id, kind uint32) *protobuf.SC_60034 {
	t.Helper()
	client := &connection.Client{CommanderID: id}
	must(t, g.handleGuildShop(client, &protobuf.CS_60033{Type: proto.Uint32(kind)}))
	buffer := reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes()
	reader := bytes.NewReader(buffer)
	for reader.Len() > 0 {
		frame, err := protocol.ReadFrame(reader)
		must(t, err)
		if protocol.ParseHeader(frame).ID == 60034 {
			reply := new(protobuf.SC_60034)
			must(t, proto.Unmarshal(frame[protocol.HeaderSize:], reply))
			return reply
		}
	}
	t.Fatal("missing SC_60034")
	return nil
}

func TestGuildShopEmptyRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, player, _ := fullManualFixture(t)
		monday := time.Date(2026, 12, 7, 0, 0, 0, 0, gamedata.Zone())
		for _, tc := range []struct {
			at   time.Time
			wait time.Duration
		}{
			{monday.Add(-30 * time.Second), 30 * time.Second},
			{monday, time.Minute},
			{monday.AddDate(0, 0, 4).Add(-time.Second), time.Second},
			{monday.AddDate(0, 0, 4), time.Minute},
		} {
			time.Sleep(time.Until(tc.at))
			for _, kind := range []uint32{guildShopGet, guildShopAutoRefresh} {
				reply := guildShopReply(t, g, player.ID, kind)
				info := reply.GetInfo()
				if reply.GetResult() != 0 || len(info.GetGoodList()) != 0 || int64(info.GetNextRefreshTime()) != tc.at.Add(tc.wait).Unix() {
					t.Fatalf("empty shop at %s, kind %d: %v", tc.at, kind, reply)
				}
			}
		}
		if _, err := g.DB.GetGuildShop(t.Context(), player.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("empty shop persisted a stock: %v", err)
		}
	})
}

func TestGuildShopMembershipAndLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, p, _ := fullManualFixture(t)
		ctx, id := t.Context(), p.ID
		client := &connection.Client{CommanderID: id}
		monday := time.Date(2026, 12, 7, 0, 0, 0, 0, gamedata.Zone())
		time.Sleep(time.Until(monday))
		friday := monday.AddDate(0, 0, 4)
		guild, err := g.DB.CreateGuild(ctx, db.CreateGuildParams{Name: "Store", Policy: 1, Faction: 1, Manifesto: "x", CreatedAt: 1})
		must(t, err)
		join := func() {
			t.Helper()
			must(t, g.DB.AddGuildMember(ctx, db.AddGuildMemberParams{CommanderID: id, GuildID: guild, Duty: guildDutyOrdinary, JoinTime: uint32(time.Now().Unix())}))
		}
		must(t, g.DB.AddResource(ctx, db.AddResourceParams{CommanderID: id, ResourceID: ResourceGuildCoin, Amount: 500}))
		check := func(remaining, refreshes, funds uint32) {
			t.Helper()
			reply := guildShopReply(t, g, id, guildShopAutoRefresh)
			info := reply.GetInfo()
			if reply.GetResult() != 0 || len(info.GetGoodList()) != 10 || int64(info.GetNextRefreshTime()) != friday.Unix() || info.GetRefreshCount() != refreshes {
				t.Fatalf("member stock: %v", reply)
			}
			first := info.GetGoodList()[0]
			if first.GetId() != 113 || first.GetIndex() != 1 || first.GetCount() != remaining || resourceAmount(t, g, id, ResourceGuildCoin) != funds {
				t.Fatalf("expected %d left and %d coins, got %v and %d", remaining, funds, first, resourceAmount(t, g, id, ResourceGuildCoin))
			}
		}
		buy := func(count uint32) {
			t.Helper()
			must(t, g.handleGuildShopPurchase(client, &protobuf.CS_60035{
				Goodsid: proto.Uint32(113), Index: proto.Uint32(1),
				Selected: []*protobuf.GUILD_SHOP_INFO{{Id: proto.Uint32(17004), Count: proto.Uint32(count)}},
			}))
		}
		empty := guildShopReply(t, g, id, guildShopGet)
		join()
		time.Sleep(time.Until(time.Unix(int64(empty.GetInfo().GetNextRefreshTime()), 0)))
		check(5, 0, 500)
		buy(5)
		buy(1)
		check(0, 0, 200)
		must(t, g.handleQuitGuild(client, &protobuf.CS_60018{Id: proto.Uint32(guild)}))
		if info := guildShopReply(t, g, id, guildShopGet).GetInfo(); len(info.GetGoodList()) != 0 || int64(info.GetNextRefreshTime()) != time.Now().Add(time.Minute).Unix() {
			t.Fatalf("after leaving: %v", info)
		}
		if guildShopReply(t, g, id, guildShopManualRefresh).GetResult() == 0 {
			t.Fatal("paid refresh outside the guild succeeded")
		}
		buy(1)
		time.Sleep(24*time.Hour + time.Second)
		join()
		check(0, 0, 200)
		if msItem(t, g, id, 17004) != 5 {
			t.Fatal("limit or membership change altered the delivered items")
		}
		manualSQL(t, g, "CREATE TRIGGER fail_shop BEFORE UPDATE ON commander_guild_shops BEGIN SELECT RAISE(ABORT,'shop rollback'); END")
		err = g.handleGuildShop(client, &protobuf.CS_60033{Type: proto.Uint32(guildShopManualRefresh)})
		manualSQL(t, g, "DROP TRIGGER fail_shop")
		if err == nil || !strings.Contains(err.Error(), "shop rollback") {
			t.Fatalf("failed reset: %v", err)
		}
		check(0, 0, 200)
		if guildShopReply(t, g, id, guildShopManualRefresh).GetResult() != 0 || guildShopReply(t, g, id, guildShopManualRefresh).GetResult() == 0 {
			t.Fatal("expected one paid refresh per stock")
		}
		check(5, 1, 150)
	})
}
