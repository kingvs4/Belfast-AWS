-- name: GetSpWeaponBagExtra :one
SELECT extra FROM commander_spweapon_bag WHERE commander_id = ?;

-- name: AddSpWeaponBagExtra :exec
INSERT INTO commander_spweapon_bag (commander_id, extra) VALUES (?, ?)
ON CONFLICT (commander_id) DO UPDATE SET extra = extra + excluded.extra;
