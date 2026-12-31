-- Only timed grants have an expiry. Ownership without one remains permanent.
CREATE TABLE IF NOT EXISTS attire_frame_expiry (
    commander_id INTEGER NOT NULL,
    drop_type    INTEGER NOT NULL CHECK (drop_type IN (14, 15)),
    frame_id     INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL CHECK (expires_at BETWEEN 1 AND 4294967295),
    PRIMARY KEY (commander_id, drop_type, frame_id),
    FOREIGN KEY (commander_id, drop_type, frame_id)
        REFERENCES attire_frames (commander_id, drop_type, frame_id) ON DELETE CASCADE
);

-- Check the key and columns even if an extension created the table first.
INSERT INTO attire_frame_expiry (commander_id, drop_type, frame_id, expires_at)
SELECT commander_id, drop_type, frame_id, expires_at FROM attire_frame_expiry WHERE false
ON CONFLICT (commander_id, drop_type, frame_id) DO NOTHING;
