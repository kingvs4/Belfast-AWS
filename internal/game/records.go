package game

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ggmolly/belfast/internal/db"
)

// New commanders have no row until their first settlement. Rank 1 is the
// initial military rank, independent of the commander's current standing.
func commanderRecords(ctx context.Context, queries *db.Queries, commanderID uint32) (db.CommanderRecord, error) {
	records, err := queries.GetRecords(ctx, commanderID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.CommanderRecord{CommanderID: commanderID, BestRank: 1}, nil
	}
	return records, err
}

func (tx *Tx) addRecords(delta db.AddRecordsParams) error {
	delta.CommanderID = tx.commanderID
	delta.BestRank = max(delta.BestRank, 1)
	return tx.AddRecords(tx.ctx, delta)
}

// EventFinishCommand.OnFinish counts both ordinary and activity commissions.
func (tx *Tx) countCommission() error {
	tx.event(TaskEvent{SubType: TaskSubCommission, Count: 1})
	return tx.addRecords(db.AddRecordsParams{Commissions: 1})
}
