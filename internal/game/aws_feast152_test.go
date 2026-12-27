package game

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// The game package cannot read Client's reply buffer. Check the saved party,
// costs, rewards and task counters instead, including after refused requests.
type feast152 struct {
	g        *Game
	c        *connection.Client
	key      db.GetFeastRefreshTimeParams
	guest    partyInvitationConfig
	regular  []uint32 // one more than the daily draw size
	resource uint32
	awards   [3]uint32
}

func feast152Fixture(t *testing.T) *feast152 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	f := &feast152{g: g, c: &connection.Client{CommanderID: player.ID}}
	var cfg activityConfig
	for _, id := range slices.Sorted(maps.Keys(activityConfigs)) {
		if activityConfigs[id].Type == activityTypeFeast {
			cfg = activityConfigs[id]
			break
		}
	}
	var raw []json.RawMessage
	must(t, json.Unmarshal(cfg.ConfigData, &raw))
	if len(raw) < 3 {
		t.Fatalf("incomplete feast %d", cfg.ID)
	}
	var size int
	must(t, json.Unmarshal(raw[0], &size))
	invited := map[uint32]bool{}
	for _, id := range gamedata.IDs(raw[2]) {
		row := partyInvitations[id]
		invited[row.GroupID] = true
		if f.guest.GroupID == 0 && archiveGroups[row.GroupID] && len(row.InvitationID) == 3 && len(row.GiftID) == 3 {
			f.guest = row
		}
	}
	for _, id := range slices.Sorted(maps.Keys(archiveGroups)) {
		if archiveGroups[id] && !invited[id] {
			f.regular = append(f.regular, id)
			if len(f.regular) == size+1 {
				break
			}
		}
	}
	drops := gamedata.IDs(raw[1])
	if size < 2 || len(f.regular) != size+1 || f.guest.GroupID == 0 || len(drops) != 3 {
		t.Fatalf("no usable party or drops for feast %d", cfg.ID)
	}
	// Read the displayed awards independently of feastSettings.drop.
	for i, drop := range drops {
		for _, task := range taskConfigs {
			if task.Award != drop || len(task.awards) == 0 {
				continue
			}
			a := task.awards[0]
			if len(task.awards) != 1 || len(a) != 3 || a[0] != dropTypeResource || (f.resource != 0 && f.resource != a[1]) || (f.awards[i] != 0 && f.awards[i] != a[2]) {
				t.Fatalf("ambiguous feast award %d: %v", drop, task.awards)
			}
			f.resource, f.awards[i] = a[1], a[2]
		}
		if f.awards[i] == 0 {
			t.Fatalf("missing feast award %d", drop)
		}
	}
	f.key = db.GetFeastRefreshTimeParams{CommanderID: player.ID, ActivityID: cfg.ID}
	openForTest(t, cfg.ID)
	t.Logf("feast %d guest %d, size %d, resource %d awards %v", cfg.ID, f.guest.GroupID, size, f.resource, f.awards)
	return f
}

type feast152State struct {
	refresh     int64
	ships       []db.CommanderFeastShip
	invitations []db.CommanderFeastInvitation
	bag         []db.CommanderActivityKeyValue
	points      uint32
	counters    map[taskCounterKey]uint32
}

func (f *feast152) read(t *testing.T) feast152State {
	t.Helper()
	ctx, q := t.Context(), f.g.DB.Queries
	refresh, err := q.GetFeastRefreshTime(ctx, f.key)
	if errors.Is(err, sql.ErrNoRows) {
		refresh = -1
	} else {
		must(t, err)
	}
	ships, err := q.ListFeastShips(ctx, db.ListFeastShipsParams(f.key))
	must(t, err)
	inv, err := q.ListFeastInvitations(ctx, db.ListFeastInvitationsParams(f.key))
	must(t, err)
	bag, err := q.ListActivityKeyValues(ctx, f.c.CommanderID)
	must(t, err)
	counters, err := listTaskCounters(ctx, q, f.c.CommanderID)
	must(t, err)
	return feast152State{refresh, ships, inv, bag, resourceAmount(t, f.g, f.c.CommanderID, f.resource), counters}
}

func (f *feast152) unchanged(t *testing.T, why string, fn func()) {
	t.Helper()
	before := f.read(t)
	fn()
	if after := f.read(t); !reflect.DeepEqual(before, after) {
		t.Fatalf("%s changed feast: %+v -> %+v", why, before, after)
	}
}

