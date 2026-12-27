package game

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// CN 2026-01-08: from island level 41 the request stays at the level-40
// price, but the displayed order level and reward continue to advance.
const demand163 = 40

// Limit the random pool to three cheap, eligible rows. Each request can
// still draw one to three distinct items, without exhausting its choices.
func pool163(t *testing.T, s *islandState) {
	t.Helper()
	original := islandOrderItems
	_, pool := s.orderItemPool()
	sample := map[uint32]islandOrderItemConfig{}
	for _, id := range pool {
		row := original[id]
		if row.OrderPrice > 0 && row.OrderPrice <= 12 && row.TechID == 0 {
			sample[id] = row
			if len(sample) == 3 {
				break
			}
		}
	}
	if len(sample) != 3 {
		t.Fatal("need three cheap raw materials")
	}
	t.Cleanup(func() { islandOrderItems = original })
	islandOrderItems = sample
}

func quantity163(t *testing.T, label string, items []*protobuf.PB_ISLAND_ITEM, value uint32) {
	t.Helper()
	if len(items) == 0 || len(items) > 3 {
		t.Fatalf("%s: missing or excessive materials %v", label, items)
	}
	share := value / uint32(len(items))
	for _, item := range items {
		price := islandOrderItems[item.GetId()].OrderPrice
		if price == 0 || item.GetNum() != (share+price/2)/price {
			t.Fatalf("%s: budget %d share %d price %d actual %v", label, value, share, price, items)
		}
	}
}

func slot163(t *testing.T, kind uint32) uint32 {
	t.Helper()
	for _, id := range sortedKeys(islandOrderSlots) {
		if islandOrderSlots[id].Type == kind {
			return id
		}
	}
	t.Fatal("missing order slot")
	return 0
}

func TestIslandOrder163Common(t *testing.T) {
	g, c := il150Fixture(t)
	s := is146Island(t, g, c)
	pool163(t, s)
	id := slot163(t, islandOrderListCommon)
	for _, level := range []uint32{1, demand163, demand163 + 1, islandOrderMaxLevel} {
		s.public().Level = proto.Uint32(level)
		baseline := islandOrderPrices[min(level, demand163)]
		for _, row := range []struct {
			kind  uint32
			award []uint32
		}{
			{islandTendencyCommon, baseline.Common},
			{islandTendencyEasy, baseline.Easy},
			{islandTendencyHard, baseline.Hard},
		} {
			s.orders().DailySelect = proto.Uint32(row.kind)
			slot := s.newCommonOrder(id, serverNow(), 0)
			if slot.GetOrderLv() != level || slot.GetCurSelect() != row.kind {
				t.Fatalf("level %d tendency %d: %v", level, row.kind, slot)
			}
			quantity163(t, "common", slot.Cost, row.award[1]*islandSetInt("order_award_coefficient")/100)
		}
	}
}

func TestIslandOrder163Urgent(t *testing.T) {
	g, c := il150Fixture(t)
	s := is146Island(t, g, c)
	pool163(t, s)
	level := uint32(demand163 + 1)
	s.public().Level = proto.Uint32(level)
	slot := s.newUrgentOrder(slot163(t, islandOrderListUrgent), serverNow())
	quantity163(t, "urgent", slot.Cost, islandOrderPrices[demand163].Special[1]*islandSetInt("order_award_coefficient")/100)
	if slot.GetOrderLv() != level {
		t.Fatalf("urgent payment level: %d", slot.GetOrderLv())
	}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.public().Level = proto.Uint32(level)
		s.setOrderSlot(slot)
		s.private().ItemList = nil
		for _, item := range slot.Cost {
			s.addIslandItem(item.GetId(), item.GetNum())
		}
		return nil
	})
	collect := func() {
		t.Helper()
		must(t, g.handleIslandOrderSubmitUrgent(c, &protobuf.CS_21405{SlotId: slot.Id}))
	}
	collect()
	s = is146Island(t, g, c)
	if s.orderSlot(slot.GetId()) != nil || s.islandItemCount(islandItemFunds) != islandOrderPrices[level].Special[1] || s.orders().GetTimeSlotNum() != 1 {
		t.Fatalf("urgent settlement: %v %v", s.orders(), is146Items(s))
	}
	collect()
	if next := is146Island(t, g, c); !sameItems(is146Items(s), is146Items(next)) || next.orders().GetTimeSlotNum() != 1 {
		t.Fatal("duplicate urgent award")
	}
}

func TestIslandOrder163Transport(t *testing.T) {
	g, c := il150Fixture(t)
	s := is146Island(t, g, c)
	pool163(t, s)
	for _, level := range []uint32{1, demand163, demand163 + 1, islandOrderMaxLevel} {
		s.public().Level = proto.Uint32(level)
		cost, reward := s.newShipGoods()
		quantity163(t, "transport request", cost, islandOrderPrices[min(level, demand163)].Common[1])
		quantity163(t, "transport reward", reward, islandOrderPrices[level].Common[1])
	}
}

func TestIslandOrder163Settlement(t *testing.T) {
	g, c := il150Fixture(t)
	s := is146Island(t, g, c)
	pool163(t, s)
	id := slot163(t, islandOrderListCommon)
	level := uint32(demand163 + 1)
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.public().Level = proto.Uint32(level)
		s.orders().DailySelect = proto.Uint32(islandTendencyCommon)
		s.private().ItemList = nil
		slot := s.newCommonOrder(id, serverNow(), 0)
		s.setOrderSlot(slot)
		for _, item := range slot.Cost {
			s.addIslandItem(item.GetId(), item.GetNum())
		}
		return nil
	})
	before := is146Island(t, g, c)
	selectType := func(kind uint32) {
		t.Helper()
		must(t, g.handleIslandOrderTendency(c, &protobuf.CS_21410{Type: proto.Uint32(kind)}))
	}
	selectType(islandTendencyHard)
	selectType(islandTendencyHard + 1)
	s = is146Island(t, g, c)
	if s.orders().GetDailySelect() != islandTendencyHard || !proto.Equal(before.orderSlot(id), s.orderSlot(id)) {
		t.Fatal("changing difficulty should only affect future orders")
	}
	submit := func() {
		t.Helper()
		must(t, g.handleIslandOrderSubmit(c, &protobuf.CS_21401{SlotId: proto.Uint32(id)}))
	}
	submit()
	s = is146Island(t, g, c)
	next := s.orderSlot(id)
	award := islandOrderPrices[level].Common
	if s.islandItemCount(islandItemFunds) != award[1] || s.public().GetExp() != before.public().GetExp()+award[0] ||
		s.orders().GetDailySlotNum() != 1 || next.GetOrderLv() != level || next.GetCurSelect() != islandTendencyHard {
		t.Fatalf("settled: %v %v", next, is146Items(s))
	}
	for _, item := range before.orderSlot(id).Cost {
		if s.islandItemCount(item.GetId()) != 0 {
			t.Fatalf("old material not consumed: %v", item)
		}
	}
	quantity163(t, "next hard order", next.Cost, islandOrderPrices[demand163].Hard[1]*islandSetInt("order_award_coefficient")/100)
	submit()
	if last := is146Island(t, g, c); !sameItems(is146Items(s), is146Items(last)) || last.orders().GetDailySlotNum() != 1 {
		t.Fatal("early second settlement")
	}
}
