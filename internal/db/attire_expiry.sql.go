// Query bindings for queries/attire_expiry.sql.
package db

import "context"

const listActiveAttireFrames = `-- name: ListActiveAttireFrames :many
SELECT f.drop_type, f.frame_id, coalesce(e.expires_at, 0) AS expires_at
FROM attire_frames AS f LEFT JOIN attire_frame_expiry AS e USING (commander_id, drop_type, frame_id)
WHERE f.commander_id = ? AND (e.expires_at IS NULL OR e.expires_at > ?)
ORDER BY f.drop_type, f.frame_id
`

type ListActiveAttireFramesParams struct {
	CommanderID uint32
	Now         int64
}

type ListActiveAttireFramesRow struct {
	DropType  uint32
	FrameID   uint32
	ExpiresAt uint32
}

func (q *Queries) ListActiveAttireFrames(ctx context.Context, arg ListActiveAttireFramesParams) ([]ListActiveAttireFramesRow, error) {
	rows, err := q.db.QueryContext(ctx, listActiveAttireFrames, arg.CommanderID, arg.Now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var frames []ListActiveAttireFramesRow
	for rows.Next() {
		var f ListActiveAttireFramesRow
		if err := rows.Scan(&f.DropType, &f.FrameID, &f.ExpiresAt); err != nil {
			return nil, err
		}
		frames = append(frames, f)
	}
	return frames, rows.Err()
}

const getAttireFrameEnd = `-- name: GetAttireFrameEnd :one
SELECT coalesce(e.expires_at, 0) AS expires_at
FROM attire_frames AS f LEFT JOIN attire_frame_expiry AS e USING (commander_id, drop_type, frame_id)
WHERE f.commander_id = ? AND f.drop_type = ? AND f.frame_id = ?
`

type GetAttireFrameEndParams struct {
	CommanderID uint32
	DropType    uint32
	FrameID     uint32
}

func (q *Queries) GetAttireFrameEnd(ctx context.Context, arg GetAttireFrameEndParams) (uint32, error) {
	var end uint32
	err := q.db.QueryRowContext(ctx, getAttireFrameEnd, arg.CommanderID, arg.DropType, arg.FrameID).Scan(&end)
	return end, err
}

const setAttireFrameEnd = `-- name: SetAttireFrameEnd :exec
INSERT INTO attire_frame_expiry (commander_id, drop_type, frame_id, expires_at) VALUES (?, ?, ?, ?)
ON CONFLICT (commander_id, drop_type, frame_id) DO UPDATE SET expires_at = excluded.expires_at
`

type SetAttireFrameEndParams struct {
	CommanderID uint32
	DropType    uint32
	FrameID     uint32
	ExpiresAt   uint32
}

func (q *Queries) SetAttireFrameEnd(ctx context.Context, arg SetAttireFrameEndParams) error {
	_, err := q.db.ExecContext(ctx, setAttireFrameEnd, arg.CommanderID, arg.DropType, arg.FrameID, arg.ExpiresAt)
	return err
}
