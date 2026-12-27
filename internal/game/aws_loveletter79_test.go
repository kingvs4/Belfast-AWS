package game

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 79: the default Valentine invitation is the first secretary's lover
// character (wiki 情人节礼物), a retrofit group's being its character's, a
// collaboration ship's Akashi 31201; the starter ship stands in when there
// is no secretary ship.

func ll79IsLover(group uint32) bool { return loverCharacters[group].ExpUp != 0 }

// ll79Owner is the lover character listing group in its relate_group_id.
func ll79Owner(group uint32) uint32 {
	for _, id := range slices.Sorted(maps.Keys(loverCharacters)) {
		if ll79IsLover(id) && slices.Contains(loverCharacters[id].RelateGroupID, group) {
			return id
		}
	}
	return 0
}

// ll79Template is the first ownable ship template whose group passes want.
func ll79Template(t *testing.T, what string, want func(group uint32) bool) uint32 {
	t.Helper()
	for _, id := range slices.Sorted(maps.Keys(ownableShips)) {
		if want(ownableShips[id].GroupType) {
			return id
		}
	}
	t.Fatalf("no ownable ship for %s", what)
	return 0
}

func ll79Ship(t *testing.T, game *Game, commander, template uint32) uint32 {
	t.Helper()
	var id uint32
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error {
		info, err := tx.AddShip(template)
		if err == nil {
			id = info.GetId()
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func ll79Secretary(t *testing.T, game *Game, commander, position, ship uint32) {
	t.Helper()
	if err := game.DB.SetSecretary(context.Background(), db.SetSecretaryParams{CommanderID: commander, Position: position, ShipID: ship}); err != nil {
		t.Fatal(err)
	}
}

func ll79Default(t *testing.T, game *Game, commander db.Commander) uint32 {
	t.Helper()
	group, err := loveDefaultGroup(context.Background(), game.DB.Queries, commander)
	if err != nil {
		t.Fatal(err)
	}
	return group
}

func TestLoveDefaultInvitationFollowsTheSecretary(t *testing.T) {
	game, player, now := fullManualFixture(t)
	if !ll79IsLover(loveAkashiGroup) {
		t.Fatalf("Akashi %d has no lover character", loveAkashiGroup)
	}
	starter := shipGroup(player.StarterShip)
	lover := ll79Template(t, "a lover group", func(g uint32) bool { return ll79IsLover(g) && g != starter && g != loveAkashiGroup })
	retrofit := ll79Template(t, "a relate-only group", func(g uint32) bool { return !ll79IsLover(g) && ll79Owner(g) != 0 && ll79Owner(g) != starter })
	collab := ll79Template(t, "a group with no character", func(g uint32) bool { return !ll79IsLover(g) && ll79Owner(g) == 0 })

	// a lover group's own character
	ll79Secretary(t, game, player.ID, 1, ll79Ship(t, game, player.ID, lover))
	if got := ll79Default(t, game, player); got != shipGroup(lover) {
		t.Fatalf("secretary %d: invited %d, want its group %d", lover, got, shipGroup(lover))
	}
	// and loveInviteState shows the same until one is picked
	config := llOpen(t, llInvite, now)
	if state, err := loveInviteState(context.Background(), game.DB.Queries, player, config); err != nil || state.Data1 != shipGroup(lover) {
		t.Fatalf("loveInviteState data1=%d err=%v, want %d", state.Data1, err, shipGroup(lover))
	}

	// a retrofit / META group: the character whose relate_group_id lists it
	ll79Secretary(t, game, player.ID, 1, ll79Ship(t, game, player.ID, retrofit))
	if got, want := ll79Default(t, game, player), ll79Owner(shipGroup(retrofit)); got != want {
		t.Fatalf("secretary %d (group %d): invited %d, want the owner %d", retrofit, shipGroup(retrofit), got, want)
	}

	// a ship with no character at all: Akashi
	ll79Secretary(t, game, player.ID, 1, ll79Ship(t, game, player.ID, collab))
	if got := ll79Default(t, game, player); got != loveAkashiGroup {
		t.Fatalf("secretary %d (group %d): invited %d, want Akashi %d", collab, shipGroup(collab), got, loveAkashiGroup)
	}

	// an emptied first position: the next secretary
	ll79Secretary(t, game, player.ID, 1, 0)
	ll79Secretary(t, game, player.ID, 2, ll79Ship(t, game, player.ID, lover))
	if got := ll79Default(t, game, player); got != shipGroup(lover) {
		t.Fatalf("position 1 empty, position 2 %d: invited %d, want %d", lover, got, shipGroup(lover))
	}
}

func TestLoveDefaultInvitationWithoutASecretaryShip(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	want := loveCharacterOf(shipGroup(player.StarterShip))
	if want == 0 {
		want = loveAkashiGroup
	}
	// every position empty, or pointing at a ship that is gone: the starter ship
	secretaries, err := game.DB.ListSecretaries(context.Background(), player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, secretary := range secretaries {
		ll79Secretary(t, game, player.ID, secretary.Position, 0)
	}
	if got := ll79Default(t, game, player); got != want {
		t.Fatalf("no secretary: invited %d, want the starter's %d", got, want)
	}
	ll79Secretary(t, game, player.ID, 1, 999999999)
	if got := ll79Default(t, game, player); got != want {
		t.Fatalf("a secretary ship that is gone: invited %d, want the starter's %d", got, want)
	}
}

func TestLoveCharacterOf(t *testing.T) {
	for _, id := range slices.Sorted(maps.Keys(loverCharacters)) {
		if !ll79IsLover(id) {
			continue
		}
		if got := loveCharacterOf(id); got != id {
			t.Fatalf("lover group %d mapped to %d", id, got)
		}
		for _, related := range loverCharacters[id].RelateGroupID {
			if ll79IsLover(related) {
				continue
			}
			if got := loveCharacterOf(related); got != ll79Owner(related) || got == 0 {
				t.Fatalf("related group %d of %d mapped to %d", related, id, got)
			}
		}
	}
	if got := loveCharacterOf(999999); got != 0 {
		t.Fatalf("an unknown group mapped to %d", got)
	}
}

// SC_11200 (activityList) shows the secretary's character as the invitee
// before one is picked, as the client reads data1 at login.
func TestLoveDefaultInvitationInTheActivityList(t *testing.T) {
	game, player, now := fullManualFixture(t)
	starter := shipGroup(player.StarterShip)
	lover := ll79Template(t, "a lover group", func(g uint32) bool { return ll79IsLover(g) && g != starter && g != loveAkashiGroup })
	llOpen(t, llInvite, now)
	ll79Secretary(t, game, player.ID, 1, ll79Ship(t, game, player.ID, lover))
	if got := activityPTInfo(t, game, player, llInvite).GetData1(); got != shipGroup(lover) {
		t.Fatalf("SC_11200 data1=%d, want the secretary's group %d", got, shipGroup(lover))
	}
}
