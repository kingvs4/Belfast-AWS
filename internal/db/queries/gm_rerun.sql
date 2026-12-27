-- The back-office's Capsule Rerun management (internal/game/remastermanage.go).

-- name: GMDeleteCommanderRemasterAtTimer :execrows
DELETE FROM commander_remasters WHERE commander_id = ?1 AND timer_id = ?2;

-- name: GMCountRemasterPicks :one
SELECT COUNT(*) FROM commander_remasters WHERE remaster_id = ?1;

-- name: GMCountRemasterPicksAt :one
SELECT COUNT(*) FROM commander_remasters WHERE remaster_id = ?1 AND timer_id = ?2;
