package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestVote51168CampaignWins(t *testing.T) {
	g, player, client, fleet := dutyFixture(t)
	ctx := context.Background()
	id := player.ID
	const act = 51168
	tasks := []uint32{27624, 27625, 27626}
	for i, group := range []uint32{50108, 119901, 80503} {
		cfg := taskConfigs[tasks[i]]
		if cfg.SubType != 18 || cfg.TargetNum != 5 || !slices.Equal(cfg.target.ids, []uint32{group}) {
			t.Fatalf("task %d: %+v", tasks[i], cfg)
		}
	}

	// Two forms of 50108, plus the other two target groups. The second
	// fleet has only the control ship, 101171.
	var ships []uint32
	for _, template := range []uint32{501081, 501084, 1199011, 805031} {
		ship, err := g.DB.CreateShip(ctx, NewShip(id, template))
		must(t, err)
		ships = append(ships, ship.ID)
	}
	fleet.MainTeam[0].ShipList = ships
	if dutySortie(t, g, player, client, fleet, 0, nil) == nil {
		t.Fatal("campaign sortie refused")
	}
	fight := func(team, score uint32, participants []uint32) {
		t.Helper()
		session := lifecycleChapter(t, g, id)
		pos := session.group(team).GetPos()
		enemy := session.template.enemies[0].id
		setCell(session.cell(pos.GetRow(), pos.GetColumn()), attachEnemy, enemy, cellFlagActive)
		must(t, session.save(ctx, g.DB.Queries, id))
		start := &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), ShipIdList: participants}
		must(t, g.handleBeginStage(client, start))
		_, err := g.DB.CampaignBattleBeginning(ctx, id)
		must(t, err)
		end := &protobuf.CS_40003{System: start.System, Data: start.Data, Score: proto.Uint32(score)}
		for _, ship := range participants {
			end.Statistics = append(end.Statistics, &protobuf.STATISTICSINFO{
				ShipId: proto.Uint32(ship), HpRest: proto.Uint32(fullHP), DamageCause: proto.Uint32(100),
			})
		}
		must(t, g.handleFinishStage(client, end))
		if _, err := g.DB.CampaignBattleBeginning(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("battle failed to settle: %v", err)
		}
		// Replaying the same finish cannot earn another win.
		must(t, g.handleFinishStage(client, end))
	}
	check := func(want ...uint32) {
		t.Helper()
		info := afInit(t, g, id, act)
		for i, task := range tasks {
			if got, ok := afProgress(info, task); !ok || got != want[i] {
				t.Fatalf("task %d: got %d listed=%v, want %d", task, got, ok, want[i])
			}
		}
	}

	check(0, 0, 0)
	fight(2, scoreS, fleet.MainTeam[1].ShipList)
	fight(1, scoreC, ships)
	check(0, 0, 0)
	fight(1, scoreA, ships[:2])
	check(1, 0, 0)
	fight(1, scoreS, ships[2:])
	check(1, 1, 1)
	for range 3 {
		fight(1, scoreS, ships)
	}
	check(4, 4, 4)
	before := walletPT(t, g, id, 66134)
	afSubmit(t, g, client, act, tasks...)
	check(4, 4, 4)
	if walletPT(t, g, id, 66134) != before {
		t.Fatal("paid before five wins")
	}
	fight(1, scoreS, ships)
	check(5, 5, 5)
	afSubmit(t, g, client, act, tasks...)
	client = &connection.Client{CommanderID: id}
	info := afInit(t, g, id, act)
	for _, task := range tasks {
		if _, active := afProgress(info, task); active || !slices.Contains(info.GetFinishIds(), task) {
			t.Fatalf("task %d not claimed at relog: %v", task, info)
		}
	}
	if got := walletPT(t, g, id, 66134); got != before+3 {
		t.Fatalf("training points %d, want %d", got, before+3)
	}
	afSubmit(t, g, client, act, tasks...)
	if walletPT(t, g, id, 66134) != before+3 {
		t.Fatal("repeat claim changed training points")
	}
}
