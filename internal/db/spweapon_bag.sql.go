// Query bindings for queries/spweapon_bag.sql.
package db

import "context"

const getSpWeaponBagExtra = `-- name: GetSpWeaponBagExtra :one
SELECT extra FROM commander_spweapon_bag WHERE commander_id = ?
`

func (q *Queries) GetSpWeaponBagExtra(ctx context.Context, commanderID uint32) (uint32, error) {
	var extra uint32
	err := q.db.QueryRowContext(ctx, getSpWeaponBagExtra, commanderID).Scan(&extra)
	return extra, err
}

const addSpWeaponBagExtra = `-- name: AddSpWeaponBagExtra :exec
INSERT INTO commander_spweapon_bag (commander_id, extra) VALUES (?, ?)
ON CONFLICT (commander_id) DO UPDATE SET extra = extra + excluded.extra
`

type AddSpWeaponBagExtraParams struct {
	CommanderID uint32
	Extra       uint32
}

func (q *Queries) AddSpWeaponBagExtra(ctx context.Context, arg AddSpWeaponBagExtraParams) error {
	_, err := q.db.ExecContext(ctx, addSpWeaponBagExtra, arg.CommanderID, arg.Extra)
	return err
}
