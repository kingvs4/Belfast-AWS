-- Lifetime counters for SC_11003. Old saves have exercise and commission
-- counters, but no complete history of campaign battles or earlier seasons.
CREATE TABLE IF NOT EXISTS commander_records (
    commander_id  INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE,
    attacks       INTEGER NOT NULL DEFAULT 0,
    wins          INTEGER NOT NULL DEFAULT 0,
    exercises     INTEGER NOT NULL DEFAULT 0,
    exercise_wins INTEGER NOT NULL DEFAULT 0,
    commissions   INTEGER NOT NULL DEFAULT 0,
    best_rank     INTEGER NOT NULL DEFAULT 1
);

INSERT INTO commander_records (commander_id, exercises, exercise_wins, commissions, best_rank)
SELECT c.id, coalesce(duels.value, 0), coalesce(won.value, 0),
       coalesce(done.value, 0), coalesce(e.best_rank, 1)
FROM commanders c
LEFT JOIN commander_task_counters duels
    ON duels.commander_id = c.id AND duels.sub_type = 27 AND duels.target = 0
LEFT JOIN commander_task_counters won
    ON won.commander_id = c.id AND won.sub_type = 27 AND won.target = 1
LEFT JOIN commander_task_counters done
    ON done.commander_id = c.id AND done.sub_type = 80 AND done.target = 0
LEFT JOIN commander_exercise e ON e.commander_id = c.id
WHERE true
ON CONFLICT (commander_id) DO NOTHING;
