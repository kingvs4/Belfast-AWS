// Query bindings for queries/ship_research.sql.
package db

import "context"

type ShipVictory struct {
	ShipID    uint32
	Victories uint32
}

type ShipMetaTask struct {
	ShipID   uint32
	SkillID  uint32
	TaskID   uint32
	Level    uint32
	Finished uint32
}

type SetMetaTaskParams ShipMetaTask

func (q *Queries) AddShipVictory(ctx context.Context, shipID uint32) error {
	_, err := q.db.ExecContext(ctx, addShipVictory, shipID)
	return err
}

func (q *Queries) SetMetaTask(ctx context.Context, arg SetMetaTaskParams) error {
	_, err := q.db.ExecContext(ctx, setMetaTask, arg.ShipID, arg.SkillID, arg.TaskID, arg.Level, arg.Finished)
	return err
}

const addShipVictory = `-- name: AddShipVictory :exec
INSERT INTO ship_victories (ship_id, victories) VALUES (?, 1)
ON CONFLICT (ship_id) DO UPDATE SET victories = victories + 1
`

const setMetaTask = `-- name: SetMetaTask :exec
INSERT INTO ship_meta_tasks (ship_id, skill_id, task_id, level, finished) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (ship_id, skill_id, task_id) DO UPDATE SET level = excluded.level, finished = excluded.finished
`

const listMetaTasks = `-- name: ListMetaTasks :many
SELECT ship_id, skill_id, task_id, level, finished FROM ship_meta_tasks
WHERE ship_id = ? ORDER BY skill_id, task_id
`

func (q *Queries) ListMetaTasks(ctx context.Context, shipID uint32) ([]ShipMetaTask, error) {
	rows, err := q.db.QueryContext(ctx, listMetaTasks, shipID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ShipMetaTask
	for rows.Next() {
		var i ShipMetaTask
		if err := rows.Scan(&i.ShipID, &i.SkillID, &i.TaskID, &i.Level, &i.Finished); err != nil {
			return nil, err
		}
		result = append(result, i)
	}
	return result, rows.Err()
}

const listShipVictories = `-- name: ListShipVictories :many
SELECT v.ship_id, v.victories FROM ship_victories v JOIN ships s ON s.id = v.ship_id
WHERE s.commander_id = ?
`

func (q *Queries) ListShipVictories(ctx context.Context, commanderID uint32) ([]ShipVictory, error) {
	rows, err := q.db.QueryContext(ctx, listShipVictories, commanderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ShipVictory
	for rows.Next() {
		var i ShipVictory
		if err := rows.Scan(&i.ShipID, &i.Victories); err != nil {
			return nil, err
		}
		result = append(result, i)
	}
	return result, rows.Err()
}

const listStudyingMetaShips = `-- name: ListStudyingMetaShips :many
SELECT t.ship_id FROM ship_meta_tactics t JOIN ships s ON s.id = t.ship_id
WHERE s.commander_id = ? AND t.skill_id <> 0 ORDER BY t.ship_id
`

func (q *Queries) ListStudyingMetaShips(ctx context.Context, commanderID uint32) ([]uint32, error) {
	rows, err := q.db.QueryContext(ctx, listStudyingMetaShips, commanderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []uint32
	for rows.Next() {
		var i uint32
		if err := rows.Scan(&i); err != nil {
			return nil, err
		}
		result = append(result, i)
	}
	return result, rows.Err()
}
