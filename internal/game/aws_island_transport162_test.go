package game

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Check the persisted transport slots, offers and warehouse, not the reply.
type transport162 struct {
	g             *Game
	c             *connection.Client
	slot, ability uint32
}

func fixture162(t *testing.T) transport162 {
	t.Helper()
	g, c := il150Fixture(t)
	r := transport162{g: g, c: c}
	for _, key := range sortedKeys(islandOrderAbilities) {
		a := islandOrderAbilities[key]
		cfg := islandOrderSlots[a.Effect]
		if a.Type == islandAbilityOrderSlot && cfg.Type == islandOrderListShip && len(cfg.UnlockCost) == 1 && len(cfg.UnlockCost[0]) == 2 && cfg.UnlockCost[0][1] == 0 {
			r.slot, r.ability = a.Effect, key
			break
		}
	}
	if r.slot == 0 || islandSetInt("island_shiporder_list_quantity") < 2 {
		t.Fatal("need free transport slot with ability and multiple offers")
	}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.public().AbilityList = nil
		_, err := islandOrdersUpdate(s, serverNow())
		return err
	})
	return r
}

func (r transport162) read(t *testing.T) *islandState {
	t.Helper()
	return is146Island(t, r.g, r.c)
}

func (r transport162) op(t *testing.T, kind uint32) {
	t.Helper()
	must(t, r.g.handleIslandShipOrderOp(r.c, &protobuf.CS_21408{Type: proto.Uint32(kind), ShipSlotId: proto.Uint32(r.slot)}))
}

func (r transport162) unlock(t *testing.T) {
	t.Helper()
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.public().AbilityList = append(s.public().AbilityList, r.ability)
		return nil
	})
	r.op(t, islandShipOpUnlock)
	if r.read(t).shipSlot(r.slot) == nil {
		t.Fatal("slot not unlocked")
	}
}

func (r transport162) unchanged(t *testing.T, label string, before *islandState) {
	t.Helper()
	after := r.read(t)
	a, b := before.orders(), after.orders()
	eq := func(x, y *protobuf.PB_SHIP_ORDER_APPOINT) bool { return proto.Equal(x, y) }
	if !sameItems(is146Items(before), is146Items(after)) || !proto.Equal(before.shipSlot(r.slot), after.shipSlot(r.slot)) ||
		len(a.ShipSlotList) != len(b.ShipSlotList) || a.GetShipRefresh() != b.GetShipRefresh() ||
		!slices.EqualFunc(a.AppointList, b.AppointList, eq) || before.speedUp(r.slot) != after.speedUp(r.slot) {
		t.Fatalf("%s changed transport or stock: %v %v", label, b.ShipSlotList, is146Items(after))
	}
}

func offers162(t *testing.T, s *islandState, prev uint32) uint32 {
	t.Helper()
	list := s.orders().AppointList
	if len(list) != int(islandSetInt("island_shiporder_list_quantity")) {
		t.Fatalf("offer count %d", len(list))
	}
	for _, v := range list {
		if v.GetId() <= prev || len(v.Cost) == 0 || len(v.Reward) == 0 || v.GetViewTime() > uint32(serverNow().Unix()) {
			t.Fatalf("invalid offer after %d: %v", prev, v)
		}
		prev = v.GetId()
	}
	return prev
}

func TestIslandTransport162Unlock(t *testing.T) {
	r := fixture162(t)
	initial := r.read(t)
	r.op(t, islandShipOpUnlock)
	r.unchanged(t, "missing ability", initial)
	r.unlock(t)
	s := r.read(t)
	slot := s.shipSlot(r.slot)
	if !sameItems(is146Items(s), is146Items(initial)) || len(s.orders().ShipSlotList) != 1 ||
		slot.GetState() != islandShipSlotWaiting || slot.GetGetTime() != 0 || len(slot.Cost) == 0 || len(slot.Reward) == 0 || slot.GetLoadTime() == 0 {
		t.Fatalf("bad new slot: %v", slot)
	}
	offers162(t, s, 0)
	r.op(t, islandShipOpUnlock)
	r.unchanged(t, "already unlocked", s)
	r.op(t, islandShipOpGetAward)
	r.unchanged(t, "not sailing", s)
}

func (r transport162) load(t *testing.T, ids ...uint32) {
	t.Helper()
	must(t, r.g.handleIslandShipOrderLoad(r.c, &protobuf.CS_21416{ShipSlotId: proto.Uint32(r.slot), ItemId: ids}))
}

func cargo162(id, n uint32) *protobuf.PB_ISLAND_ITEM {
	return &protobuf.PB_ISLAND_ITEM{Id: proto.Uint32(id), Num: proto.Uint32(n)}
}

