-- The level separates a fresh set of missions from the previous skill level.
CREATE TABLE IF NOT EXISTS ship_meta_tasks (
 ship_id INTEGER NOT NULL REFERENCES ships(id) ON DELETE CASCADE,
 skill_id INTEGER NOT NULL,
 task_id INTEGER NOT NULL,
 level INTEGER NOT NULL,
 finished INTEGER NOT NULL,
 PRIMARY KEY (ship_id, skill_id, task_id)
);

CREATE TABLE IF NOT EXISTS ship_victories (
 ship_id INTEGER PRIMARY KEY REFERENCES ships(id) ON DELETE CASCADE,
 victories INTEGER NOT NULL
);
