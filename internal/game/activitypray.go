package game

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 社区修复补丁 16 (2026-12-07): ACTIVITY_TYPE_BUILDSHIP_PRAY (55), the wish
// pool of activity 51151 (ActivityConst.ACTIVITY_PRAY_POOL, sharecfg
// activity_const).
//
// Client (view/praypool/*, PrayPoolBuildCommand, PrayProxy, ActivityOperation-
// Command), static: the page lets the commander pick one of the 3 pools of
// activity_ship_create and pickup_num (2) of its pickup_list ships:
//   CS_11202 cmd 1: arg1 pool, arg2 and arg3 the two ships. Result 0 moves the
//     page on to the build step, which is restored on login when the
//     activity's data1 is a pool id (PrayPoolMediator) and data1_list holds
//     the two ships.
//   CS_11202 cmd 2: arg1 builds, arg2 0 (arg2 1 would be a ticket: the page
//     never sends it) in the material pool activity_ship_create.create_id
//     (ship_data_create_material 6/7/8, "祈愿"), paid in gold and items like
//     the permanent pools; the reply carries the builds.
// The two chosen ships are the rate-up ones of that pool. The page shows the
// chance of a chosen ship by its rarity as images; activity_ship_create's
// ratio_display has one number per rarity from 2 up (4 for the light pool, 5
// for the others, the last 120 = the 1.2% of the one ultra rare share): it is
// read as the chance of a chosen ship of that rarity, in units of 1/10000.
// This scale is inferred from the displayed ultra rare rate.

const activityTypeBuildPray = 55

type prayRow struct {
	ID           uint32   `json:"id"`
	ActivityID   uint32   `json:"activity_id"`
	CreateID     uint32   `json:"create_id"`
	PickupNum    uint32   `json:"pickup_num"`
	PickupList   []uint32 `json:"pickup_list"`
	RatioDisplay []uint32 `json:"ratio_display"`
}

var (
	prayRows map[uint32]prayRow
	prayOn   bool
)

func loadPrayData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_ship_create", &prayRows))
	prayOn = on && err == nil
	return err
}

// prayPoolOf is the pool row of a wish pool activity this implements.
func prayPoolOf(config activityConfig, pool uint32) (prayRow, bool) {
	if !prayOn || config.Type != activityTypeBuildPray {
		return prayRow{}, false
	}
	row, ok := prayRows[pool]
	return row, ok && row.ActivityID == config.ID && row.PickupNum > 0 && row.CreateID != 0
}

// prayDraw is the draw of the pool with the chosen ships as the rate-up ones,
// nil when the choice can't be drawn (a ship that isn't in the pool's
// pickup_list, can't be built, or has no chance for its rarity).
func prayDraw(config activityConfig, pool uint32, ships []uint32) (*activityBuildDraw, prayRow) {
	row, ok := prayPoolOf(config, pool)
	if !ok || uint32(len(ships)) != row.PickupNum {
		return nil, row
	}
	var weights [][]uint32
	for i, ship := range ships {
		template, known := shipTemplates[ship]
		index := int(template.Rarity) - shipRarityGray
		if !known || !slices.Contains(row.PickupList, ship) || slices.Contains(ships[:i], ship) ||
			index < 0 || index >= len(row.RatioDisplay) || row.RatioDisplay[index] == 0 {
			return nil, row
		}
		weights = append(weights, []uint32{ship, row.RatioDisplay[index]})
	}
	raw, err := json.Marshal(weights)
	if err != nil {
		return nil, row
	}
	return activityBuildSetup(activityConfig{ID: config.ID, ConfigID: row.CreateID, ConfigData: raw}), row
}

// prayChoose is cmd 1: the pool and the two ships, once.
func (tx *Tx) prayChoose(config activityConfig, req *protobuf.CS_11202, now time.Time) error {
	if running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, config.ID, now); err != nil || !running {
		if err != nil {
			return err
		}
		return errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	ships := []uint32{req.GetArg2(), req.GetArg3()}
	if state.Data1 != 0 || len(state.Data1List) != 0 {
		return errRefused // chosen already; the page has no way to choose again
	}
	if draw, _ := prayDraw(config, req.GetArg1(), ships); draw == nil {
		return errRefused
	}
	state.Data1 = req.GetArg1()
	state.Data1List = ships
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// prayBuild is cmd 2: count builds in the chosen pool.
func (tx *Tx) prayBuild(config activityConfig, req *protobuf.CS_11202, now time.Time) ([]db.Build, error) {
	count := req.GetArg1()
	if running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, config.ID, now); err != nil || !running {
		if err != nil {
			return nil, err
		}
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	draw, row := prayDraw(config, state.Data1, state.Data1List)
	if draw == nil || req.GetArg2() != 0 || count < 1 || count > maxBuilds {
		return nil, errRefused
	}
	builds, err := tx.ListBuilds(tx.ctx, tx.commanderID)
	if err != nil {
		return nil, err
	}
	if len(builds)+int(count) > maxBuilds {
		return nil, errRefused
	}
	if err := tx.SpendResource(ResourceGold, draw.pool.Gold*count); err != nil {
		return nil, err
	}
	if err := tx.SpendItem(draw.pool.Item, draw.pool.ItemCount*count); err != nil {
		return nil, err
	}
	var started []db.Build
	for range count {
		template, duration := draw.roll()
		start := buildStart(builds, now.Unix())
		build, err := tx.CreateBuild(tx.ctx, db.CreateBuildParams{
			CommanderID: tx.commanderID,
			PoolID:      row.CreateID,
			TemplateID:  template,
			Duration:    duration,
			FinishTime:  start + int64(duration),
		})
		if err != nil {
			return nil, err
		}
		builds = append(builds, build)
		started = append(started, build)
	}
	tx.event(TaskEvent{SubType: TaskSubBuild, Count: count})
	return started, tx.addBuildPoints(int64(draw.pool.ExchangeCount) * int64(count))
}

// prayOperation answers CS_11202 of the wish pool.
func (game *Game) prayOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	now := time.Now()
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	switch req.GetCmd() {
	case 1:
		err = game.tx(ctx, client, func(tx *Tx) error { return tx.prayChoose(config, req, now) })
	case 2:
		var started []db.Build
		err = game.tx(ctx, client, func(tx *Tx) (err error) {
			started, err = tx.prayBuild(config, req, now)
			return err
		})
		if err == nil {
			for _, build := range started {
				reply.Build = append(reply.Build, buildInfo(build))
			}
		}
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
