-- Only paid Boss Rush permit sorties can refund War Archives tickets.
-- A permit on a pre-migration handover proves no archive payment.
ALTER TABLE chapter_auto_battles ADD COLUMN rush_paid INTEGER NOT NULL DEFAULT 0
    CHECK (rush_paid = 0 OR (type = 4 AND ticket_expire_at > 0 AND rush_paid BETWEEN 1 AND 4294967295));
