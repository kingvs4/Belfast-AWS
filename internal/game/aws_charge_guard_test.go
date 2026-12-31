package game

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestChargeAwardClaimGuards(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := func() *connection.Client { return &connection.Client{CommanderID: p.ID} }
	claim := func() error { return g.handleActivityOperation(client(), ops(9, 1, 0, 0)) }
	ships := func() int {
		t.Helper()
		rows, err := g.DB.ListShipsByCommander(ctx, p.ID)
		must(t, err)
		count := 0
		for _, row := range rows {
			if row.TemplateID == 107031 {
				count++
			}
		}
		return count
	}
	inbox := func() []db.Mail {
		t.Helper()
		rows, err := g.DB.ListInboxMails(ctx, p.ID)
		must(t, err)
		return rows
	}
	concurrent := func(action func() error) {
		t.Helper()
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- action() }()
		}
		first, second := <-results, <-results
		must(t, first)
		must(t, second)
	}

	// An old, already claimed row must stay claimed even if its eligibility
	// flag is zero and the activity page projects data1=1.
	before, mails := ships(), len(inbox())
	old := db.SaveActivityParams{CommanderID: p.ID, ActivityID: 9, Data2: 1, Data3: 19}
	must(t, g.DB.SaveActivity(ctx, old))
	must(t, claim())
	stored, err := g.DB.GetActivity(ctx, db.GetActivityParams{CommanderID: p.ID, ActivityID: 9})
	must(t, err)
	if ships() != before || stored.Data2 != 1 || stored.Data3 != 19 || len(inbox()) != mails {
		t.Fatal("claimed legacy row issued another reward or lost state")
	}

	// The one-time 0106 backfill can only set eligibility. A failure saving
	// data2 after granting the ship must roll back both changes.
	old.Data1, old.Data2 = 1, 0
	must(t, g.DB.SaveActivity(ctx, old))
	manualSQL(t, g, "CREATE TRIGGER fail_claim BEFORE UPDATE ON commander_activities WHEN NEW.activity_id=9 AND NEW.data2=1 BEGIN SELECT RAISE(ABORT,'claim rollback'); END")
	err = claim()
	manualSQL(t, g, "DROP TRIGGER fail_claim")
	if err == nil || !strings.Contains(err.Error(), "claim rollback") || ships() != before || activityPTInfo(t, g, p, 9).GetData2() != 0 {
		t.Fatalf("failed reward did not roll back: %v", err)
	}
	concurrent(claim)
	must(t, claim())
	stored, err = g.DB.GetActivity(ctx, db.GetActivityParams{CommanderID: p.ID, ActivityID: 9})
	must(t, err)
	if ships() != before+1 || stored.Data1 != 1 || stored.Data2 != 1 || stored.Data3 != 19 || len(inbox()) != mails {
		t.Fatal("expected exactly one direct award and no mail")
	}

	// Independently exercise the inbox attachment guard, including duplicate
	// ids, a failed flag write, simultaneous takes and a later archive move.
	mailID, err := SendMail(ctx, g.DB.Queries, p.ID, Mail{
		Title: "Guard", Attachments: []*protobuf.DROPINFO{dropInfo(dropTypeShip, 107031, 1)},
	}, time.Now())
	must(t, err)
	operate := func(cmd uint32) error {
		return g.handleMailOperation(client(), &protobuf.CS_30006{
			Cmd: proto.Uint32(cmd), MatchList: []*protobuf.MATCH_EXPRESSION{
				{Type: proto.Uint32(mailMatchIDs), ArgList: []uint32{mailID, mailID}},
			},
		})
	}
	attach := func() error { return operate(mailCmdAttachment) }
	manualSQL(t, g, "CREATE TRIGGER fail_mail BEFORE UPDATE OF is_claimed ON mails WHEN NEW.is_claimed=1 BEGIN SELECT RAISE(ABORT,'mail rollback'); END")
	err = attach()
	manualSQL(t, g, "DROP TRIGGER fail_mail")
	if err == nil || !strings.Contains(err.Error(), "mail rollback") || ships() != before+1 {
		t.Fatalf("mail rollback: %v", err)
	}
	concurrent(attach)
	must(t, attach())
	rows, err := g.DB.ListMailsByID(ctx, db.ListMailsByIDParams{CommanderID: p.ID, Ids: []uint32{mailID}})
	must(t, err)
	if len(rows) != 1 || !rows[0].IsClaimed || !rows[0].IsRead || ships() != before+2 {
		t.Fatal("mail attachment was not taken exactly once")
	}
	must(t, operate(mailCmdMove))
	must(t, attach())
	if ships() != before+2 || len(inbox()) != mails {
		t.Fatal("archive replay changed rewards or inbox")
	}
}
