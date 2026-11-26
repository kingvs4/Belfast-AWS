package db

import (
	"context"
	"database/sql"
)

func createWorldBossSocialSchema(conn *sql.DB) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS world_boss_assist_attempts_v1 (
		commander_id INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE,
		day INTEGER NOT NULL, count INTEGER NOT NULL);
	CREATE TABLE IF NOT EXISTS world_boss_assist_participants_v1 (
		owner_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
		expires_at INTEGER NOT NULL,
		commander_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
		damage INTEGER NOT NULL DEFAULT 0, ships BLOB NOT NULL,
		pending_at INTEGER NOT NULL DEFAULT 0,
		template_id INTEGER NOT NULL, boss_level INTEGER NOT NULL,
		PRIMARY KEY(owner_id,expires_at,commander_id));`)
	if err != nil {
		return err
	}
	// Leave v1's eight/nine-column shape intact. New receipts live in v2;
	// importing is one-time, so reopening cannot resurrect spent receipts.
	var exists int
	if err := tx.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='world_boss_assist_participants_v2'").Scan(&exists); err != nil {
		return err
	}
	rows, err := tx.Query("PRAGMA table_info(world_boss_assist_participants_v1)")
	if err != nil {
		return err
	}
	hasKey := false
	for rows.Next() {
		var cid, notNull, primary int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		hasKey = hasKey || name == "battle_key"
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS world_boss_assist_generations_v1 (
		id INTEGER PRIMARY KEY AUTOINCREMENT, owner_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
		expires_at INTEGER NOT NULL, template_id INTEGER NOT NULL, boss_level INTEGER NOT NULL,
		retired INTEGER NOT NULL DEFAULT 0, defeated INTEGER NOT NULL DEFAULT 0);
	CREATE TABLE IF NOT EXISTS world_boss_assist_participants_v2 (
		owner_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
		expires_at INTEGER NOT NULL, commander_id INTEGER NOT NULL REFERENCES commanders(id) ON DELETE CASCADE,
		damage INTEGER NOT NULL DEFAULT 0, ships BLOB NOT NULL, pending_at INTEGER NOT NULL DEFAULT 0,
		template_id INTEGER NOT NULL, boss_level INTEGER NOT NULL, battle_key INTEGER NOT NULL DEFAULT 0,
		generation INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(owner_id,expires_at,commander_id,generation));
	CREATE TABLE IF NOT EXISTS world_boss_assist_last_keys_v1 (
		commander_id INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE, battle_key INTEGER NOT NULL);`)
	if err != nil {
		return err
	}
	if exists == 0 {
		key := "0"
		if hasKey {
			key = "battle_key"
		}
		_, err = tx.Exec(`INSERT INTO world_boss_assist_participants_v2
			(owner_id,expires_at,commander_id,damage,ships,pending_at,template_id,boss_level,battle_key,generation)
			SELECT owner_id,expires_at,commander_id,damage,ships,pending_at,template_id,boss_level,` + key + `,0
			FROM world_boss_assist_participants_v1`)
		if err != nil {
			return err
		}
		// Preserve the last old key before generation binding invalidates an
		// unverifiable imported pending receipt. A new begin must not reuse it.
		_, err = tx.Exec(`INSERT INTO world_boss_assist_last_keys_v1(commander_id,battle_key)
			SELECT p.commander_id,p.battle_key FROM world_boss_assist_participants_v2 p
			WHERE p.battle_key<>0 AND p.rowid=(SELECT rowid FROM world_boss_assist_participants_v2
			WHERE commander_id=p.commander_id ORDER BY pending_at DESC,rowid DESC LIMIT 1)
			ON CONFLICT(commander_id) DO NOTHING`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type WorldBossAssist struct {
	Owner, Commander, Damage, Template, Level, BattleKey uint32
	Generation                                           int64
	ExpiresAt, PendingAt                                 int64
	Ships                                                []byte
}

func (q *Queries) WorldBossAssistAttempts(ctx context.Context, commander uint32, day int64) (uint32, error) {
	var count uint32
	err := q.db.QueryRowContext(ctx, "SELECT count FROM world_boss_assist_attempts_v1 WHERE commander_id=? AND day=?", commander, day).Scan(&count)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return count, err
}

func (q *Queries) SpendWorldBossAssistAttempt(ctx context.Context, commander uint32, day int64) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO world_boss_assist_attempts_v1 VALUES(?,?,1)
		ON CONFLICT(commander_id) DO UPDATE SET count=CASE WHEN day=excluded.day THEN count+1 ELSE 1 END, day=excluded.day`, commander, day)
	return err
}

func (q *Queries) WorldBossAssists(ctx context.Context, owner uint32, expires int64) ([]WorldBossAssist, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT owner_id,expires_at,commander_id,damage,ships,pending_at,template_id,boss_level,battle_key
		,generation FROM world_boss_assist_participants_v2 WHERE owner_id=? AND expires_at=?
		AND generation=COALESCE((SELECT id FROM world_boss_assist_generations_v1 WHERE owner_id=? AND retired=0 ORDER BY id DESC LIMIT 1),0)
		ORDER BY damage DESC,commander_id`, owner, expires, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []WorldBossAssist
	for rows.Next() {
		var r WorldBossAssist
		if err := rows.Scan(&r.Owner, &r.ExpiresAt, &r.Commander, &r.Damage, &r.Ships, &r.PendingAt, &r.Template, &r.Level, &r.BattleKey, &r.Generation); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func (q *Queries) PendingWorldBossAssist(ctx context.Context, commander uint32) (WorldBossAssist, error) {
	var r WorldBossAssist
	err := q.db.QueryRowContext(ctx, `SELECT owner_id,expires_at,commander_id,damage,ships,pending_at,template_id,boss_level,battle_key
		,generation FROM world_boss_assist_participants_v2 WHERE commander_id=? AND pending_at<>0 ORDER BY pending_at DESC,generation DESC LIMIT 1`, commander).
		Scan(&r.Owner, &r.ExpiresAt, &r.Commander, &r.Damage, &r.Ships, &r.PendingAt, &r.Template, &r.Level, &r.BattleKey, &r.Generation)
	return r, err
}

func (q *Queries) SaveWorldBossAssist(ctx context.Context, r WorldBossAssist) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO world_boss_assist_participants_v2
		(owner_id,expires_at,commander_id,damage,ships,pending_at,template_id,boss_level,battle_key,generation) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(owner_id,expires_at,commander_id,generation) DO UPDATE SET damage=excluded.damage,ships=excluded.ships,
		pending_at=excluded.pending_at,template_id=excluded.template_id,boss_level=excluded.boss_level,battle_key=excluded.battle_key`,
		r.Owner, r.ExpiresAt, r.Commander, r.Damage, r.Ships, r.PendingAt, r.Template, r.Level, r.BattleKey, r.Generation)
	return err
}

func (q *Queries) ClearPendingWorldBossAssists(ctx context.Context, commander uint32) error {
	_, err := q.db.ExecContext(ctx, "UPDATE world_boss_assist_participants_v2 SET pending_at=0 WHERE commander_id=?", commander)
	return err
}

type WorldBossAssistGeneration struct {
	ID                     int64
	Owner, Template, Level uint32
	ExpiresAt              int64
	Retired, Defeated      bool
}

func (q *Queries) WorldBossAssistGeneration(ctx context.Context, id int64) (WorldBossAssistGeneration, error) {
	var g WorldBossAssistGeneration
	err := q.db.QueryRowContext(ctx, "SELECT id,owner_id,expires_at,template_id,boss_level,retired,defeated FROM world_boss_assist_generations_v1 WHERE id=?", id).
		Scan(&g.ID, &g.Owner, &g.ExpiresAt, &g.Template, &g.Level, &g.Retired, &g.Defeated)
	return g, err
}

// Call only in the request transaction. An explicit summon always starts a
// fresh generation, even if all public fields including expiry are identical.
func (q *Queries) EnsureWorldBossAssistGeneration(ctx context.Context, boss WorldBoss, fresh bool) (int64, error) {
	var id int64
	err := q.db.QueryRowContext(ctx, "SELECT id FROM world_boss_assist_generations_v1 WHERE owner_id=? AND retired=0 ORDER BY id DESC LIMIT 1", boss.CommanderID).Scan(&id)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	if err == nil && !fresh {
		g, err := q.WorldBossAssistGeneration(ctx, id)
		if err != nil {
			return 0, err
		}
		if g.ExpiresAt == boss.BossLastTime && g.Template == boss.BossTemplateID && g.Level == boss.BossLv {
			return id, nil
		}
	}
	if _, err := q.db.ExecContext(ctx, "UPDATE world_boss_assist_generations_v1 SET retired=1 WHERE owner_id=? AND retired=0", boss.CommanderID); err != nil {
		return 0, err
	}
	r, err := q.db.ExecContext(ctx, `INSERT INTO world_boss_assist_generations_v1(owner_id,expires_at,template_id,boss_level) VALUES(?,?,?,?)`, boss.CommanderID, boss.BossLastTime, boss.BossTemplateID, boss.BossLv)
	if err != nil {
		return 0, err
	}
	id, err = r.LastInsertId()
	if err != nil {
		return 0, err
	}
	if !fresh {
		// Imported public snapshots cannot establish the original generation.
		// Preserve pending time/ranking/ships, but require a new bound begin.
		_, err = q.db.ExecContext(ctx, `UPDATE world_boss_assist_participants_v2 SET generation=?,battle_key=0
			WHERE owner_id=? AND expires_at=? AND template_id=? AND boss_level=? AND generation=0`, id, boss.CommanderID, boss.BossLastTime, boss.BossTemplateID, boss.BossLv)
	}
	return id, err
}

func (q *Queries) RetireWorldBossAssistGeneration(ctx context.Context, boss WorldBoss) error {
	_, err := q.db.ExecContext(ctx, `UPDATE world_boss_assist_generations_v1 SET retired=1,defeated=MAX(defeated,?)
		WHERE owner_id=? AND expires_at=? AND template_id=? AND boss_level=? AND retired=0`, boss.BossHp == 0, boss.CommanderID, boss.BossLastTime, boss.BossTemplateID, boss.BossLv)
	return err
}

func (q *Queries) MarkWorldBossAssistDefeated(ctx context.Context, id int64) error {
	_, err := q.db.ExecContext(ctx, "UPDATE world_boss_assist_generations_v1 SET defeated=1 WHERE id=?", id)
	return err
}

func (q *Queries) LastWorldBossAssistKey(ctx context.Context, commander uint32) (uint32, error) {
	var key uint32
	err := q.db.QueryRowContext(ctx, "SELECT battle_key FROM world_boss_assist_last_keys_v1 WHERE commander_id=?", commander).Scan(&key)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return key, err
}

func (q *Queries) SaveLastWorldBossAssistKey(ctx context.Context, commander, key uint32) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO world_boss_assist_last_keys_v1(commander_id,battle_key) VALUES(?,?)
		ON CONFLICT(commander_id) DO UPDATE SET battle_key=excluded.battle_key`, commander, key)
	return err
}

// WorldBossOwners lists actual stored owners only. Probing a guessed id must
// not EnsureWorldBoss (create a phantom player's boss state).
func (q *Queries) WorldBossOwners(ctx context.Context) ([]uint32, error) {
	rows, err := q.db.QueryContext(ctx, "SELECT commander_id FROM world_bosses WHERE boss_template_id<>0 ORDER BY commander_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uint32
	for rows.Next() {
		var id uint32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (q *Queries) WorldBossRelationship(ctx context.Context, viewer, owner uint32) (friend, guild bool, err error) {
	err = q.db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM friends WHERE commander_id=? AND friend_id=?),
		EXISTS(SELECT 1 FROM guild_members a JOIN guild_members b ON a.guild_id=b.guild_id
		WHERE a.commander_id=? AND b.commander_id=?)`, viewer, owner, viewer, owner).Scan(&friend, &guild)
	return
}
