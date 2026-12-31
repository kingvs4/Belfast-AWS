-- name: ListActiveAttireFrames :many
SELECT f.drop_type, f.frame_id, coalesce(e.expires_at, 0) AS expires_at
FROM attire_frames AS f LEFT JOIN attire_frame_expiry AS e USING (commander_id, drop_type, frame_id)
WHERE f.commander_id = ? AND (e.expires_at IS NULL OR e.expires_at > sqlc.arg(now))
ORDER BY f.drop_type, f.frame_id;

-- name: GetAttireFrameEnd :one
SELECT coalesce(e.expires_at, 0) AS expires_at
FROM attire_frames AS f LEFT JOIN attire_frame_expiry AS e USING (commander_id, drop_type, frame_id)
WHERE f.commander_id = ? AND f.drop_type = ? AND f.frame_id = ?;

-- name: SetAttireFrameEnd :exec
INSERT INTO attire_frame_expiry (commander_id, drop_type, frame_id, expires_at) VALUES (?, ?, ?, ?)
ON CONFLICT (commander_id, drop_type, frame_id) DO UPDATE SET expires_at = excluded.expires_at;
