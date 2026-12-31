-- CG illustrations owned by the commander and the currently selected one.
-- The owned list is JSON because the client sends it as a repeated varint list;
-- current_id is kept separately so changing the selection never rewrites owned.
CREATE TABLE IF NOT EXISTS commander_cg_paintings (
	commander_id INTEGER NOT NULL PRIMARY KEY REFERENCES commanders (id) ON DELETE CASCADE,
	current_id   INTEGER NOT NULL DEFAULT 0,
	owned       TEXT    NOT NULL DEFAULT '[]'
);

-- Check an existing table before advancing user_version, without reading its rows.
SELECT commander_id, current_id, owned FROM commander_cg_paintings LIMIT 0;
