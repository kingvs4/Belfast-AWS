package game

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 138: the commander manual (handbook.go) from CS_22304, claiming a
// page's pt reward, which no test sent before, along with what it counts on:
// handbookTaskClaimed (a claimed task finishing on its pages) and the login
// push SC_22300 (handbookLoginPush, whose message can be read). No change to
// the game code. The data: page 100101 has one task_list entry of 8 page
// tasks, target {8}, drop_client {{2, 20001, 20}}; page 100201 is unlocked
// by task 23510 (target {8}, 400 x item 59900).

const (
	hb138Page   = 100101
	hb138Locked = 100201
	hb138Unlock = 23510
)

func hb138Client(t *testing.T) (*Game, *connection.Client, db.Commander) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	manualSQL(t, g, "DELETE FROM commander_handbook_pages WHERE commander_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM commander_handbook_finished WHERE commander_id = ?", player.ID)
	return g, &connection.Client{CommanderID: player.ID}, player
}

// hb138Tasks are page's page tasks.
func hb138Tasks(page uint32) []uint32 {
	return handbookPageConfigs[page].TaskList[0][0]
}

func hb138Claimed(t *testing.T, g *Game, id uint32, tasks ...uint32) []TaskEvent {
	t.Helper()
	var events []TaskEvent
	for _, task := range tasks {
		evs, err := handbookTaskClaimed(context.Background(), g.DB.Queries, id, task)
		must(t, err)
		events = append(events, evs...)
	}
	return events
}

func hb138Award(t *testing.T, g *Game, c *connection.Client, page uint32) {
	t.Helper()
	must(t, g.handleHandbookPtAward(c, &protobuf.CS_22304{Id: proto.Uint32(page)}))
}

// hb138Push is the page as the login push shows it (nil when absent) and
// the whole push.
func hb138Push(t *testing.T, g *Game, player db.Commander, page uint32) (*protobuf.TUTHANDBOOK, *protobuf.SC_22300) {
	t.Helper()
	msg, err := g.handbookLoginPush(context.Background(), player)
	must(t, err)
	for _, h := range msg.GetHandbooks() {
		if h.GetId() == page {
			return h, msg
		}
	}
	return nil, msg
}

func TestHB138Data(t *testing.T) {
	fullManualFixture(t)
	page := handbookPageConfigs[hb138Page]
	if len(page.TaskList) != 1 || len(hb138Tasks(hb138Page)) != 8 || !slices.Equal(page.Target, []uint32{8}) ||
		len(page.DropClient) != 1 || !slices.Equal(page.DropClient[0][0], []uint32{2, 20001, 20}) {
		t.Fatalf("page %d: %+v", hb138Page, page)
	}
	locked := handbookPageConfigs[hb138Locked]
	if !slices.Equal(locked.Unlock, []uint32{hb138Unlock}) || locked.isPageTask(hb138Unlock) {
		t.Fatalf("page %d: %+v", hb138Locked, locked)
	}
	for _, task := range hb138Tasks(hb138Page) {
		if !page.isPageTask(task) || locked.isPageTask(task) {
			t.Fatalf("task %d", task)
		}
	}
}

func TestHB138Claimed(t *testing.T) {
	g, _, player := hb138Client(t)
	tasks := hb138Tasks(hb138Page)
	// a page task: the page made, the task finished, one pt, one phase event
	events := hb138Claimed(t, g, player.ID, tasks[0])
	if len(events) != 1 || events[0].SubType != TaskSubHandbookPhase || events[0].Target != hb138Page || events[0].Count != 1 {
		t.Fatalf("events %+v", events)
	}
	h, msg := hb138Push(t, g, player, hb138Page)
	if h == nil || h.GetPt() != 1 || h.GetAward() != 0 || !slices.Equal(h.GetFinishedTaskIds(), tasks[:1]) || !slices.Equal(msg.GetFinishedTaskIds(), tasks[:1]) {
		t.Fatalf("push %v", msg)
	}
	// the same task again: nothing more
	if events := hb138Claimed(t, g, player.ID, tasks[0]); len(events) != 0 {
		t.Fatalf("again: %+v", events)
	}
	if h, _ := hb138Push(t, g, player, hb138Page); h.GetPt() != 1 || len(h.GetFinishedTaskIds()) != 1 {
		t.Fatalf("again: %v", h)
	}
	// an unlock task finishes on its page but earns no pt and no event
	if events := hb138Claimed(t, g, player.ID, hb138Unlock); len(events) != 0 {
		t.Fatalf("unlock: %+v", events)
	}
	h, msg = hb138Push(t, g, player, hb138Locked)
	if h == nil || h.GetPt() != 0 || !slices.Equal(h.GetFinishedTaskIds(), []uint32{hb138Unlock}) || !slices.Contains(msg.GetFinishedTaskIds(), hb138Unlock) {
		t.Fatalf("unlock push %v", msg)
	}
	// a task of no page: nothing
	if events := hb138Claimed(t, g, player.ID, 999999); len(events) != 0 {
		t.Fatalf("no page: %+v", events)
	}
	if _, msg := hb138Push(t, g, player, 0); len(msg.GetHandbooks()) != 2 || len(msg.GetFinishedTaskIds()) != 2 {
		t.Fatalf("no page: %v", msg)
	}
}

func TestHB138PtAward(t *testing.T) {
	g, c, player := hb138Client(t)
	tasks := hb138Tasks(hb138Page)
	item := func() uint32 { return msItem(t, g, player.ID, 20001) }
	start := item()
	state := func(name string, award, items uint32) {
		t.Helper()
		h, _ := hb138Push(t, g, player, hb138Page)
		if h.GetAward() != award || item() != items {
			t.Fatalf("%s: award %d, item %d (want %d, %d)", name, h.GetAward(), item(), award, items)
		}
	}
	// unknown page, a page never opened: refused, no page made
	hb138Award(t, g, c, 999999)
	hb138Award(t, g, c, hb138Page)
	if h, msg := hb138Push(t, g, player, hb138Page); h != nil || item() != start {
		t.Fatalf("unopened: %v, item %d", msg, item())
	}
	// 7 pt of 8: refused
	hb138Claimed(t, g, player.ID, tasks[:7]...)
	hb138Award(t, g, c, hb138Page)
	state("7 pt", 0, start)
	// unlock tasks finished on another page don't count
	hb138Claimed(t, g, player.ID, hb138Unlock)
	hb138Award(t, g, c, hb138Page)
	state("other page", 0, start)
	// 8 pt: the reward, once
	hb138Claimed(t, g, player.ID, tasks[7])
	hb138Award(t, g, c, hb138Page)
	state("8 pt", 1, start+20)
	hb138Award(t, g, c, hb138Page)
	state("again", 1, start+20)
	// the page with no pt: refused, its award unchanged
	hb138Award(t, g, c, hb138Locked)
	if h, _ := hb138Push(t, g, player, hb138Locked); h.GetAward() != 0 || msItem(t, g, player.ID, 59900) != 0 {
		t.Fatalf("locked: %v, item %d", h, msItem(t, g, player.ID, 59900))
	}
}
