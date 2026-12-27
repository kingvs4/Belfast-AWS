package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 45 (2026-12-08): the Valentine's activities 133 (50400) and 134 (6024),
// activityloveletter.go.

const (
	llInvite = 50400
	llMail   = 6024
	llSweet  = 120001 // the limit item (config_data[1])
	llExtra  = 120002
)

// llOpen runs the activity for a few days, as it would be on its third day
func llOpen(t *testing.T, id uint32, _ time.Time) activityConfig {
	t.Helper()
	now := time.Now() // the code under test reads the real clock, the fixture's now is not it
	original, ok := activityConfigs[id]
	if !ok {
		t.Fatalf("activity %d is not in the table", id)
	}
	opened := original
	// 补丁 77: start at the midnight two days back (server time), so it is always
	// day 3. It was now -2 days -1 hour, which between 00:00 and 01:00 fell on the
	// day before and made it day 4 (TestLoveSweetMemoriesGoToTheMedal: 1600, not 1200).
	opened.Time = gamedata.Window{Start: startOfDay(now).AddDate(0, 0, -2), End: now.AddDate(0, 0, 3)}
	activityConfigs[id] = opened
	t.Cleanup(func() { activityConfigs[id] = original })
	return opened
}

// llGroup is a lover character with room for a few thousand exp
func llGroup(skip uint32) uint32 {
	for id, character := range loverCharacters {
		if id != skip && character.ExpUp != 0 && character.ExpUpperLimit >= 3000 && character.maxLevel() > 5 {
			return id
		}
	}
	return 0
}

func llMedal(t *testing.T, game *Game, commander, group uint32) (exp, level uint32) {
	t.Helper()
	medals, err := game.DB.ListLoveLetterMedals(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, medal := range medals {
		if medal.GroupID == group {
			return medal.Exp, medal.Level
		}
	}
	return 0, 0
}

func TestLoveInvitationChanges(t *testing.T) {
	game, player, now := fullManualFixture(t)
	config := llOpen(t, llInvite, now)
	client := &connection.Client{CommanderID: player.ID}
	invite, ok := loveInviteOf(config)
	if !ok || invite.limitItem != llSweet || invite.perDay != 400 || invite.changes != 20 {
		t.Fatalf("config_data read as %+v ok=%v", invite, ok)
	}
	state, err := loveInviteState(context.Background(), game.DB.Queries, player, config)
	want, wantErr := loveDefaultGroup(context.Background(), game.DB.Queries, player)
	if err != nil || wantErr != nil || state.Data1 == 0 || state.Data1 != want || loverCharacters[state.Data1].ExpUp == 0 {
		t.Fatalf("the default invitation %d (want %d) err=%v/%v", state.Data1, want, err, wantErr)
	}
	group := llGroup(state.Data1)
	if err := game.loveLetterApply(client, config, ops(llInvite, 1, group, 0)); err != nil {
		t.Fatal(err)
	}
	if state, _ = loveInviteState(context.Background(), game.DB.Queries, player, config); state.Data1 != group || state.Data3 != 1 {
		t.Fatalf("after one change data1=%d data3=%d", state.Data1, state.Data3)
	}
	if err := game.loveLetterApply(client, config, ops(llInvite, 1, 999999999, 0)); !refused(err) {
		t.Fatalf("an unknown group: %v", err)
	}
	if err := game.loveLetterApply(client, config, ops(llInvite, 2, group, 0)); !refused(err) {
		t.Fatalf("another cmd: %v", err)
	}
	for i := 1; i < int(invite.changes); i++ {
		if err := game.loveLetterApply(client, config, ops(llInvite, 1, group, 0)); err != nil {
			t.Fatalf("change %d: %v", i+1, err)
		}
	}
	if err := game.loveLetterApply(client, config, ops(llInvite, 1, group, 0)); !refused(err) {
		t.Fatalf("a change beyond the limit: %v", err)
	}
}

// the sweet memories go to the invited medal: the limit item up to the cap
// of its days, the other without one
func TestLoveSweetMemoriesGoToTheMedal(t *testing.T) {
	game, player, now := fullManualFixture(t)
	config := llOpen(t, llInvite, now)
	client := &connection.Client{CommanderID: player.ID}
	group := llGroup(0)
	if err := game.loveLetterApply(client, config, ops(llInvite, 1, group, 0)); err != nil {
		t.Fatal(err)
	}
	give := func(item, count uint32) {
		t.Helper()
		err := game.tx(context.Background(), client, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, item, count)})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	give(llSweet, 300)
	if exp, _ := llMedal(t, game, player.ID, group); exp != 300 {
		t.Fatalf("exp %d, want 300", exp)
	}
	give(llSweet, 5000) // day 3: 3 x 400 = 1200 in all
	if exp, _ := llMedal(t, game, player.ID, group); exp != 1200 {
		t.Fatalf("exp %d, want the cap 1200", exp)
	}
	state, _ := loveInviteState(context.Background(), game.DB.Queries, player, config)
	if state.Data2 != 1200 {
		t.Fatalf("data2 %d, want 1200", state.Data2)
	}
	give(llExtra, 100) // not the limit item: no cap
	if exp, _ := llMedal(t, game, player.ID, group); exp != 1300 {
		t.Fatalf("exp %d, want 1300", exp)
	}
	if state, _ = loveInviteState(context.Background(), game.DB.Queries, player, config); state.Data2 != 1200 {
		t.Fatalf("the other item moved data2 to %d", state.Data2)
	}
	if amount, err := game.DB.GetVirtualItem(context.Background(), db.GetVirtualItemParams{CommanderID: player.ID, ItemID: llSweet}); err == nil && amount != 0 {
		t.Fatalf("the sweet memories were kept in the wallet: %d", amount)
	}
	// the activity over: nothing is kept
	activityConfigs[llInvite] = func() activityConfig { c := config; c.Time = gamedata.Window{}; return c }()
	give(llSweet, 50)
	if exp, _ := llMedal(t, game, player.ID, group); exp != 1300 {
		t.Fatalf("exp %d after the activity ended", exp)
	}
}

