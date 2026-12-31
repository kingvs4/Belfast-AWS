package game

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/region"
)

func plainFixture(t *testing.T, accounts ...uint32) (*Game, []db.Commander) {
	t.Helper()
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	store, err := db.Open(filepath.Join(t.TempDir(), "synthetic-only.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	var commanders []db.Commander
	for _, account := range accounts {
		commander, err := store.CreateCommander(context.Background(), db.CreateCommanderParams{
			AccountID: account, Name: "Missing" + time.Unix(int64(account), 0).Format("0405"), StarterShip: 101171, RegisteredAt: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		commanders = append(commanders, commander)
	}
	return &Game{DB: store}, commanders
}

func TestRecordPermanentProgressKeepsTheBestOfABossRushArchive(t *testing.T) {
	game, players := plainFixture(t, 31001)
	player := players[0]
	if err := loadPermanentData(); err != nil {
		t.Fatal(err)
	}
	must(t, loadRemasterData())
	const archive = 50521 // a boss rush archive (activity_group 2000)
	var miniEvent uint32
	for id := range permanentActivities {
		if permanentType(id) == permanentTypeNormal {
			miniEvent = id
			break
		}
	}
	if permanentType(archive) != permanentTypeRemaster || miniEvent == 0 {
		t.Fatalf("data: archive type %d, mini-event %d", permanentType(archive), miniEvent)
	}
	record := func(id, progress uint32) error {
		_, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
			return tx.recordPermanentProgress(id, progress)
		})
		return err
	}
	shown := func() []uint32 {
		state, err := permanentState(context.Background(), game.DB.Queries, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []uint32
		for _, entry := range state.Progress {
			out = append(out, entry.GetKey(), entry.GetValue())
		}
		return out
	}
	if len(shown()) != 0 {
		t.Fatalf("progress before any: %v", shown())
	}
	saveArchiveClears(t, game, player.ID, archive, bossRushState{Pass: []uint32{1001002}})
	for _, step := range []struct{ progress, want uint32 }{{66, 66}, {33, 66}, {66, 66}, {100, 100}} {
		if step.progress == 100 {
			saveArchiveClears(t, game, player.ID, archive, bossRushState{Multi: []uint32{1001003}})
		}
		if err := record(archive, step.progress); err != nil {
			t.Fatalf("record %d: %v", step.progress, err)
		}
		if got := shown(); !slices.Equal(got, []uint32{archive, step.want}) {
			t.Fatalf("after recording %d: %v want %d", step.progress, got, step.want)
		}
	}
	for _, bad := range []struct{ id, progress uint32 }{{archive, 0}, {miniEvent, 4}, {1, 4}} {
		if err := record(bad.id, bad.progress); !errors.Is(err, errRefused) {
			t.Fatalf("record %+v: %v", bad, err)
		}
	}
	if got := shown(); !slices.Equal(got, []uint32{archive, 100}) {
		t.Fatalf("refused records changed it: %v", got)
	}
}

func TestGuildCancelTechStopsOnlyTheResearchedGroupOfAnAdministrator(t *testing.T) {
	game, players := plainFixture(t, 31002, 31003)
	admin, member := players[0], players[1]
	if err := loadGuildData(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	guild, err := game.DB.CreateGuild(ctx, db.CreateGuildParams{Name: "Cancel", Policy: 1, Faction: 1, Manifesto: "x", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		id, duty uint32
	}{{admin.ID, guildDutyCommander}, {member.ID, guildDutyOrdinary}} {
		if err := game.DB.AddGuildMember(ctx, db.AddGuildMemberParams{CommanderID: m.id, GuildID: guild, Duty: m.duty, JoinTime: 1}); err != nil {
			t.Fatal(err)
		}
	}
	var group, tech, other uint32
	for g, start := range guildTechGroupStart {
		if guildTechs[start].NextTech == 0 {
			continue
		}
		if group == 0 {
			group, tech = g, start
		} else if other == 0 {
			other = start
		}
	}
	if group == 0 || other == 0 {
		t.Fatalf("data: group %d, other %d", group, other)
	}
	now := time.Now()
	start := func(startedAt time.Time) {
		if err := game.DB.StopGuildTechnologies(ctx, guild); err != nil {
			t.Fatal(err)
		}
		if err := game.DB.StartGuildTechnology(ctx, db.StartGuildTechnologyParams{GuildID: guild, GroupID: group, TechID: tech, StartedAt: startedAt.Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	cancel := func(commander, id uint32) error {
		_, _, err := game.commit(ctx, commander, func(tx *Tx) error { return tx.cancelGuildTech(ctx, id, now) })
		return err
	}
	active := func() bool {
		groups, err := guildTechGroups(ctx, game.DB.Queries, guild)
		if err != nil {
			t.Fatal(err)
		}
		return groups[group].Active
	}
	start(now.AddDate(0, 0, -3))
	if err := cancel(member.ID, tech); !errors.Is(err, errRefused) || !active() {
		t.Fatalf("an ordinary member: %v active=%v", err, active())
	}
	if err := cancel(admin.ID, other); !errors.Is(err, errRefused) || !active() {
		t.Fatalf("a group that isn't researched: %v active=%v", err, active())
	}
	if err := cancel(admin.ID, 1); !errors.Is(err, errRefused) || !active() {
		t.Fatalf("an unknown template: %v active=%v", err, active())
	}
	start(now) // chosen today: the client refuses the cancel, so does the server
	if err := cancel(admin.ID, tech); !errors.Is(err, errRefused) || !active() {
		t.Fatalf("a group chosen today: %v active=%v", err, active())
	}
	start(now.AddDate(0, 0, -3))
	if err := cancel(admin.ID, tech); err != nil || active() {
		t.Fatalf("the administrator's cancel: %v active=%v", err, active())
	}
	if err := cancel(admin.ID, tech); !errors.Is(err, errRefused) {
		t.Fatalf("a second cancel: %v", err)
	}
}

func TestOtherWorldBossesAreTheOnesOfTheAskedOwnersTheViewerMaySee(t *testing.T) {
	game, viewer, owner, _, _ := assistFixture(t)
	ctx := context.Background()
	if got, err := game.otherWorldBosses(ctx, viewer.ID, nil); err != nil || len(got) != 0 {
		t.Fatalf("nobody asked: %v %v", got, err)
	}
	if got, err := game.otherWorldBosses(ctx, viewer.ID, []uint32{viewer.ID + 1000}); err != nil || len(got) != 0 {
		t.Fatalf("an owner without a boss: %v %v", got, err)
	}
	got, err := game.otherWorldBosses(ctx, viewer.ID, []uint32{owner.ID, viewer.ID + 1000})
	if err != nil || len(got) != 1 || got[0].GetOwner() != owner.ID || got[0].GetHp() == 0 {
		t.Fatalf("the owner's boss: %v %v", got, err)
	}
	// the viewer's own boss is no other boss
	if got, err := game.otherWorldBosses(ctx, owner.ID, []uint32{owner.ID}); err != nil || len(got) != 0 {
		t.Fatalf("a commander asking for itself: %v %v", got, err)
	}
}
