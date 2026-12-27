package db

import (
	"context"
	"database/sql"
)

// 补丁 101 (2026-12-12): the popularity election's in-game votes, server-wide
// (game/activityvote.go, votes.go): the votes each candidate (ship group or
// activity_vote_virtual_ship_data id) got in each stage (activity_vote id).
// Shared with the CN compatibility relay: user_version stays at 99, the table
// is created here, like world_boss_social.go.
func createVoteTallySchema(conn *sql.DB) error {
	_, err := conn.Exec(`CREATE TABLE IF NOT EXISTS vote_tallies_v1 (
		stage INTEGER NOT NULL,
		candidate INTEGER NOT NULL,
		votes INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(stage,candidate));`)
	return err
}

// AddVoteTally adds count votes to candidate in stage.
func (q *Queries) AddVoteTally(ctx context.Context, stage, candidate, count uint32) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO vote_tallies_v1(stage,candidate,votes) VALUES(?,?,?)
		ON CONFLICT(stage,candidate) DO UPDATE SET votes=votes+excluded.votes`, stage, candidate, count)
	return err
}

// VoteTallies are the votes of each candidate of stage that got any.
func (q *Queries) VoteTallies(ctx context.Context, stage uint32) (map[uint32]uint32, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT candidate,votes FROM vote_tallies_v1 WHERE stage=?`, stage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tallies := map[uint32]uint32{}
	for rows.Next() {
		var candidate, votes uint32
		if err := rows.Scan(&candidate, &votes); err != nil {
			return nil, err
		}
		tallies[candidate] = votes
	}
	return tallies, rows.Err()
}
