-- name: GetRecords :one
SELECT commander_id, attacks, wins, exercises, exercise_wins, commissions, best_rank
FROM commander_records WHERE commander_id = ?;

-- name: AddRecords :exec
INSERT INTO commander_records (commander_id, attacks, wins, exercises, exercise_wins, commissions, best_rank)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (commander_id) DO UPDATE SET
    attacks = attacks + excluded.attacks,
    wins = wins + excluded.wins,
    exercises = exercises + excluded.exercises,
    exercise_wins = exercise_wins + excluded.exercise_wins,
    commissions = commissions + excluded.commissions,
    best_rank = max(best_rank, excluded.best_rank);
