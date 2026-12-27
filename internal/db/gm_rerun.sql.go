// Written by hand in the shape sqlc gives (sqlc isn't available offline); the
// source is queries/gm_rerun.sql, and generating it again gives these
// functions.
// source: gm_rerun.sql

package db

import (
	"context"
)

const gMCountRemasterPicks = `-- name: GMCountRemasterPicks :one
SELECT COUNT(*) FROM commander_remasters WHERE remaster_id = ?1
`

func (q *Queries) GMCountRemasterPicks(ctx context.Context, remasterID uint32) (int64, error) {
	row := q.db.QueryRowContext(ctx, gMCountRemasterPicks, remasterID)
	var count int64
	err := row.Scan(&count)
	return count, err
}

const gMCountRemasterPicksAt = `-- name: GMCountRemasterPicksAt :one
SELECT COUNT(*) FROM commander_remasters WHERE remaster_id = ?1 AND timer_id = ?2
`

type GMCountRemasterPicksAtParams struct {
	RemasterID uint32
	TimerID    uint32
}

func (q *Queries) GMCountRemasterPicksAt(ctx context.Context, arg GMCountRemasterPicksAtParams) (int64, error) {
	row := q.db.QueryRowContext(ctx, gMCountRemasterPicksAt, arg.RemasterID, arg.TimerID)
	var count int64
	err := row.Scan(&count)
	return count, err
}

const gMDeleteCommanderRemasterAtTimer = `-- name: GMDeleteCommanderRemasterAtTimer :execrows
DELETE FROM commander_remasters WHERE commander_id = ?1 AND timer_id = ?2
`

type GMDeleteCommanderRemasterAtTimerParams struct {
	CommanderID uint32
	TimerID     uint32
}

func (q *Queries) GMDeleteCommanderRemasterAtTimer(ctx context.Context, arg GMDeleteCommanderRemasterAtTimerParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, gMDeleteCommanderRemasterAtTimer, arg.CommanderID, arg.TimerID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
