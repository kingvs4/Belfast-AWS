package game

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

type restaurant161 struct {
	g                      *Game
	c                      *connection.Client
	id, post, extra, actor uint32
	a, b, third            uint32
}

func fixture161(t *testing.T) restaurant161 {
	t.Helper()
	g, c := il150Fixture(t)
	r := restaurant161{g: g, c: c}
	for _, id := range sortedKeys(islandRestaurants) {
		cfg := islandRestaurants[id]
		d := cfg.dishes()
		if cfg.AbilityID == 0 || cfg.OpeningNumber != 1 || cfg.OpeningTime == 0 || len(cfg.AssistantSlot) != 2 || len(d) < 3 {
			continue
		}
		p, q := cfg.AssistantSlot[0], cfg.AssistantSlot[1]
		if islandAssistants[p].UnlockType == 0 && islandAssistants[q].UnlockType != 0 && dishPrice(d[0], 1) > 0 && dishPrice(d[1], 1) > 0 {
			r.id, r.post, r.extra = id, p, q
			r.a, r.b, r.third = d[0], d[1], d[2]
			break
		}
	}
	for _, id := range sortedKeys(islandShipConfigs) {
		if id != 0 && id != islandNpcShipID {
			r.actor = id
			break
		}
	}
	if r.id == 0 || r.actor == 0 {
		t.Fatal("need a once-daily restaurant with a locked post and a character")
	}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		now := serverNow()
		s.public().AbilityList = []uint32{islandRestaurants[r.id].AbilityID}
		s.public().ShipSys.ShipList = []*protobuf.PB_ISLAND_SHIP{newIslandShip(r.actor, islandShipConfigs[r.actor], now)}
		s.addIslandItem(r.a, 4)
		s.addIslandItem(r.b, 4)
		s.addIslandItem(r.third, 1)
		_, err := islandOrdersUpdate(s, now)
		return err
	})
	trade := is146Island(t, g, c).restaurant(r.id)
	if trade.GetLv() != 1 || len(trade.GetPostList()) != 1 || trade.PostList[0].GetPostId() != r.post {
		t.Fatalf("restaurant after unlock: %v", trade)
	}
	return r
}

func post161(id, actor uint32) *protobuf.PB_TRADE_POST {
	return &protobuf.PB_TRADE_POST{PostId: proto.Uint32(id), ShipId: proto.Uint32(actor)}
}

func food161(id, n uint32) *protobuf.PB_TRADE_FOOD {
	return &protobuf.PB_TRADE_FOOD{FoodId: proto.Uint32(id), Num: proto.Uint32(n)}
}

func (r restaurant161) request() *protobuf.CS_21418 {
	return &protobuf.CS_21418{
		TradeId:  proto.Uint32(r.id),
		PostList: []*protobuf.PB_TRADE_POST{post161(r.post, r.actor)},
		FoodList: []*protobuf.PB_TRADE_FOOD{food161(r.a, 4), food161(r.b, 4)},
		Presell:  protocol.FillRequired(&protobuf.PB_TRADE_PRESELL{TradeId: proto.Uint32(r.id), SellNumMin: proto.Uint32(4), SellNumMax: proto.Uint32(4)}),
	}
}

func (r restaurant161) unchanged(t *testing.T, label string, before *islandState) {
	t.Helper()
	s := is146Island(t, r.g, r.c)
	if !proto.Equal(before.public().TradeSys, s.public().TradeSys) || !sameItems(is146Items(before), is146Items(s)) {
		t.Fatalf("%s changed saved trade or stock: openings=%d dishes=%d/%d posts=%v", label, s.openedToday(r.id), s.islandItemCount(r.a), s.islandItemCount(r.b), s.restaurant(r.id).PostList)
	}
}

func (r restaurant161) reject(t *testing.T, label string, req *protobuf.CS_21418) {
	t.Helper()
	before := is146Island(t, r.g, r.c)
	must(t, r.g.handleIslandRestaurantOpen(r.c, req))
	r.unchanged(t, label, before)
}

func TestIslandRestaurant161NoStaff(t *testing.T) {
	r := fixture161(t)
	req := r.request()
	req.PostList = nil
	r.reject(t, "no posts", req)
	req.PostList = []*protobuf.PB_TRADE_POST{post161(r.post, 0)}
	r.reject(t, "empty post", req)
}

