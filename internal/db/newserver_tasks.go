package db

import (
	"context"
	"database/sql"
)

// Separate extension tables deliberately leave upstream user_version at 99.
// Their layout also retains the existing CN relay's daily baseline/claim history
// when testing a copy of a save that used that relay.
func createNewServerTaskSchema(conn *sql.DB) error {
	_, err := conn.Exec(`
CREATE TABLE IF NOT EXISTS cline_newserver_days (
 commander_id INTEGER NOT NULL, activity_id INTEGER NOT NULL,
 day TEXT NOT NULL, baseline TEXT NOT NULL,
 PRIMARY KEY (commander_id, activity_id)
);
CREATE TABLE IF NOT EXISTS cline_newserver_claims (
 commander_id INTEGER NOT NULL, task_id INTEGER NOT NULL,
 submit_time INTEGER NOT NULL, progress INTEGER NOT NULL,
 PRIMARY KEY (commander_id, task_id, submit_time)
);`)
	return err
}

type NewServerDay struct {
	Day, Baseline string
}

func (q *Queries) GetNewServerDay(ctx context.Context, commander, activity uint32) (NewServerDay, error) {
	var state NewServerDay
	err := q.db.QueryRowContext(ctx, `SELECT day,baseline FROM cline_newserver_days
 WHERE commander_id=? AND activity_id=?`, commander, activity).Scan(&state.Day, &state.Baseline)
	return state, err
}

func (q *Queries) SaveNewServerDay(ctx context.Context, commander, activity uint32, state NewServerDay) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO cline_newserver_days VALUES (?,?,?,?)
 ON CONFLICT(commander_id,activity_id) DO UPDATE SET day=excluded.day,baseline=excluded.baseline`,
		commander, activity, state.Day, state.Baseline)
	return err
}

func (q *Queries) ArchiveNewServerClaim(ctx context.Context, task CommanderTask) error {
	if task.SubmitTime == 0 {
		return nil
	}
	_, err := q.db.ExecContext(ctx, `INSERT OR IGNORE INTO cline_newserver_claims
 (commander_id,task_id,submit_time,progress) VALUES (?,?,?,?)`,
		task.CommanderID, task.TaskID, task.SubmitTime, task.Progress)
	return err
}

func (q *Queries) RenewNewServerTask(ctx context.Context, commander, task, now uint32) error {
	_, err := q.db.ExecContext(ctx, `UPDATE commander_tasks SET progress=0,submit_time=0,accept_time=?
 WHERE commander_id=? AND task_id=?`, now, commander, task)
	return err
}
