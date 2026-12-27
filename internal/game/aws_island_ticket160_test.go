package game

import (
	"maps"
	"math"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func ticket160Rows(t *testing.T) (uint32, uint32) {
	t.Helper()
	var first uint32
	for _, id := range slices.Sorted(maps.Keys(islandOrderTicketTime)) {
		row := islandTickets[id]
		if row.ExpirationType != 1 || row.Duration < 2 || islandOrderTicketTime[id].SpeedupTime < 2 {
			continue
		}
		if first == 0 {
			first = id
		} else if islandOrderTicketTime[id].SpeedupTime != islandOrderTicketTime[first].SpeedupTime {
			return first, id
		}
	}
	t.Fatal("need tickets with two different durations")
	return 0, 0
}

func ticket160(id, end, count uint32) *protobuf.PB_SPEEDUP_TICKET {
	return &protobuf.PB_SPEEDUP_TICKET{
		Key: &protobuf.PB_SPEEDUP_KEY{SpeedId: proto.Uint32(id), EndTime: proto.Uint32(end)},
		Num: proto.Uint32(count),
	}
}

func TestIslandTicket160Count(t *testing.T) {
	g, c := il150Fixture(t)
	id, _ := ticket160Rows(t)
	now := serverNow()
	end := islandTickets[id].end(now)
	s := is146Island(t, g, c)
	s.private().SpeedTickets = []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, 3)}
	before := proto.Clone(s.private())
	// Split lines for a single key must still be checked against the same stock.
	for _, n := range []uint32{3, math.MaxUint32} {
		seconds, err := s.spendTickets([]*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, n), ticket160(id, end, 2)}, now)
		if err != ErrNotEnough || seconds != 0 || !proto.Equal(before, s.private()) {
			t.Fatalf("over-stock batch changed inventory: seconds=%d err=%v left=%v", seconds, err, s.private().SpeedTickets)
		}
	}
}

func TestIslandTicket160Seconds(t *testing.T) {
	g, c := il150Fixture(t)
	id, _ := ticket160Rows(t)
	now := serverNow()
	end := islandTickets[id].end(now)
	limit := uint32(math.MaxUint32) / islandOrderTicketTime[id].SpeedupTime
	s := is146Island(t, g, c)
	// A synthetic large stock isolates duration arithmetic from the balance check.
	s.private().SpeedTickets = []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, limit+1)}
	before := proto.Clone(s.private())
	for _, batch := range [][]*protobuf.PB_SPEEDUP_TICKET{
		{ticket160(id, end, limit+1)},
		{ticket160(id, end, limit), ticket160(id, end, 1)},
	} {
		seconds, err := s.spendTickets(batch, now)
		if err == nil || seconds != 0 || !proto.Equal(before, s.private()) {
			t.Fatalf("unrepresentable duration consumed tickets: seconds=%d err=%v left=%v", seconds, err, s.private().SpeedTickets)
		}
	}
	seconds, err := s.spendTickets([]*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, limit)}, now)
	must(t, err)
	if seconds != limit*islandOrderTicketTime[id].SpeedupTime || len(s.private().SpeedTickets) != 1 || s.private().SpeedTickets[0].GetNum() != 1 {
		t.Fatalf("last representable duration: seconds=%d left=%v", seconds, s.private().SpeedTickets)
	}
	// Each batch alone fits. The sum across two expiry keys does not.
	s.private().SpeedTickets = []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, limit), ticket160(id, end-1, 1)}
	before = proto.Clone(s.private())
	seconds, err = s.spendTickets([]*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, limit), ticket160(id, end-1, 1)}, now)
	if err == nil || seconds != 0 || !proto.Equal(before, s.private()) {
		t.Fatalf("combined duration: seconds=%d err=%v", seconds, err)
	}
}

func stock160(t *testing.T, s *islandState, want ...*protobuf.PB_SPEEDUP_TICKET) {
	t.Helper()
	got := s.private().SpeedTickets
	if !slices.EqualFunc(got, want, func(a, b *protobuf.PB_SPEEDUP_TICKET) bool { return proto.Equal(a, b) }) {
		t.Fatalf("tickets %v, want %v", got, want)
	}
}

