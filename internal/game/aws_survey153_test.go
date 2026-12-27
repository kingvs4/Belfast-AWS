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
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Keep every survey closed except the one explicitly opened by a test.
type survey153 struct {
	g    *Game
	c    *connection.Client
	rows []activityConfig
}

func survey153Fixture(t *testing.T) *survey153 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	f := &survey153{g: g, c: &connection.Client{CommanderID: player.ID}}
	for _, id := range slices.Sorted(maps.Keys(activityConfigs)) {
		row := activityConfigs[id]
		if row.Type != activityTypeSurvey {
			continue
		}
		f.rows = append(f.rows, row)
		t.Cleanup(func() { activityConfigs[id] = row })
		closed := row
		closed.Time = gamedata.Window{}
		activityConfigs[id] = closed
	}
	if len(f.rows) < 2 {
		t.Fatal("need two survey activities")
	}
	return f
}

func (f *survey153) level(t *testing.T, row activityConfig, short uint32) {
	t.Helper()
	var gate []uint32
	must(t, json.Unmarshal(row.ConfigData, &gate))
	if len(gate) != 2 || gate[0] != 1 || gate[1] <= short {
		t.Fatalf("survey %d gate %v", row.ID, gate)
	}
	manualSQL(t, f.g, "UPDATE commanders SET level = ? WHERE id = ?", gate[1]-short, f.c.CommanderID)
}

func (f *survey153) take(t *testing.T, id uint32) error {
	t.Helper()
	return f.g.handleSurvey(f.c, &protobuf.CS_11025{SurveyId: proto.Uint32(id)})
}

// Read back both the raw count and the helper used by CS_11027. No reply
// buffer is exposed here, so check that querying never changes either table.
func (f *survey153) check(t *testing.T, id, want uint32, mails []db.Mail) {
	t.Helper()
	ctx, who := t.Context(), f.c.CommanderID
	for i := 0; i < 2; i++ {
		if i == 1 {
			must(t, f.g.handleSurveyState(f.c, &protobuf.CS_11027{SurveyId: proto.Uint32(id)}))
		}
		count, err := f.g.DB.CountSurveysDone(ctx, db.CountSurveysDoneParams{CommanderID: who, SurveyID: id})
		must(t, err)
		done, err := surveyDone(ctx, f.g.DB.Queries, who, id)
		must(t, err)
		if count != int64(want) || done != want {
			t.Fatalf("survey %d count=%d done=%d, want %d", id, count, done, want)
		}
		got, err := f.g.DB.ListInboxMails(ctx, who)
		must(t, err)
		if !reflect.DeepEqual(got, mails) {
			t.Fatalf("survey %d changed inbox: %+v, want %+v", id, got, mails)
		}
	}
}

func TestSurvey153Gates(t *testing.T) {
	f := survey153Fixture(t)
	row, other := f.rows[0], f.rows[1]
	if row.ConfigID == other.ConfigID {
		t.Fatal("need distinct surveys")
	}
	// A different survey is already complete. Neither its row nor its open
	// window should make the requested survey eligible.
	must(t, f.g.DB.AddSurveyDone(t.Context(), db.AddSurveyDoneParams{CommanderID: f.c.CommanderID, SurveyID: other.ConfigID, DoneAt: 1}))
	openForTest(t, other.ID)
	f.level(t, row, 0)
	f.check(t, other.ConfigID, 1, nil)
	refused := func() {
		t.Helper()
		must(t, f.take(t, row.ConfigID))
		f.check(t, row.ConfigID, 0, nil)
		f.check(t, other.ConfigID, 1, nil)
	}
	refused() // closed
	cfg := openForTest(t, row.ID)
	f.level(t, row, 1)
	refused()
	f.level(t, row, 0)
	wrong := cfg
	wrong.Type = activityTypeVirtualBag
	activityConfigs[row.ID] = wrong
	refused()
	for _, bad := range []string{`[1]`, `[2,1]`, `[1,1,1]`, `null`} {
		wrong = cfg
		wrong.ConfigData = json.RawMessage(bad)
		activityConfigs[row.ID] = wrong
		refused()
	}
	activityConfigs[row.ID] = cfg
	if _, ok := surveys[0]; ok {
		t.Fatal("need unknown survey")
	}
	must(t, f.take(t, 0))
	f.check(t, 0, 0, nil)
	must(t, f.take(t, row.ConfigID))
	mails, err := f.g.DB.ListInboxMails(t.Context(), f.c.CommanderID)
	must(t, err)
	if len(mails) != 1 {
		t.Fatalf("exact level: %d mails", len(mails))
	}
	f.check(t, row.ConfigID, 1, mails)
	f.check(t, other.ConfigID, 1, mails)
}

func TestSurvey153MailOnce(t *testing.T) {
	f := survey153Fixture(t)
	var inbox []db.Mail
	seen := map[uint32]bool{}
	for _, row := range f.rows {
		id := row.ConfigID
		if seen[id] {
			continue
		}
		seen[id] = true
		data, ok := surveys[id]
		if !ok || len(data.Bonus) == 0 || data.Name == "" {
			t.Fatalf("survey %d missing mail data", id)
		}
		f.level(t, row, 0)
		openForTest(t, row.ID)
		f.check(t, id, 0, inbox)
		must(t, f.take(t, id))
		next, err := f.g.DB.ListInboxMails(t.Context(), f.c.CommanderID)
		must(t, err)
		if len(next) != len(inbox)+1 {
			t.Fatalf("survey %d mails %d -> %d", id, len(inbox), len(next))
		}
		for _, old := range inbox {
			if !slices.ContainsFunc(next, func(m db.Mail) bool { return reflect.DeepEqual(m, old) }) {
				t.Fatalf("changed prior mail: %+v", old)
			}
		}
		for _, m := range next {
			if slices.ContainsFunc(inbox, func(old db.Mail) bool { return old.ID == m.ID }) {
				continue
			}
			if m.Title != data.Name || !slices.Equal(m.Attachments, data.Bonus) {
				t.Fatalf("survey %d mail %+v want %+v", id, m, data)
			}
			t.Logf("survey %d: %s %v", id, m.Title, m.Attachments)
		}
		inbox = next
		f.check(t, id, 1, inbox)
		must(t, f.take(t, id))
		f.check(t, id, 1, inbox)
	}
}

func TestSurvey153Rollback(t *testing.T) {
	f := survey153Fixture(t)
	row := f.rows[0]
	id := row.ConfigID
	openForTest(t, row.ID)
	f.level(t, row, 0)
	data := surveys[id]
	if len(data.Bonus) == 0 {
		t.Fatal("need a mail attachment")
	}
	t.Cleanup(func() { surveys[id] = data })
	bad := data
	bad.Bonus = slices.Clone(data.Bonus)
	bad.Bonus[0][2] = 0 // Mail.check refuses this attachment after AddSurveyDone.
	surveys[id] = bad
	if err := f.take(t, id); err == nil {
		t.Fatal("expected mail validation error")
	}
	f.check(t, id, 0, nil)
	surveys[id] = data
	must(t, f.take(t, id))
	mails, err := f.g.DB.ListInboxMails(t.Context(), f.c.CommanderID)
	must(t, err)
	if len(mails) != 1 || !slices.Equal(mails[0].Attachments, data.Bonus) {
		t.Fatalf("retry: %+v", mails)
	}
	f.check(t, id, 1, mails)
}
