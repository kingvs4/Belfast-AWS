package game

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

type sign155 struct {
	g            *Game
	owner, guest *connection.Client
	n, item, max uint32
}

func sign155Fixture(t *testing.T) *sign155 {
	t.Helper()
	g, owner := il150Fixture(t)
	p, err := g.DB.GetCommander(t.Context(), owner.CommanderID)
	must(t, err)
	v, err := g.DB.CreateCommander(t.Context(), db.CreateCommanderParams{
		AccountID: p.AccountID + 1, Name: "SupplyGuest", StarterShip: p.StarterShip, RegisteredAt: p.RegisteredAt,
	})
	must(t, err)
	guest := &connection.Client{CommanderID: v.ID}
	is146Edit(t, g, guest, func(*Tx, *islandState) error { return nil })
	f := &sign155{g, owner, guest, islandSetInt("daily_gift_drop_num"), islandSetInt("daily_gift"), islandSetInt("daily_gift_get_max")}
	if f.n < 3 || f.item == 0 || f.max == 0 {
		t.Fatalf("bad island_set: %d %d %d", f.n, f.item, f.max)
	}
	t.Logf("positions=%d item=%d visiting limit=%d", f.n, f.item, f.max)
	return f
}

func (f *sign155) join(t *testing.T, c *connection.Client, id uint32) {
	t.Helper()
	_, err := f.g.joinIsland(t.Context(), c, id)
	must(t, err)
	if !f.g.onIsland(c.CommanderID, id) {
		t.Fatal("missing island presence")
	}
}

func (f *sign155) take(t *testing.T, c *connection.Client, id, pos uint32) {
	t.Helper()
	must(t, f.g.handleIslandSignIn(c, &protobuf.CS_21310{IslandId: proto.Uint32(id), Pos: proto.Uint32(pos)}))
}

func (f *sign155) invite(t *testing.T, ids ...uint32) {
	t.Helper()
	must(t, f.g.handleIslandSignInInvite(f.owner, &protobuf.CS_21312{FriendList: ids}))
}

type supply155 struct {
	count, until, sign, own, other uint32
	taken, invited                 []uint32
	items                          map[uint32]uint32
}

func (f *sign155) read(t *testing.T, c *connection.Client) supply155 {
	t.Helper()
	s := is146Island(t, f.g, c)
	p := s.public()
	return supply155{p.GetTreeGiftCount(), p.GetTreeGiftTimestamp(), s.daily(islandDailySignIn), s.daily(islandDailyFetch), s.daily(islandDailyOtherFetch), p.TreeGiftVisitor, p.TreeGiftInvited, is146Items(s)}
}

func (f *sign155) check(t *testing.T, own, guest supply155) {
	t.Helper()
	if got := f.read(t, f.owner); !reflect.DeepEqual(got, own) {
		t.Fatalf("owner %+v want %+v", got, own)
	}
	if got := f.read(t, f.guest); !reflect.DeepEqual(got, guest) {
		t.Fatalf("guest %+v want %+v", got, guest)
	}
}

func (f *sign155) sign(t *testing.T) (supply155, supply155) {
	t.Helper()
	o, v := f.read(t, f.owner), f.read(t, f.guest)
	f.take(t, f.owner, 0, 0)
	o.count, o.sign, o.until = f.n, 1, uint32(nextDay(serverNow()).Unix())
	o.taken = make([]uint32, f.n)
	f.check(t, o, v)
	return o, v
}

func TestIslandSign155Owner(t *testing.T) {
	f := sign155Fixture(t)
	id := f.owner.CommanderID
	var taskID, target uint32
	for _, k := range slices.Sorted(maps.Keys(islandTasks)) {
		for _, key := range islandTasks[k].Targets {
			cfg := islandTaskTargets[key]
			if cfg.Type == islandTaskSignIn && cfg.Num > 1 && len(cfg.params) == 0 {
				taskID, target = k, key
				break
			}
		}
		if taskID != 0 {
			break
		}
	}
	if taskID == 0 {
		t.Fatal("need a multi-day sign-in target")
	}
	is146Edit(t, f.g, f.owner, func(_ *Tx, s *islandState) error {
		task := &protobuf.PB_TASK{Id: proto.Uint32(taskID), Timestamp: proto.Uint32(uint32(serverNow().Unix()))}
		for _, k := range islandTasks[taskID].Targets {
			islandTaskProgress(task, k)
		}
		s.public().TaskInfo.TaskList = append(s.public().TaskInfo.TaskList, task)
		return nil
	})
	progress := func(want uint32) {
		t.Helper()
		task := islandTask(is146Island(t, f.g, f.owner), taskID)
		if task == nil || islandTaskProgress(task, target).GetTargetCount() != want {
			t.Fatalf("task %d target %d want %d: %v", taskID, target, want, task)
		}
	}
	o, v := f.sign(t)
	progress(1)
	f.take(t, f.owner, id, 1) // signed but not on the island
	f.check(t, o, v)
	f.join(t, f.owner, id)
	for _, pos := range []uint32{0, f.n + 1} {
		f.take(t, f.owner, id, pos)
		f.check(t, o, v)
	}
	f.take(t, f.owner, id, f.n)
	o.count--
	o.taken[f.n-1], o.own = id, 1
	o.items[f.item]++
	f.check(t, o, v)
	f.take(t, f.owner, id, 1)
	f.check(t, o, v)
	f.take(t, f.owner, 0, 0) // a second sign-in cannot refill a taken slot
	f.check(t, o, v)
	progress(1)
	notice := islandSupplies(is146Island(t, f.g, f.owner), 2)
	if notice.GetIslandId() != id || notice.GetGiftCount() != o.count || notice.GetCmd() != 2 || notice.GetGiftTimestamp() != o.until || !slices.Equal(notice.GiftVisitor, o.taken) {
		t.Fatalf("notice %v", notice)
	}
	// Advance the saved day, not the system clock.
	is146Edit(t, f.g, f.owner, func(_ *Tx, s *islandState) error {
		yesterday := uint32(startOfDay(serverNow()).Unix() - 1)
		s.private().DailyTimestamp = proto.Uint32(yesterday)
		s.public().TreeGiftTimestamp = proto.Uint32(yesterday + 1)
		s.public().TreeGiftInvited = []uint32{f.guest.CommanderID}
		return nil
	})
	f.take(t, f.owner, 0, 0)
	o.count, o.own, o.taken = f.n, 0, make([]uint32, f.n)
	f.check(t, o, v)
	progress(2)
}