func TestIslandTicket160Batch(t *testing.T) {
	g, c := il150Fixture(t)
	a, b := ticket160Rows(t)
	now := serverNow()
	end, other := islandTickets[a].end(now), islandTickets[b].end(now)
	stale := uint32(now.Unix() - 1)
	refresh := uint32(now.Add(12 * time.Hour).Unix())
	stock := []*protobuf.PB_SPEEDUP_TICKET{ticket160(a, end, 3), ticket160(a, end-1, 2), ticket160(b, other, 2), ticket160(b, stale, 1)}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.private().SpeedTickets = stock
		s.orders().ShipRefresh = proto.Uint32(refresh)
		return nil
	})
	use := func(batch ...*protobuf.PB_SPEEDUP_TICKET) {
		t.Helper()
		must(t, g.handleIslandTicketUse(c, &protobuf.CS_21423{Type: proto.Uint32(islandTicketShipReload), TargetId: proto.Uint32(0), Tickets: batch}))
	}
	check := func(want uint32, tickets ...*protobuf.PB_SPEEDUP_TICKET) {
		t.Helper()
		s := is146Island(t, g, c)
		stock160(t, s, tickets...)
		if got := s.orders().GetShipRefresh(); got != want {
			t.Fatalf("refresh=%d want %d", got, want)
		}
	}
	for _, bad := range []*protobuf.PB_SPEEDUP_TICKET{ticket160(b, stale, 1), ticket160(b, other, 0), ticket160(b, other, 3), ticket160(a, end-2, 1), ticket160(a, end, math.MaxUint32)} {
		use(ticket160(a, end, 2), bad)
		check(refresh, stock...)
	}
	use(ticket160(a, end, 1), ticket160(b, other, 1), ticket160(a, end, 2))
	delta := 3*islandOrderTicketTime[a].SpeedupTime + islandOrderTicketTime[b].SpeedupTime
	check(refresh-delta, stock[1], ticket160(b, other, 1), stock[3])
}

func TestIslandTicket160Expired(t *testing.T) {
	g, c := il150Fixture(t)
	a, b := ticket160Rows(t)
	now := serverNow()
	old := uint32(now.Unix() - 1)
	stock := []*protobuf.PB_SPEEDUP_TICKET{ticket160(a, old, 1), ticket160(a, old-1, 2), ticket160(b, old, 3), ticket160(a, islandTickets[a].end(now), 4), ticket160(b, 0, 5)}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error { s.private().SpeedTickets = stock; return nil })
	req := &protobuf.CS_21425{TicketKeys: []*protobuf.PB_SPEEDUP_KEY{stock[0].Key, stock[3].Key, stock[4].Key}}
	for i := 0; i < 2; i++ {
		must(t, g.handleIslandTicketRemoveExpired(c, req))
		stock160(t, is146Island(t, g, c), stock[1:]...)
	}
}

func TestIslandTicket160Orders(t *testing.T) {
	g, c := il150Fixture(t)
	id, _ := ticket160Rows(t)
	now := serverNow()
	end, step := islandTickets[id].end(now), islandOrderTicketTime[id].SpeedupTime
	var order, ship, restaurant uint32
	for _, k := range sortedKeys(islandOrderSlots) {
		switch islandOrderSlots[k].Type {
		case islandOrderListCommon:
			if order == 0 {
				order = k
			}
		case islandOrderListShip:
			if ship == 0 {
				ship = k
			}
		}
	}
	for _, k := range sortedKeys(islandRestaurants) {
		if islandRestaurants[k].OpeningTime > 0 {
			restaurant = k
			break
		}
	}
	if order == 0 || ship == 0 || restaurant == 0 {
		t.Fatal("missing ticket targets")
	}
	ready := uint32(now.Unix()) + step
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.private().SpeedTickets = []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, 5)}
		s.setOrderSlot(s.newCommonOrder(order, now, time.Duration(step)*time.Second))
		s.orders().ShipSlotList = []*protobuf.PB_ISLAND_ORDER_SHIP_SLOT{protocol.FillRequired(&protobuf.PB_ISLAND_ORDER_SHIP_SLOT{Id: proto.Uint32(ship), State: proto.Uint32(islandShipSlotSubmited), GetTime: proto.Uint32(ready)})}
		s.public().TradeSys.TradeList = []*protobuf.PB_ISLAND_TRADE{protocol.FillRequired(&protobuf.PB_ISLAND_TRADE{Id: proto.Uint32(restaurant), Lv: proto.Uint32(1), EndTime: proto.Uint32(ready)})}
		return nil
	})
	use := func(kind, target uint32) {
		t.Helper()
		must(t, g.handleIslandTicketUse(c, &protobuf.CS_21423{Type: proto.Uint32(kind), TargetId: proto.Uint32(target), Tickets: []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, 1)}}))
	}
	check := func(left, common, sailing, trade uint32) {
		t.Helper()
		s := is146Island(t, g, c)
		stock160(t, s, ticket160(id, end, left))
		if s.speedUp(order) != common || s.speedUp(ship) != sailing || s.restaurant(restaurant).GetSpeedTime() != trade {
			t.Fatalf("unexpected order speeds: %v %v", s.orders().SpeedList, s.restaurant(restaurant))
		}
	}
	use(islandTicketAppoint, order)
	use(islandTicketShipReload, 0)
	check(5, 0, 0, 0)
	use(islandTicketOrder, order)
	use(islandTicketOrder, order)
	check(4, step, 0, 0)
	use(islandTicketShipOrder, ship)
	use(islandTicketShipOrder, ship)
	check(3, step, step, 0)
	use(islandTicketManage, restaurant)
	use(islandTicketManage, restaurant)
	check(2, step, step, step)
}

