package db

import (
	"context"
	"database/sql"
)

// Shared with the CN compatibility relay; leave upstream user_version at 99.
// Persisting the one-time marker prevents a second free finish even if the
// original cat is later consumed or tutorial story flags are restored.
func createCatTutorialSchema(conn *sql.DB) error {
	_, err := conn.Exec(`CREATE TABLE IF NOT EXISTS cline_cat_tutorial (
 commander_id INTEGER PRIMARY KEY REFERENCES commanders(id),
 box_id INTEGER NOT NULL, pool_id INTEGER NOT NULL, template_id INTEGER NOT NULL,
 begin_time INTEGER NOT NULL, original_finish_time INTEGER NOT NULL,
 applied_at INTEGER NOT NULL
);`)
	return err
}

func (q *Queries) HasCatTutorial(ctx context.Context, commander uint32) (bool, error) {
	var exists bool
	err := q.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cline_cat_tutorial WHERE commander_id=?)`, commander).Scan(&exists)
	return exists, err
}

func (q *Queries) SaveCatTutorial(ctx context.Context, box MeowfficerBox, now int64) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO cline_cat_tutorial VALUES(?,?,?,?,?,?,?)`,
		box.CommanderID, box.BoxID, box.PoolID, box.TemplateID, box.BeginTime, box.FinishTime, now)
	return err
}
