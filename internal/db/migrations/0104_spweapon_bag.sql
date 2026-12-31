-- Only purchased slots. Existing commanders keep the initial 150 slots.
CREATE TABLE IF NOT EXISTS commander_spweapon_bag (
    commander_id INTEGER PRIMARY KEY REFERENCES commanders(id) ON DELETE CASCADE,
    extra        INTEGER NOT NULL DEFAULT 0 CHECK (extra BETWEEN 0 AND 1850)
);

-- Verify the columns and conflict key before advancing user_version.
INSERT INTO commander_spweapon_bag (commander_id, extra)
SELECT commander_id, extra FROM commander_spweapon_bag WHERE false
ON CONFLICT (commander_id) DO NOTHING;