func TestIslandTicket160Appoint(t *testing.T) {
	g, c := il150Fixture(t)
	id, _ := ticket160Rows(t)
	now := serverNow()
	end, step := islandTickets[id].end(now), islandOrderTicketTime[id].SpeedupTime
	var area, place, formula, ship uint32
	for _, key := range sortedKeys(productionSlots) {
		slot := productionSlots[key]
		if slot.Type != productionSlotDelegation {
			continue
		}
		for _, f := range productionSlotFormulas(slot) {
			if productionFormulas[f].ProductionLimit >= 3 {
				area, place, formula = key, slot.Place, f
				break
			}
		}
		if area != 0 {
			break
		}
	}
	for _, key := range sortedKeys(islandShipConfigs) {
		if key != 0 && key != islandNpcShipID {
			ship = key
			break
		}
	}
	if ship == 0 || area == 0 {
		t.Fatal("need a delegation slot and island character")
	}
	// First round is over, second still has ample time; avoid depending on
	// the exact second between storing the appointment and using a ticket.
	start := uint32(now.Unix()) - step*2
	lengths := []uint32{step, step * 4, step * 2}
	finish := start + step*7
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.private().SpeedTickets = []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, 3)}
		build := s.building(place)
		if build == nil {
			build = islandNewBuilding(place)
			s.public().BuildList = append(s.public().BuildList, build)
		}
		if appointArea(build, area) == nil {
			build.AppointList = append(build.AppointList, newAppointArea(area))
		}
		build.ShipAppointList = []*protobuf.PB_ISLAND_SHIP_APPOINT{protocol.FillRequired(&protobuf.PB_ISLAND_SHIP_APPOINT{Id: proto.Uint32(area), ShipId: proto.Uint32(ship), FormulaId: proto.Uint32(formula), MaxTimes: proto.Uint32(3), StartTime: proto.Uint32(start), CostTimeList: lengths})}
		actor := newIslandShip(ship, islandShipConfigs[ship], now)
		actor.RecoverTime = proto.Uint32(finish)
		s.public().ShipSys.ShipList = []*protobuf.PB_ISLAND_SHIP{actor}
		return nil
	})
	use := func(target, n uint32) {
		t.Helper()
		must(t, g.handleIslandTicketUseAppoint(c, &protobuf.CS_21427{AreaId: proto.Uint32(target), Tickets: []*protobuf.PB_SPEEDUP_TICKET{ticket160(id, end, n)}}))
	}
	check := func(used uint32) {
		t.Helper()
		s := is146Island(t, g, c)
		stock160(t, s, ticket160(id, end, 3-used))
		a := shipAppoint(s.building(place), area)
		want := []uint32{step, step * (4 - used), step * 2}
		if !slices.Equal(a.GetCostTimeList(), want) || a.GetSpeedTime() != step*used || s.islandShip(ship).GetRecoverTime() != finish-step*used {
			t.Fatalf("appointment %v recovery %d, want %v", a, s.islandShip(ship).GetRecoverTime(), want)
		}
	}
	use(0, 1)
	use(area, 4)
	check(0)
	use(area, 1)
	check(1)
	use(area, 1)
	check(2)
}
