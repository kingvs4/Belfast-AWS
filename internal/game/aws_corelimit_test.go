package game

import (
	"bytes"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func checkCoreBag(t *testing.T, g *Game, id, stock, used uint32) {
	t.Helper()
	msg, err := bag(t.Context(), g.DB.Queries, id)
	must(t, err)
	var got uint32
	for _, item := range msg.GetItemList() {
		if item.GetId() == 59010 {
			got = item.GetCount()
		}
	}
	limits := msg.GetLimitList()
	if got != stock || len(limits) != 1 || limits[0].GetId() != 59010 || limits[0].GetCount() != used {
		t.Fatalf("SC_15001: stock=%d limits=%v, want %d/%d", got, limits, stock, used)
	}
}

func TestSpecializedCoreMonth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, p, _ := fullManualFixture(t)
		ctx := t.Context()
		if specializedCoreCap != [2]uint32{59010, 5000} || itemSpecializedCore != 59010 {
			t.Fatal("CN core configuration changed")
		}
		midnight := time.Date(2027, 1, 1, 0, 0, 0, 0, gamedata.Zone())
		time.Sleep(time.Until(midnight.Add(-time.Second)))
		must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: p.ID, ItemID: 59010, Count: 8000}))
		checkCoreBag(t, g, p.ID, 8000, 0)
		// The task's real item is outside the virtual type 20 limit.
		direct := configDrops(taskConfigs[15953].awards)
		input := []*protobuf.DROPINFO{dropInfo(8, 59011, 4999), direct[0], dropInfo(8, 59011, math.MaxUint32), dropInfo(8, 59011, 1)}
		var paid []*protobuf.DROPINFO
		_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
			var err error
			paid, err = tx.grantDropsForReply(input, time.Now())
			return err
		})
		must(t, err)
		want := [][3]uint32{{8, 59011, 4999}, {2, 59010, 200}, {8, 59011, 1}}
		if !slices.Equal(dropsOf(paid), want) || input[2].GetNumber() != math.MaxUint32 {
			t.Fatalf("partial payout: %v", paid)
		}
		checkCoreBag(t, g, p.ID, 13200, 5000)
		boss := func(wantCore bool) {
			t.Helper()
			_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
				drops := scenarioDrops(&chapterTemplate{}, expeditionTemplate{Type: expeditionTypeBoss})
				var err error
				paid, err = tx.grantDropsForReply(drops, time.Now())
				return err
			})
			must(t, err)
			if slices.ContainsFunc(paid, isSpecializedCore) != wantCore || paid[len(paid)-1].GetId() != ResourceGold {
				t.Fatalf("boss payout: %v", paid)
			}
		}
		_, _, err = g.commit(ctx, p.ID, func(tx *Tx) error { return tx.SpendItem(59010, 100) })
		must(t, err)
		boss(false)
		checkCoreBag(t, g, p.ID, 13100, 5000)
		time.Sleep(time.Second)
		checkCoreBag(t, g, p.ID, 13100, 0)
		boss(true)
		checkCoreBag(t, g, p.ID, 13101, 1)
	})
}

func TestSpecializedCoreQueueAndRetire(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	manualSQL(t, g, `CREATE TRIGGER block_core BEFORE INSERT ON commander_items
		WHEN NEW.item_id = 59010 BEGIN SELECT RAISE(ABORT, 'stock interrupted'); END`)
	grant := func(n uint32) error {
		_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(8, 59011, n)})
		})
		return err
	}
	if err := grant(4997); err == nil || !strings.Contains(err.Error(), "stock interrupted") {
		t.Fatalf("expected rollback: %v", err)
	}
	checkCoreBag(t, g, p.ID, 0, 0)
	manualSQL(t, g, "DROP TRIGGER block_core")
	must(t, grant(4497))
	ship, err := g.DB.CreateShip(ctx, NewShip(p.ID, 207071))
	must(t, err)
	retire := &protobuf.CS_12004{ShipIdList: []uint32{ship.ID}}
	for range 2 {
		must(t, g.handleRetireShips(&connection.Client{CommanderID: p.ID}, retire))
		checkCoreBag(t, g, p.ID, 4997, 4997)
	}
	for _, project := range []uint32{1, 2} {
		must(t, g.DB.AddTechnologyQueue(ctx, db.AddTechnologyQueueParams{CommanderID: p.ID, TechID: project, FinishAt: 1}))
	}
	claim := func() *protobuf.SC_63016 {
		t.Helper()
		client := &connection.Client{CommanderID: p.ID}
		must(t, g.handleFinishResearchQueue(client, &protobuf.CS_63015{}))
		reader := bytes.NewReader(reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes())
		for reader.Len() > 0 {
			frame, err := protocol.ReadFrame(reader)
			must(t, err)
			if protocol.ParseHeader(frame).ID == 63016 {
				msg := new(protobuf.SC_63016)
				must(t, proto.Unmarshal(frame[protocol.HeaderSize:], msg))
				return msg
			}
		}
		t.Fatal("missing SC_63016")
		return nil
	}
	reply := claim()
	if reply.GetResult() != 0 || len(reply.GetDrops()) != 2 {
		t.Fatal(reply)
	}
	for i, project := range reply.GetDrops() {
		var cores []uint32
		for _, drop := range project.GetCommonList() {
			if isSpecializedCore(drop) {
				cores = append(cores, drop.GetNumber())
			}
		}
		if i == 0 && !slices.Equal(cores, []uint32{3}) || i == 1 && len(cores) != 0 {
			t.Fatalf("project %d: %v", i, cores)
		}
	}
	if again := claim(); again.GetResult() == 0 || len(again.GetDrops()) > 0 {
		t.Fatal(again)
	}
	checkCoreBag(t, g, p.ID, 5000, 5000)
}