func TestIslandRestaurant161RepeatedPost(t *testing.T) {
	r := fixture161(t)
	req := r.request()
	req.PostList = append(req.PostList, post161(r.post, 0))
	r.reject(t, "overwritten post", req)
	req.PostList[0], req.PostList[1] = req.PostList[1], req.PostList[0]
	r.reject(t, "repeated post", req)
}

func TestIslandRestaurant161Guards(t *testing.T) {
	r := fixture161(t)
	req := r.request()
	req.PostList = []*protobuf.PB_TRADE_POST{post161(r.extra, r.actor)}
	r.reject(t, "locked post", req)
	req.PostList = []*protobuf.PB_TRADE_POST{post161(r.post, r.actor+1)}
	r.reject(t, "unowned assistant", req)
	req = r.request()
	req.TradeId = proto.Uint32(0)
	r.reject(t, "unknown restaurant", req)
	req = r.request()
	for name, foods := range map[string][]*protobuf.PB_TRADE_FOOD{
		"empty":             nil,
		"zero":              {food161(r.a, 0)},
		"not on menu":       {food161(islandItemFunds, 1)},
		"duplicate dish":    {food161(r.a, 1), food161(r.a, 1)},
		"too many shelves":  {food161(r.a, 1), food161(r.b, 1), food161(r.third, 1)},
		"short second dish": {food161(r.a, 1), food161(r.b, 5)},
	} {
		req.FoodList = foods
		r.reject(t, name, req)
	}
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.public().AbilityList = append(s.public().AbilityList, islandAssistants[r.extra].UnlockType)
		_, err := islandOrdersUpdate(s, serverNow())
		return err
	})
	req = r.request()
	req.PostList = append(req.PostList, post161(r.extra, r.actor))
	r.reject(t, "same assistant twice", req)
	req.PostList[1] = post161(r.extra, 0)
	must(t, r.g.handleIslandRestaurantOpen(r.c, req))
	trade := is146Island(t, r.g, r.c).restaurant(r.id)
	if trade.GetEndTime() == 0 || len(trade.PostList) != 2 || trade.PostList[0].GetShipId() != r.actor || trade.PostList[1].GetShipId() != 0 {
		t.Fatalf("one staffed and one vacant post: %v", trade)
	}
}

func (r restaurant161) close(t *testing.T) {
	t.Helper()
	must(t, r.g.handleIslandRestaurantClose(r.c, &protobuf.CS_21420{TradeId: proto.Uint32(r.id)}))
}

