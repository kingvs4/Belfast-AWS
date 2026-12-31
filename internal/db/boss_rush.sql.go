// Query bindings for queries/boss_rush.sql.
package db

import "context"

type CommanderBossRush struct {
	CommanderID uint32
	ActivityID  uint32
	SeriesID    uint32
	Mode        uint32
	StartedAt   int64
	Battles     string
}

type SaveBossRushParams CommanderBossRush

type CreateBossRushBeginningParams struct {
	CommanderID uint32
	System      uint32
	Target      uint32
	Ships       string
	StartOil    uint32
}

type ConsumeBossRushBeginningParams struct {
	CommanderID uint32
	System      uint32
	Target      uint32
	ID          int64
}

const getBossRush = `-- name: GetBossRush :one
SELECT commander_id, activity_id, series_id, mode, started_at, battles
FROM commander_boss_rush WHERE commander_id = ?
`

func (q *Queries) GetBossRush(ctx context.Context, commanderID uint32) (CommanderBossRush, error) {
	var row CommanderBossRush
	err := q.db.QueryRowContext(ctx, getBossRush, commanderID).Scan(
		&row.CommanderID, &row.ActivityID, &row.SeriesID, &row.Mode, &row.StartedAt, &row.Battles,
	)
	return row, err
}

const saveBossRush = `-- name: SaveBossRush :exec
INSERT INTO commander_boss_rush (commander_id, activity_id, series_id, mode, started_at, battles)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (commander_id) DO UPDATE SET
    activity_id = excluded.activity_id, series_id = excluded.series_id,
    mode = excluded.mode, started_at = excluded.started_at, battles = excluded.battles
`

func (q *Queries) SaveBossRush(ctx context.Context, arg SaveBossRushParams) error {
	_, err := q.db.ExecContext(ctx, saveBossRush, arg.CommanderID, arg.ActivityID, arg.SeriesID,
		arg.Mode, arg.StartedAt, arg.Battles)
	return err
}

const createBossRushBeginning = `-- name: CreateBossRushBeginning :one
INSERT INTO boss_rush_beginnings (commander_id, system, target, ships, start_oil)
VALUES (?, ?, ?, ?, ?) RETURNING id
`

func (q *Queries) CreateBossRushBeginning(ctx context.Context, arg CreateBossRushBeginningParams) (int64, error) {
	var id int64
	err := q.db.QueryRowContext(ctx, createBossRushBeginning, arg.CommanderID, arg.System, arg.Target,
		arg.Ships, arg.StartOil).Scan(&id)
	return id, err
}

const consumeBossRushBeginning = `-- name: ConsumeBossRushBeginning :one
DELETE FROM boss_rush_beginnings
WHERE commander_id = ? AND system = ? AND target = ? AND id = ?
RETURNING ships, start_oil
`

type ConsumeBossRushBeginningRow struct {
	Ships    string
	StartOil uint32
}

func (q *Queries) ConsumeBossRushBeginning(ctx context.Context, arg ConsumeBossRushBeginningParams) (ConsumeBossRushBeginningRow, error) {
	var row ConsumeBossRushBeginningRow
	err := q.db.QueryRowContext(ctx, consumeBossRushBeginning, arg.CommanderID, arg.System,
		arg.Target, arg.ID).Scan(&row.Ships, &row.StartOil)
	return row, err
}

const clearBossRushBeginning = `-- name: ClearBossRushBeginning :exec
DELETE FROM boss_rush_beginnings WHERE commander_id = ?
`

func (q *Queries) ClearBossRushBeginning(ctx context.Context, commanderID uint32) error {
	_, err := q.db.ExecContext(ctx, clearBossRushBeginning, commanderID)
	return err
}