func TestLoveBattleDrops(t *testing.T) {
	game, player, now := fullManualFixture(t)
	config := llOpen(t, llInvite, now)
	client := &connection.Client{CommanderID: player.ID}
	group := llGroup(0)
	if err := game.loveLetterApply(client, config, ops(llInvite, 1, group, 0)); err != nil {
		t.Fatal(err)
	}
	drops := func(chapter uint32, fleet []db.Ship) uint32 {
		t.Helper()
		var got []*protobuf.DROPINFO
		err := game.tx(context.Background(), client, func(tx *Tx) error {
			var err error
			got, err = tx.loveLetterBattleDrops(nil, chapter, fleet, time.Now())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			return 0
		}
		if len(got) != 1 || got[0].GetType() != dropTypeVItem || got[0].GetId() != llSweet {
			t.Fatalf("drops %v", got)
		}
		return got[0].GetNumber()
	}
	if got := drops(1601, nil); got != 40 {
		t.Fatalf("chapter 16 gave %d, the wiki's 40", got)
	}
	if got := drops(1501, nil); got != 38 {
		t.Fatalf("chapter 15 gave %d, the wiki's 38", got)
	}
	if got := drops(301, nil); got != 14 {
		t.Fatalf("chapter 3 gave %d", got)
	}
	if got := drops(201, nil); got != 0 {
		t.Fatalf("chapter 2 gave %d: the first two chapters don't count", got)
	}
	if got := drops(10101, nil); got != 0 {
		t.Fatalf("a hard chapter gave %d", got)
	}
	invited := []db.Ship{{TemplateID: group*10 + 1}}
	if got := drops(1601, invited); got != 80 {
		t.Fatalf("with the invited ship %d, want double", got)
	}
	if got := drops(1601, []db.Ship{{TemplateID: llGroup(group)*10 + 1}}); got != 40 {
		t.Fatalf("with another ship %d", got)
	}
}

func TestLoveLetterMailGift(t *testing.T) {
	game, player, now := fullManualFixture(t)
	config := llOpen(t, llMail, now)
	client := &connection.Client{CommanderID: player.ID}
	tooHigh := config
	tooHigh.ConfigID = 999
	if err := game.loveLetterApply(client, tooHigh, ops(llMail, 1, 0, 0)); !refused(err) {
		t.Fatalf("a commander below the level asked: %v", err)
	}
	config.ConfigID = 1
	if err := game.loveLetterApply(client, config, ops(llMail, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	mails, err := game.DB.ListInboxMails(context.Background(), player.ID)
	if err != nil || len(mails) != 1 {
		t.Fatalf("%d mails err=%v", len(mails), err)
	}
	if got := mails[0].Attachments; !slices.Equal(got, db.Drops{{dropTypeItem, loveLetterGiftItem, 1}}) {
		t.Fatalf("attachments %v", got)
	}
	if err := game.loveLetterApply(client, config, ops(llMail, 1, 0, 0)); !refused(err) {
		t.Fatalf("a second request: %v", err)
	}
	if mails, _ = game.DB.ListInboxMails(context.Background(), player.ID); len(mails) != 1 {
		t.Fatalf("%d mails after the refusal", len(mails))
	}
	state, _ := activityState(context.Background(), game.DB.Queries, player.ID, config)
	if state.Data1 != 1 {
		t.Fatalf("data1 %d", state.Data1)
	}
}
