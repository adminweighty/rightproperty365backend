-- Account deletion as a tracked request (API 0.73.0, FR-004 / BR-017).
-- Self-service deletion (DELETE /v1/me) writes one already COMPLETED; a
-- person who cannot delete their account themselves asks, and account
-- administration works the request: REQUESTED > VERIFYING > PROCESSING >
-- COMPLETED, or REJECTED with a reason, or WITHDRAWN by the person.
CREATE TABLE account_deletion_requests (
    id               uuid PRIMARY KEY,
    -- Shown to the person and enough, on its own, to look the status up.
    reference        text NOT NULL UNIQUE,
    user_id          uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel          text NOT NULL CHECK (channel IN ('SELF_SERVICE', 'REQUEST')),
    status           text NOT NULL CHECK (status IN ('REQUESTED', 'VERIFYING', 'PROCESSING', 'COMPLETED', 'REJECTED', 'WITHDRAWN')),
    note             text NOT NULL DEFAULT '',
    rejection_reason text,
    handled_by       uuid REFERENCES users(id) ON DELETE SET NULL,
    requested_at     timestamptz NOT NULL,
    verifying_at     timestamptz,
    processing_at    timestamptz,
    closed_at        timestamptz,
    updated_at       timestamptz NOT NULL
);

-- One open request for an account.
CREATE UNIQUE INDEX account_deletion_requests_open ON account_deletion_requests (user_id)
    WHERE status IN ('REQUESTED', 'VERIFYING', 'PROCESSING');
CREATE INDEX account_deletion_requests_queue ON account_deletion_requests (status, requested_at);