func (f *feast152) seed(t *testing.T) {
	t.Helper()
	ctx, q := t.Context(), f.g.DB.Queries
	must(t, q.SetFeastRefreshTime(ctx, db.SetFeastRefreshTimeParams{CommanderID: f.c.CommanderID, ActivityID: f.key.ActivityID, RefreshTime: startOfDay(time.Now()).AddDate(0, 0, -1).Unix()}))
	for _, id := range []uint32{f.guest.GroupID, f.regular[len(f.regular)-1]} {
		must(t, q.SaveFeastShip(ctx, db.SaveFeastShipParams{CommanderID: f.c.CommanderID, ActivityID: f.key.ActivityID, GroupID: id, SpeechBubble: 1}))
	}
	must(t, q.SaveFeastInvitation(ctx, db.SaveFeastInvitationParams{CommanderID: f.c.CommanderID, ActivityID: f.key.ActivityID, GroupID: f.guest.GroupID, State: feastInvitationGiven, Gift: feastGiftGiven}))
}

func (f *feast152) draw(t *testing.T, groups ...uint32) {
	t.Helper()
	must(t, f.g.handleFeastRandomShips(f.c, &protobuf.CS_26158{ActId: proto.Uint32(f.key.ActivityID), ShipGroupId: groups}))
}

func TestFeast152Data(t *testing.T) {
	f := feast152Fixture(t)
	id := f.key.ActivityID
	get := func() { must(t, f.g.handleFeastData(f.c, &protobuf.CS_26156{ActId: proto.Uint32(id)})) }
	f.unchanged(t, "first read", get)
	f.seed(t)
	f.unchanged(t, "existing party", get)
	saved := f.read(t)
	roles, err := feastShips(t.Context(), f.g.DB.Queries, f.c.CommanderID, id)
	must(t, err)
	if len(roles) != len(saved.ships) {
		t.Fatalf("roles: %v", roles)
	}
	for i, ship := range saved.ships {
		if roles[i].GetTid() != ship.GroupID || roles[i].GetBubble() != ship.Bubble || roles[i].GetSpeechBubble() != ship.SpeechBubble {
			t.Fatalf("role %v, want %+v", roles[i], ship)
		}
	}
	cfg := activityConfigs[id]
	cfg.Time = gamedata.Window{}
	activityConfigs[id] = cfg
	f.unchanged(t, "closed read", get)
	f.unchanged(t, "closed draw", func() { f.draw(t, f.regular[0]) })
	cfg.Time = gamedata.Window{Always: true}
	cfg.Type = activityTypeVirtualBag
	activityConfigs[id] = cfg
	f.unchanged(t, "not a feast", func() { f.draw(t, f.regular[0]) })
}