// Choose eligible materials but fix the quantities to separate the two loads.
func (r transport162) cargo(t *testing.T) (uint32, uint32, uint32) {
	t.Helper()
	r.unlock(t)
	_, pool := r.read(t).orderItemPool()
	if len(pool) < 3 {
		t.Fatal("need three distinct trade items")
	}
	a, b, prize := pool[0], pool[1], pool[2]
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.private().ItemList = []*protobuf.PB_ISLAND_ITEM{cargo162(a, 4), cargo162(b, 3)}
		s.fillShipSlot(s.shipSlot(r.slot), []*protobuf.PB_ISLAND_ITEM{cargo162(a, 4), cargo162(b, 4)}, []*protobuf.PB_ISLAND_ITEM{cargo162(prize, 2)})
		return nil
	})
	return a, b, prize
}

func TestIslandTransport162Sail(t *testing.T) {
	r := fixture162(t)
	a, b, prize := r.cargo(t)
	var coef []uint32
	must(t, islandSetList("order_ship_award_coefficient", &coef))
	if len(coef) != 3 || coef[0] != islandItemFunds {
		t.Fatal("need a transport funds coefficient")
	}
	pay := func(id uint32) uint32 { return islandOrderItems[id].OrderPrice * 4 * coef[1] / 100 }
	s := r.read(t)
	for _, ids := range [][]uint32{nil, {a, a}, {a, prize}, {a, b}} {
		r.load(t, ids...)
		r.unchanged(t, "invalid or short batch", s)
	}
	r.load(t, a)
	s = r.read(t)
	slot := s.shipSlot(r.slot)
	if slot.Cost[0].GetState() != islandShipLoaded || slot.Cost[1].GetState() != 0 || slot.GetState() != islandShipSlotWaiting ||
		slot.GetGetTime() != 0 || slot.GetFinishNum() != 0 || s.islandItemCount(a) != 0 || s.islandItemCount(b) != 3 || s.islandItemCount(islandItemFunds) != pay(a) {
		t.Fatalf("partly loaded: %v %v", slot, is146Items(s))
	}
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.addIslandItem(a, 4)
		s.addIslandItem(b, 1)
		return nil
	})
	s = r.read(t)
	r.load(t, a)
	r.unchanged(t, "already loaded", s)
	start := serverNow()
	r.load(t, b)
	s = r.read(t)
	slot = s.shipSlot(r.slot)
	end := serverNow()
	if slot.GetState() != islandShipSlotSubmited || slot.Cost[1].GetState() != islandShipLoaded || slot.GetFinishNum() != 1 ||
		slot.GetGetTime() < uint32(start.Unix())+slot.GetLoadTime() || slot.GetGetTime() > uint32(end.Unix())+slot.GetLoadTime() ||
		slot.GetAutoTime() < nextShipRefresh(start) || slot.GetAutoTime() > nextShipRefresh(end) ||
		s.islandItemCount(a) != 4 || s.islandItemCount(b) != 0 || s.islandItemCount(islandItemFunds) != pay(a)+pay(b) || s.islandItemCount(prize) != 0 {
		t.Fatalf("sailed: %v %v", slot, is146Items(s))
	}
	r.op(t, islandShipOpGetAward)
	r.unchanged(t, "not back yet", s)
	r.exchange(t, s.orders().AppointList[0].GetId())
	r.unchanged(t, "exchange while sailing", s)
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.addSpeedUp(r.slot, slot.GetLoadTime())
		return nil
	})
	r.op(t, islandShipOpGetAward)
	s = r.read(t)
	fresh := s.shipSlot(r.slot)
	if s.islandItemCount(prize) != 2 || s.speedUp(r.slot) != 0 || fresh.GetState() != islandShipSlotWaiting || fresh.GetGetTime() != 0 ||
		fresh.GetFinishNum() != 1 || fresh.GetAutoTime() != slot.GetAutoTime() || len(fresh.Cost) == 0 || fresh.Cost[0].GetState() != 0 {
		t.Fatalf("collected: %v %v", fresh, is146Items(s))
	}
	r.op(t, islandShipOpGetAward)
	r.unchanged(t, "second collection", s)
}

