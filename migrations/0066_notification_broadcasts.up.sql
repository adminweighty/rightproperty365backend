-- 0066: announcements (API 0.65.0).
--
-- An administrator writes a notification; the worker gives it to everybody
-- who is signed in on the app (one row of notifications each, type
-- ANNOUNCEMENT, source_event_id = the broadcast's id) and the push sender
-- pushes it. This table is the record of what was sent, by whom and to how
-- many people.
--
-- Safe on a database with data: a new table only.

CREATE TABLE IF NOT EXISTS notification_broadcasts (
    id              uuid PRIMARY KEY,
    title           text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    body            text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 200),
    link            text NOT NULL CHECK (link LIKE '/%' AND link NOT LIKE '//%' AND char_length(link) <= 300),
    status          text NOT NULL CHECK (status IN ('QUEUED', 'SENT')),
    -- The administrator who sent it. Kept as a name too: the row outlives the account.
    created_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    created_by_name text NOT NULL CHECK (char_length(created_by_name) <= 200),
    created_at      timestamptz NOT NULL DEFAULT now(),
    recipients      integer NOT NULL DEFAULT 0 CHECK (recipients >= 0),
    sent_at         timestamptz
);
CREATE INDEX IF NOT EXISTS notification_broadcasts_created_idx ON notification_broadcasts (created_at DESC);
CREATE INDEX IF NOT EXISTS notification_broadcasts_queued_idx ON notification_broadcasts (created_at) WHERE status = 'QUEUED';
