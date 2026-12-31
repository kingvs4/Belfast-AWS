package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 58 (2026-12-09). Check how event pages share chapters with reruns
// and how the server resolves their configuration.

// the 29 type 12 pages whose chapters' act_id names another activity: the
// original pages and their reruns list the same chapters, the chapters have
// only one act_id.
var pendingChapterPages = map[uint32]uint32{
	4940: 50213, 4967: 50166, 4968: 50167, 5001: 50222, 5002: 50223, 5131: 50326, 5132: 50327,
	5221: 50461, 5222: 50462, 5331: 51033, 5332: 51034, 5521: 1000003, 5522: 1000004,
	5562: 1000023, 5563: 1000024, 5711: 1000043, 5712: 1000044, 5821: 1000063, 5822: 1000064,
	5901: 50825, 5941: 1000083, 5942: 1000084, 50081: 1000103, 50082: 1000104, 50114: 1000123,
	50115: 1000124, 50181: 51601, 50281: 1000143, 50282: 1000144,
}

func TestPendingChapterPagesShareTheirRerunsChapters(t *testing.T) {
	fullManualFixture(t)
	if len(pendingChapterPages) != 29 {
		t.Fatalf("%d pages listed", len(pendingChapterPages))
	}
	differ := 0
	for page, rerun := range pendingChapterPages {
		config, ok := activitySnapshot().configs[page]
		other, ok2 := activitySnapshot().configs[rerun]
		if !ok || !ok2 || config.Type != 12 || other.Type != 12 {
			t.Errorf("page %d / rerun %d: %+v / %+v", page, rerun, config, other)
			continue
		}
		ids := gamedata.IDs(config.ConfigData)
		if len(ids) == 0 {
			t.Errorf("page %d lists no chapter", page)
		}
		for _, id := range ids {
			template := chapterTemplates[id]
			if template == nil {
				t.Errorf("page %d: chapter %d is not served", page, id)
			}
		}
		if !slices.Equal(ids, gamedata.IDs(other.ConfigData)) {
			differ++
			// the three pages whose rerun regroups the chapters (5131/5132, 50181)
			if page != 5131 && page != 5132 && page != 50181 {
				t.Errorf("page %d lists other chapters than its rerun %d", page, rerun)
			}
		}
	}
	if differ != 3 {
		t.Fatalf("%d pages differ from their rerun, the reading found 3", differ)
	}
}

// type 23 is an empty shell whose config_id is a puzzle (type 21, patch 48)
func TestPendingType23ShellsLinkPuzzles(t *testing.T) {
	fullManualFixture(t)
	for shell, puzzle := range map[uint32]uint32{5266: 5267, 5878: 5879, 50492: 50493} {
		config := activitySnapshot().configs[shell]
		if config.Type != 23 || config.ConfigID != puzzle || len(gamedata.IDs(config.ConfigData)) != 0 {
			t.Errorf("shell %d: %+v", shell, config)
		}
		if activitySnapshot().configs[puzzle].Type != activityTypePuzzle {
			t.Errorf("shell %d: activity %d is type %d, want the puzzle type", shell, puzzle, activitySnapshot().configs[puzzle].Type)
		}
	}
}

// the two light login pages: a sign-in gives its build tickets, which the
// ticket activity next to it (type 80) shows in data1
func TestPendingLightLoginGivesBuildTickets(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	for login, ticketAct := range map[uint32]uint32{50383: 50384, 50822: 50823} {
		openForTest(t, login)
		openForTest(t, ticketAct)
		if got := activityPTInfo(t, game, player, ticketAct).GetData1(); got != 0 {
			t.Fatalf("%d starts at %d tickets", ticketAct, got)
		}
		if err := game.handleActivityOperation(client, ops(login, 1, 0, 0)); err != nil {
			t.Fatal(err)
		}
		if got := activityPTInfo(t, game, player, ticketAct).GetData1(); got != 3 {
			t.Fatalf("%d after the first sign-in of %d: %d tickets, want 3", ticketAct, login, got)
		}
		_ = game.handleActivityOperation(client, ops(login, 1, 0, 0)) // the same day: refused
		if got := activityPTInfo(t, game, player, ticketAct).GetData1(); got != 3 {
			t.Fatalf("a second sign-in on the same day gave tickets: %d", got)
		}
	}
}

// the two mini games the matrix doubted: their hubs have a row, run with
// their activity, as the other thirty do
func TestPendingMiniGameHubsAreLikeTheOthers(t *testing.T) {
	fullManualFixture(t)
	for act, hub := range map[uint32]uint32{5681: 59, 5765: 61} {
		config := activitySnapshot().configs[act]
		row, ok := miniGameHub[hub]
		if config.Type != 57 || config.ConfigID != hub || !ok || row.ActID != act {
			t.Errorf("activity %d: config %+v hub %+v ok=%v", act, config, row, ok)
		}
	}
}