func TestIslandTransport162Refresh(t *testing.T) {
	r := fixture162(t)
	reset := func(id uint32) {
		t.Helper()
		must(t, r.g.handleIslandShipOrderReset(r.c, &protobuf.CS_21429{SlotId: proto.Uint32(id)}))
	}
	s := r.read(t)
	reset(0)
	r.unchanged(t, "no slots", s)
	r.unlock(t)
	s = r.read(t)
	reset(r.slot)
	r.unchanged(t, "unsupported single reset", s)
	last := offers162(t, s, 0)
	now := uint32(serverNow().Unix())
	reset(0)
	after := r.read(t)
	last = offers162(t, after, last)
	cd := islandSetInt("island_shiporder_refresh_cd")
	if !proto.Equal(after.shipSlot(r.slot), s.shipSlot(r.slot)) || after.orders().GetShipRefresh() < now+cd || after.orders().GetShipRefresh() > uint32(serverNow().Unix())+cd {
		t.Fatalf("refresh time %d", after.orders().GetShipRefresh())
	}
	reset(0)
	r.unchanged(t, "cooldown", after)
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		s.orders().ShipRefresh = proto.Uint32(uint32(serverNow().Unix()) - 1)
		return nil
	})
	reset(0)
	offers162(t, r.read(t), last)
}

func (r transport162) exchange(t *testing.T, id uint32) {
	t.Helper()
	must(t, r.g.handleIslandShipOrderExchange(r.c, &protobuf.CS_21431{SlotId: proto.Uint32(r.slot), AppointId: proto.Uint32(id)}))
}

func TestIslandTransport162Exchange(t *testing.T) {
	r := fixture162(t)
	r.unlock(t)
	s := r.read(t)
	r.exchange(t, 0)
	r.unchanged(t, "unknown offer", s)
	check := func(s *islandState, used uint32) {
		t.Helper()
		offer := s.orders().AppointList[1]
		r.exchange(t, offer.GetId())
		after := r.read(t)
		slot := after.shipSlot(r.slot)
		list := after.orders().AppointList
		if len(list) != len(s.orders().AppointList) || !proto.Equal(list[0], s.orders().AppointList[0]) || list[1].GetId() <= s.orders().AppointList[len(list)-1].GetId() ||
			slot.GetFinishNum() != used || slot.GetGetTime() != 0 || slot.GetState() != islandShipSlotWaiting ||
			len(slot.Cost) != len(offer.Cost) || !slices.EqualFunc(slot.Reward, offer.Reward, func(x, y *protobuf.PB_ISLAND_ITEM) bool { return proto.Equal(x, y) }) ||
			!sameItems(is146Items(s), is146Items(after)) {
			t.Fatalf("exchange for %v: %v", offer, slot)
		}
		for i, x := range offer.Cost {
			load := slot.Cost[i]
			if load.GetId() != x.GetId() || load.GetNum() != x.GetNum() || load.GetState() != 0 {
				t.Fatalf("replacement load: %v", load)
			}
		}
		r.exchange(t, offer.GetId())
		r.unchanged(t, "used offer", after)
	}
	check(s, 0)
	is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
		_, pool := s.orderItemPool()
		if len(pool) < 2 {
			t.Fatal("need two loads")
		}
		s.fillShipSlot(s.shipSlot(r.slot), []*protobuf.PB_ISLAND_ITEM{cargo162(pool[0], 1), cargo162(pool[1], 1)}, s.shipSlot(r.slot).Reward)
		s.shipSlot(r.slot).Cost[0].State = proto.Uint32(islandShipLoaded)
		return nil
	})
	check(r.read(t), 1)
}

func TestIslandTransport162Window(t *testing.T) {
	r := fixture162(t)
	a, _, _ := r.cargo(t)
	var points []uint32
	must(t, islandSetList("island_shiporder_refresh", &points))
	if len(points) < 2 || points[0] == 0 {
		t.Fatal("need scheduled transport windows")
	}
	day := startOfDay(serverNow())
	at := day.Add(time.Duration(points[0]) * time.Second)
	last := day.Add(time.Duration(points[len(points)-1]) * time.Second)
	if nextShipRefresh(at.Add(-time.Second)) != uint32(at.Unix()) || nextShipRefresh(at) != uint32(day.Unix())+points[1] ||
		nextShipRefresh(at.Add(time.Second)) != uint32(day.Unix())+points[1] || nextShipRefresh(last) != uint32(nextDay(day).Unix())+points[0] {
		t.Fatal("refresh must be strictly after the reference time")
	}
	set := func(when uint32) {
		t.Helper()
		is146Edit(t, r.g, r.c, func(_ *Tx, s *islandState) error {
			slot := s.shipSlot(r.slot)
			slot.FinishNum = proto.Uint32(islandSetInt("island_shiporder_limit"))
			slot.AutoTime = proto.Uint32(when)
			return nil
		})
	}
	set(uint32(serverNow().Unix()) + 3600)
	s := r.read(t)
	r.load(t, a)
	r.unchanged(t, "sailing limit", s)
	set(uint32(serverNow().Unix()) - 1)
	r.load(t, a)
	if s := r.read(t); s.islandItemCount(a) != 0 || s.shipSlot(r.slot).Cost[0].GetState() != islandShipLoaded {
		t.Fatal("refresh did not release limit")
	}
}
