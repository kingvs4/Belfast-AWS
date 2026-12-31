-- name: GetCgPainting :one
SELECT commander_id, current_id, owned
FROM commander_cg_paintings
WHERE commander_id = ?;

-- name: SetCgPainting :exec
INSERT INTO commander_cg_paintings (commander_id, current_id) VALUES (?, ?)
ON CONFLICT (commander_id) DO UPDATE SET current_id = excluded.current_id;

-- name: SetCgPaintingsOwned :exec
INSERT INTO commander_cg_paintings (commander_id, owned) VALUES (?, ?)
ON CONFLICT (commander_id) DO UPDATE SET owned = excluded.owned;
