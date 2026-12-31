// Query bindings for queries/records.sql.
package db

import "context"

type CommanderRecord struct {
	CommanderID  uint32
	Attacks      uint32
	Wins         uint32
	Exercises    uint32
	ExerciseWins uint32
	Commissions  uint32
	BestRank     uint32
}

type AddRecordsParams CommanderRecord

const getRecords = `-- name: GetRecords :one
SELECT commander_id, attacks, wins, exercises, exercise_wins, commissions, best_rank
FROM commander_records WHERE commander_id = ?
`

func (q *Queries) GetRecords(ctx context.Context, commanderID uint32) (CommanderRecord, error) {
	var r CommanderRecord
	err := q.db.QueryRowContext(ctx, getRecords, commanderID).Scan(
		&r.CommanderID, &r.Attacks, &r.Wins, &r.Exercises, &r.ExerciseWins, &r.Commissions, &r.BestRank,
	)
	return r, err
}

const addRecords = `-- name: AddRecords :exec
INSERT INTO commander_records (commander_id, attacks, wins, exercises, exercise_wins, commissions, best_rank)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (commander_id) DO UPDATE SET
    attacks = attacks + excluded.attacks,
    wins = wins + excluded.wins,
    exercises = exercises + excluded.exercises,
    exercise_wins = exercise_wins + excluded.exercise_wins,
    commissions = commissions + excluded.commissions,
    best_rank = max(best_rank, excluded.best_rank)
`

func (q *Queries) AddRecords(ctx context.Context, arg AddRecordsParams) error {
	_, err := q.db.ExecContext(ctx, addRecords, arg.CommanderID, arg.Attacks, arg.Wins,
		arg.Exercises, arg.ExerciseWins, arg.Commissions, arg.BestRank)
	return err
}