func TestIslandRestaurant161Settlement(t *testing.T) {
	r := fixture161(t)
	var threshold, event, bonus uint32
	for _, pair := range islandManageRanks[1].LevelUpExp {
		if len(pair) == 2 && pair[0] == r.id {
			threshold = pair[1]
		}
	}
	for _, key := range sortedKeys(islandManageEvents) {
		e := islandManageEvents[key].EventEffect
		if len(e) == 1 && len(e[0]) == 2 && e[0][1] == 1 && e[0][0] > 0 {
			event, bonus = key, e[0][0]
			break
		}
	}
	unit := func(dish uint32) uint32 {
		return islandOrderItems[dish].OrderPrice * islandSetInt("island_manage_price_coefficient") / 100
	}
	first, second := 2*unit(r.a), 2*unit(r.b)
	first += first * bonus / 100
	money := first + second
	if threshold <= money || bonus == 0 || first == 2*unit(r.a) {
		t.Fatal("need a reachable rank and a single-dish event")
	}
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		sys := s.public().TradeSys
		sys.TodayEvent, sys.TodayTrade = proto.Uint32(event), proto.Uint32(r.id)
		sys.Effect = []*protobuf.PB_EVENT_EFFECT{{FoodId: proto.Uint32(r.a), AddPer: proto.Uint32(bonus)}}
		s.restaurant(r.id).TotalSell = proto.Uint32(threshold - money)
		return nil
	})
	initial := is146Island(t, r.g, r.c)
	funds := initial.islandItemCount(islandItemFunds)
	req := r.request()
	duration := islandRestaurants[r.id].OpeningTime
	earliest := uint32(serverNow().Unix()) + duration
	must(t, r.g.handleIslandRestaurantOpen(r.c, req))
	s := is146Island(t, r.g, r.c)
	tr := s.restaurant(r.id)
	if tr.GetEndTime() < earliest || tr.GetEndTime() > uint32(serverNow().Unix())+duration || tr.GetSpeedTime() != 0 ||
		s.openedToday(r.id) != 1 || s.islandItemCount(r.a) != 0 || s.islandItemCount(r.b) != 0 || s.islandItemCount(islandItemFunds) != funds ||
		len(s.public().TradeSys.PresellList) != 1 || !proto.Equal(s.public().TradeSys.PresellList[0], req.Presell) {
		t.Fatalf("opening: %v items %v", s.public().TradeSys, is146Items(s))
	}
	if len(tr.SellList) != 2 || len(tr.RestList) != 2 {
		t.Fatalf("stock split: %v", tr)
	}
	for i, dish := range []uint32{r.a, r.b} {
		sale := tr.SellList[i]
		if sale.GetFoodId() != dish || sale.GetNum() != 2 || sale.GetSellMoney() != []uint32{first, second}[i] || !proto.Equal(tr.RestList[i], food161(dish, 2)) {
			t.Fatalf("dish %d: %v", dish, tr)
		}
	}
	r.close(t)
	r.unchanged(t, "early close", s)
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.restaurant(r.id).SpeedTime = proto.Uint32(duration)
		return nil
	})
	r.close(t)
	s = is146Island(t, r.g, r.c)
	tr = s.restaurant(r.id)
	if s.islandItemCount(islandItemFunds) != funds+money || s.islandItemCount(r.a) != 2 || s.islandItemCount(r.b) != 2 ||
		tr.GetTotalSell() != threshold || tr.GetLv() != 2 || tr.GetEndTime() != 0 || tr.GetSpeedTime() != 0 || len(tr.SellList)+len(tr.RestList) != 0 ||
		len(tr.PostList) != 1 || tr.PostList[0].GetShipId() != 0 || len(s.public().TradeSys.PresellList) != 0 || s.openedToday(r.id) != 1 {
		t.Fatalf("settlement: %v items %v", s.public().TradeSys, is146Items(s))
	}
	r.close(t)
	r.unchanged(t, "duplicate settlement", s)
	req.FoodList = []*protobuf.PB_TRADE_FOOD{food161(r.a, 1)}
	r.reject(t, "already opened today", req)
}

func TestIslandRestaurant161NewDay(t *testing.T) {
	r := fixture161(t)
	req := r.request()
	req.FoodList = []*protobuf.PB_TRADE_FOOD{food161(r.a, 1)}
	req.Presell.SellNumMin, req.Presell.SellNumMax = proto.Uint32(1), proto.Uint32(1)
	must(t, r.g.handleIslandRestaurantOpen(r.c, req))
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		var extra islandOrderExtra
		_, err := s.getExtra(islandOrderExtraKey, &extra)
		if err != nil {
			return err
		}
		yesterday := startOfDay(serverNow()).AddDate(0, 0, -1).Unix()
		extra.Day, extra.EventDay = yesterday, yesterday
		return s.setExtra(islandOrderExtraKey, extra)
	})
	// Daily openings reset without discarding the previous day's unsettled sale.
	must(t, r.g.handleIslandRestaurantOpen(r.c, req))
	s := is146Island(t, r.g, r.c)
	tr := s.restaurant(r.id)
	if s.openedToday(r.id) != 0 || s.islandItemCount(r.a) != 3 || tr.GetEndTime() == 0 || len(tr.SellList) != 1 || s.public().TradeSys.GetTodayEvent() == 0 {
		t.Fatalf("rollover: %v", s.public().TradeSys)
	}
	want := s.islandItemCount(islandItemFunds) + tr.SellList[0].GetSellMoney()
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.restaurant(r.id).EndTime = proto.Uint32(uint32(serverNow().Unix()) - 1)
		return nil
	})
	r.close(t)
	must(t, r.g.handleIslandRestaurantOpen(r.c, req))
	s = is146Island(t, r.g, r.c)
	if s.openedToday(r.id) != 1 || s.restaurant(r.id).GetEndTime() == 0 || s.islandItemCount(r.a) != 2 || s.islandItemCount(islandItemFunds) != want {
		t.Fatalf("new day: %v items %v", s.public().TradeSys, is146Items(s))
	}
}
