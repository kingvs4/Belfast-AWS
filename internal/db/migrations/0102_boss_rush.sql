-- 0101 (BossRush beginnings) and 0110 (rounds) in the reference build.
-- battles contains the fleet snapshot, saved replies and settlement state.
CREATE TABLE IF NOT EXISTS commander_boss_rush (
    commander_id INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE,
    activity_id INTEGER NOT NULL,
    series_id INTEGER NOT NULL,
    mode INTEGER NOT NULL CHECK (mode IN (1, 2)),
    started_at INTEGER NOT NULL,
    battles TEXT NOT NULL
);

-- Each start has its own ID, even on a replay of the same expedition.
CREATE TABLE IF NOT EXISTS boss_rush_beginnings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    commander_id INTEGER NOT NULL UNIQUE REFERENCES commander_boss_rush(commander_id) ON DELETE CASCADE,
    system INTEGER NOT NULL,
    target INTEGER NOT NULL,
    ships TEXT NOT NULL,
    start_oil INTEGER NOT NULL
);