func TestFeast152RandomShips(t *testing.T) {
	f := feast152Fixture(t)
	f.seed(t)
	if archiveGroups[0] {
		t.Fatal("need an unknown group")
	}
	for _, tc := range []struct {
		name   string
		groups []uint32
	}{
		{"over capacity", f.regular}, {"invited", []uint32{f.guest.GroupID}},
		{"unknown", []uint32{0}}, {"duplicate", []uint32{f.regular[0], f.regular[0]}},
	} {
		f.unchanged(t, tc.name, func() { f.draw(t, tc.groups...) })
	}
	before := f.read(t)
	groups := f.regular[:len(f.regular)-1]
	start := time.Now().Unix()
	f.draw(t, groups...)
	after := f.read(t)
	if after.refresh < start || after.refresh > time.Now().Unix() || !slices.Equal(after.invitations, before.invitations) {
		t.Fatalf("refresh or invitations: %+v", after)
	}
	want := append(slices.Clone(groups), f.guest.GroupID)
	slices.Sort(want)
	var got []uint32
	for _, ship := range after.ships {
		got = append(got, ship.GroupID)
		if ship.Bubble < 1 || ship.Bubble > feastBubbles || ship.SpeechBubble < 1 || ship.SpeechBubble > feastSpeechBubbles {
			t.Fatalf("invalid bubbles: %+v", ship)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("party %v, want %v", got, want)
	}
	// If midnight intervenes, check one more request against the new day.
	for range 2 {
		f.draw(t, f.regular[len(f.regular)-1])
		next := f.read(t)
		if reflect.DeepEqual(after, next) {
			return
		}
		if sameServerDay(time.Unix(after.refresh, 0), time.Unix(next.refresh, 0)) {
			t.Fatalf("same day redraw: %+v", next)
		}
		after = next
	}
	t.Fatal("party changed twice on consecutive redraws")
}

func (f *feast152) op(t *testing.T, cmd, group uint32) {
	t.Helper()
	must(t, f.g.handleActivityOperation(f.c, ops(f.key.ActivityID, cmd, group, 0)))
}

func TestFeast152Interaction(t *testing.T) {
	f := feast152Fixture(t)
	group := f.regular[0]
	f.draw(t, group)
	before := f.read(t)
	if before.refresh <= 0 || len(before.ships) != 1 || before.ships[0].GroupID != group || before.ships[0].Bubble == 0 {
		t.Fatalf("first draw: %+v", before)
	}
	f.op(t, feastOpEnter, 0)
	f.unchanged(t, "absent ship", func() { f.op(t, feastOpInteraction, f.regular[1]) })
	f.op(t, feastOpInteraction, group)
	after := f.read(t)
	ship := before.ships[0]
	ship.Bubble = 0
	if !slices.Equal(after.ships, []db.CommanderFeastShip{ship}) || after.points != before.points+f.awards[0] {
		t.Fatalf("interaction: %+v", after)
	}
	for _, sub := range []uint32{TaskSubFeastEnter, TaskSubFeastInteraction} {
		key := taskCounterKey{subType: sub}
		if after.counters[key] != before.counters[key]+1 {
			t.Fatalf("task %d: %v", sub, after.counters)
		}
	}
	f.unchanged(t, "used bubble", func() { f.op(t, feastOpInteraction, group) })
}

func TestFeast152Invitation(t *testing.T) {
	f := feast152Fixture(t)
	group := f.guest.GroupID
	ticket, gift := f.guest.InvitationID, f.guest.GiftID
	add := func(cost []uint32) {
		t.Helper()
		bag := activityDropTypes[cost[0]].ActivityID
		if bag == 0 || cost[2] == 0 {
			t.Fatalf("bad cost: %v", cost)
		}
		must(t, f.g.DB.AddActivityKeyValue(t.Context(), db.AddActivityKeyValueParams{CommanderID: f.c.CommanderID, ActivityID: bag, ListKey: virtualBagList, ItemKey: cost[1], Value: 2 * cost[2]}))
	}
	refuse := func(why string, cmd uint32) { t.Helper(); f.unchanged(t, why, func() { f.op(t, cmd, group) }) }
	f.draw(t, f.regular[0])
	before := f.read(t)
	if len(before.ships) != 1 || before.ships[0].GroupID != f.regular[0] {
		t.Fatalf("initial party: %+v", before.ships)
	}
	check := func(state, sent, tickets, gifts, earned uint32) {
		t.Helper()
		s := f.read(t)
		if len(s.invitations) != 1 || s.invitations[0].GroupID != group || s.invitations[0].State != state || s.invitations[0].Gift != sent || s.points != before.points+earned {
			t.Fatalf("invitation state %d gift %d earned %d: %+v", state, sent, earned, s)
		}
		for i, cost := range [][]uint32{ticket, gift} {
			var got uint32
			for _, row := range s.bag {
				if row.ActivityID == activityDropTypes[cost[0]].ActivityID && row.ListKey == virtualBagList && row.ItemKey == cost[1] {
					got = row.Value
				}
			}
			if want := []uint32{tickets, gifts}[i] * cost[2]; got != want {
				t.Fatalf("item %d: %d want %d", cost[1], got, want)
			}
		}
		var joined uint32
		if state == feastInvitationGiven {
			joined = 1
		}
		if len(s.ships) != 1+int(joined) || !slices.Contains(s.ships, before.ships[0]) {
			t.Fatalf("party: %+v", s.ships)
		}
		if joined == 1 && !slices.ContainsFunc(s.ships, func(ship db.CommanderFeastShip) bool {
			return ship.GroupID == group && ship.Bubble > 0 && ship.Bubble <= feastBubbles && ship.SpeechBubble > 0 && ship.SpeechBubble <= feastSpeechBubbles
		}) {
			t.Fatalf("guest: %+v", s.ships)
		}
		for sub, delta := range map[uint32]uint32{TaskSubFeastInvitation: joined, TaskSubFeastGift: sent} {
			key := taskCounterKey{subType: sub}
			if s.counters[key] != before.counters[key]+delta {
				t.Fatalf("task %d: %v", sub, s.counters)
			}
		}
	}
	refuse("not made", feastOpGiveTicket)
	refuse("no material", feastOpMakeTicket)
	add(ticket)
	f.unchanged(t, "ordinary ship", func() { f.op(t, feastOpMakeTicket, f.regular[0]) })
	f.op(t, feastOpMakeTicket, group)
	check(feastInvitationMade, 0, 1, 0, 0)
	refuse("already made", feastOpMakeTicket)
	// Keep the gift available so lack of funds cannot mask the state check.
	add(gift)
	refuse("not invited", feastOpGiveGift)
	f.op(t, feastOpGiveTicket, group)
	check(feastInvitationGiven, 0, 1, 2, f.awards[1])
	refuse("already invited", feastOpGiveTicket)
	f.op(t, feastOpGiveGift, group)
	check(feastInvitationGiven, feastGiftGiven, 1, 1, f.awards[1]+f.awards[2])
	refuse("already gifted", feastOpGiveGift)
}

func TestFeast152MissingGift(t *testing.T) {
	f := feast152Fixture(t)
	f.seed(t)
	group := f.guest.GroupID
	must(t, f.g.DB.SaveFeastInvitation(t.Context(), db.SaveFeastInvitationParams{
		CommanderID: f.c.CommanderID, ActivityID: f.key.ActivityID, GroupID: group, State: feastInvitationGiven,
	}))
	f.unchanged(t, "no gift", func() { f.op(t, feastOpGiveGift, group) })
}
