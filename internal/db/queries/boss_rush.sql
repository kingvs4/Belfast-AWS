-- name: GetBossRush :one
SELECT commander_id, activity_id, series_id, mode, started_at, battles
FROM commander_boss_rush WHERE commander_id = ?;

-- name: SaveBossRush :exec
INSERT INTO commander_boss_rush (commander_id, activity_id, series_id, mode, started_at, battles)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (commander_id) DO UPDATE SET
    activity_id = excluded.activity_id, series_id = excluded.series_id,
    mode = excluded.mode, started_at = excluded.started_at, battles = excluded.battles;

-- name: CreateBossRushBeginning :one
INSERT INTO boss_rush_beginnings (commander_id, system, target, ships, start_oil)
VALUES (?, ?, ?, ?, ?) RETURNING id;

-- name: ConsumeBossRushBeginning :one
DELETE FROM boss_rush_beginnings
WHERE commander_id = ? AND system = ? AND target = ? AND id = ?
RETURNING ships, start_oil;

-- name: ClearBossRushBeginning :exec
DELETE FROM boss_rush_beginnings WHERE commander_id = ?;
