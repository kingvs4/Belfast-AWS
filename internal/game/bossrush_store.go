package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Fleet edits apply to the next round. Keep the actual replies for SC_40009
// so reloading a round never has to recalculate exp or replay task events.
type bossRushProgress struct {
	Expeditions []uint32             `json:"expeditions"`
	Surface     [][]uint32           `json:"surface"`
	Submarine   []uint32             `json:"submarine"`
	Results     []*protobuf.SC_40004 `json:"results"`
	EndOil      uint32               `json:"end_oil"`
	PendingID   int64                `json:"pending_id"`
	Lost        bool                 `json:"lost"`
	Settled     bool                 `json:"settled"`
}

const (
	bossRushSingle   = 1
	bossRushMultiple = 2
)

func (tx *Tx) saveBossRush(run *bossRushRun) error {
	data, err := json.Marshal(run.bossRushProgress)
	if err != nil {
		return err
	}
	row := db.SaveBossRushParams{
		CommanderID: tx.commanderID, ActivityID: run.activity, SeriesID: run.series,
		Mode: bossRushSingle, StartedAt: run.startedAt.Unix(), Battles: string(data),
	}
	if run.multi {
		row.Mode = bossRushMultiple
	}
	return tx.SaveBossRush(tx.ctx, row)
}

// A settled row is kept for the last round. Only a new cmd 1 replaces it.
func loadBossRush(ctx context.Context, q *db.Queries, commanderID uint32) (*bossRushRun, error) {
	row, err := q.GetBossRush(ctx, commanderID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var progress bossRushProgress
	if json.Unmarshal([]byte(row.Battles), &progress) != nil {
		return nil, errRefused
	}
	if progress.Settled {
		return nil, nil
	}
	config := activitySnapshot().configs[row.ActivityID]
	series, ok := bossRushServed(config, row.SeriesID)
	if !ok || row.StartedAt <= 0 || (row.Mode != bossRushSingle && row.Mode != bossRushMultiple) ||
		!slices.Equal(progress.Expeditions, series.Expedition) || len(progress.Surface) != len(series.Expedition) {
		return nil, errRefused
	}
	multi := row.Mode == bossRushMultiple
	if !validBossRushMode(series, multi) {
		return nil, errRefused
	}
	for _, team := range progress.Surface {
		if len(team) == 0 || (!multi && !slices.Equal(team, progress.Surface[0])) {
			return nil, errRefused
		}
	}
	for _, reply := range progress.Results {
		if reply == nil || reply.Result == nil || reply.GetResult() != 0 || len(reply.GetShipExpList()) == 0 {
			return nil, errRefused
		}
	}
	n := len(progress.Results)
	done := progress.Lost || n == len(progress.Expeditions)
	if n > len(progress.Expeditions) || (progress.Lost && n == 0) || progress.PendingID < 0 ||
		(done && progress.PendingID != 0) || ((n == 0 || series.Type == bossRushTypeEX) && progress.EndOil != 0) {
		return nil, errRefused
	}
	return &bossRushRun{
		activity: row.ActivityID, series: row.SeriesID, startedAt: time.Unix(row.StartedAt, 0),
		multi: multi, ex: series.Type == bossRushTypeEX, limit: series.UseOilLimit,
		bossRushProgress: progress, won: done && !progress.Lost,
	}, nil
}

func (tx *Tx) bossRush() (*bossRushRun, error) {
	run, err := loadBossRush(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errRefused
	}
	open, err := tx.rushActivityRunning(run.activity, time.Now())
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, errRefused
	}
	return run, nil
}

// Deleting the exact start and updating the round share the same transaction.
// Any subsequent refusal restores the start, including its paid oil and ships.
func (tx *Tx) consumeBossRushStart(run *bossRushRun, system, target uint32) (db.ConsumeBossRushBeginningRow, error) {
	start, err := tx.ConsumeBossRushBeginning(tx.ctx, db.ConsumeBossRushBeginningParams{
		CommanderID: tx.commanderID, System: system, Target: target, ID: run.PendingID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return start, errRefused
	}
	if err != nil {
		return start, err
	}
	run.PendingID = 0
	return start, nil
}

func (tx *Tx) quitBossRush(system uint32) error {
	run, err := loadBossRush(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil || run == nil || run.system() != system || run.PendingID == 0 {
		return err
	}
	if _, err := tx.consumeBossRushStart(run, system, run.Expeditions[len(run.Results)]); err != nil {
		return err
	}
	return tx.saveBossRush(run)
}