func TestIslandSign155Invite(t *testing.T) {
	f := sign155Fixture(t)
	id, visitor := f.owner.CommanderID, f.guest.CommanderID
	must(t, f.g.DB.AddFriend(t.Context(), db.AddFriendParams{CommanderID: id, FriendID: visitor, Since: serverNow().Unix()}))
	o, v := f.sign(t)
	f.invite(t, visitor)
	f.check(t, o, v)
	f.join(t, f.owner, id)
	f.take(t, f.owner, id, 1)
	o.count--
	o.taken[0], o.own = id, 1
	o.items[f.item]++
	f.g.leaveIsland(t.Context(), f.owner)
	f.check(t, o, v)
	f.invite(t, visitor, visitor+1) // reject the whole list, including the first friend
	f.check(t, o, v)
	f.join(t, f.guest, id)
	tags := func() {
		t.Helper()
		must(t, f.g.handleIslandGiftTags(f.guest, &protobuf.CS_21315{UserIdList: []uint32{id, visitor, visitor + 1}}))
		f.check(t, o, v)
	}
	tags()
	f.take(t, f.guest, id, 2) // not shared
	f.check(t, o, v)
	f.invite(t, visitor, visitor)
	o.invited = []uint32{visitor}
	f.check(t, o, v)
	f.invite(t, visitor)
	tags()
	f.take(t, f.guest, id, 1) // taken by owner
	f.check(t, o, v)
	f.take(t, f.guest, id, 2)
	o.count--
	o.taken[1], v.other = visitor, 1
	v.items[f.item]++
	f.check(t, o, v)
	f.take(t, f.guest, id, 3) // once per island, even at a different position
	tags()
}

func TestIslandSign155Public(t *testing.T) {
	f := sign155Fixture(t)
	id := f.owner.CommanderID
	o, v := f.sign(t)
	is146Edit(t, f.g, f.owner, func(_ *Tx, s *islandState) error {
		s.public().FlagList = append(s.public().FlagList, islandOpenSignIn)
		return nil
	})
	f.join(t, f.guest, f.guest.CommanderID)
	f.take(t, f.guest, id, 1)
	f.check(t, o, v)
	f.join(t, f.guest, id)
	var ability, bonus uint32
	for _, key := range slices.Sorted(maps.Keys(islandSocialConfig.abilities)) {
		a := islandSocialConfig.abilities[key]
		if a.Type == islandAbilitySignGift && json.Unmarshal(a.Effect, &bonus) == nil && bonus > 0 {
			ability = key
			break
		}
	}
	if ability == 0 {
		t.Fatal("no sign gift ability")
	}
	set := func(abilities []uint32, used, max uint32) {
		t.Helper()
		is146Edit(t, f.g, f.guest, func(_ *Tx, s *islandState) error {
			s.public().AbilityList = abilities
			s.setDaily(islandDailyOtherFetch, used)
			return nil
		})
		v.other = used
		if got := islandSupplyFetchMax(is146Island(t, f.g, f.guest)); got != max {
			t.Fatalf("maximum %d, want %d", got, max)
		}
	}
	set(nil, f.max, f.max)
	f.take(t, f.guest, id, 1)
	f.check(t, o, v)
	set([]uint32{ability}, f.max+bonus, f.max+bonus)
	f.take(t, f.guest, id, 1)
	f.check(t, o, v)
	set([]uint32{ability}, f.max+bonus-1, f.max+bonus)
	f.take(t, f.guest, id, 1)
	o.count--
	o.taken[0] = f.guest.CommanderID
	v.other++
	v.items[f.item]++
	f.check(t, o, v)
}

func TestIslandSign155Unavailable(t *testing.T) {
	f := sign155Fixture(t)
	id := f.owner.CommanderID
	o, v := f.sign(t)
	f.join(t, f.owner, id)
	check := func() {
		t.Helper()
		is146Edit(t, f.g, f.owner, func(_ *Tx, s *islandState) error {
			p := s.public()
			p.TreeGiftCount, p.TreeGiftTimestamp, p.TreeGiftVisitor = proto.Uint32(o.count), proto.Uint32(o.until), o.taken
			s.setDaily(islandDailySignIn, o.sign)
			return nil
		})
		f.take(t, f.owner, id, f.n)
		f.check(t, o, v)
	}
	unexpired := o.until
	o.until = uint32(startOfDay(serverNow()).Unix())
	check()
	o.until, o.sign = unexpired, 0
	check()
	o.sign, o.count = 1, 0
	check()
	o.count, o.taken = f.n, o.taken[:f.n-1]
	check()
}
