-- name: AddShipVictory :exec
INSERT INTO ship_victories (ship_id, victories) VALUES (?, 1)
ON CONFLICT (ship_id) DO UPDATE SET victories = victories + 1;

-- name: SetMetaTask :exec
INSERT INTO ship_meta_tasks (ship_id, skill_id, task_id, level, finished) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (ship_id, skill_id, task_id) DO UPDATE SET level = excluded.level, finished = excluded.finished;

-- name: ListMetaTasks :many
SELECT ship_id, skill_id, task_id, level, finished FROM ship_meta_tasks
WHERE ship_id = ? ORDER BY skill_id, task_id;

-- name: ListShipVictories :many
SELECT v.ship_id, v.victories FROM ship_victories v JOIN ships s ON s.id = v.ship_id
WHERE s.commander_id = ?;

-- name: ListStudyingMetaShips :many
SELECT t.ship_id FROM ship_meta_tactics t JOIN ships s ON s.id = t.ship_id
WHERE s.commander_id = ? AND t.skill_id <> 0 ORDER BY t.ship_id;
