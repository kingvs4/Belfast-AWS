package db

import (
	"context"
	"database/sql"
)

// Additive extension v1, independent of upstream PRAGMA user_version. This
// holds validated beginnings so a loss cannot be submitted twice or after a
// reconnect without a genuine beginning. It never changes the ship/save rows.
func createCampaignBattleSchema(conn *sql.DB) error {
	_, err := conn.Exec(`CREATE TABLE IF NOT EXISTS campaign_battle_beginnings_v1 (
		commander_id INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE,
		chapter_id INTEGER NOT NULL, expedition_id INTEGER NOT NULL,
		started_at INTEGER NOT NULL, ship_ids BLOB NOT NULL)`)
	return err
}

type CampaignBattleBeginning struct {
	ChapterID, ExpeditionID uint32
	StartedAt int64
	ShipIDs []byte
}

func (q *Queries) CampaignBattleBeginning(ctx context.Context, commander uint32) (CampaignBattleBeginning, error) {
	var b CampaignBattleBeginning
	err := q.db.QueryRowContext(ctx, `SELECT chapter_id,expedition_id,started_at,ship_ids
		FROM campaign_battle_beginnings_v1 WHERE commander_id=?`, commander).Scan(&b.ChapterID, &b.ExpeditionID, &b.StartedAt, &b.ShipIDs)
	return b, err
}

func (q *Queries) SaveCampaignBattleBeginning(ctx context.Context, commander uint32, b CampaignBattleBeginning) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO campaign_battle_beginnings_v1 VALUES(?,?,?,?,?)
		ON CONFLICT(commander_id) DO UPDATE SET chapter_id=excluded.chapter_id,
		expedition_id=excluded.expedition_id,started_at=excluded.started_at,ship_ids=excluded.ship_ids`,
		commander, b.ChapterID, b.ExpeditionID, b.StartedAt, b.ShipIDs)
	return err
}

func (q *Queries) DeleteCampaignBattleBeginning(ctx context.Context, commander uint32) error {
	_, err := q.db.ExecContext(ctx, "DELETE FROM campaign_battle_beginnings_v1 WHERE commander_id=?", commander)
	return err
}