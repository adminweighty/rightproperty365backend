-- Unanswered requests (API 0.76.0): when the worker reminded the people who
-- hold a request that nobody has answered, and when it escalated it to the
-- organisation's owners. Each happens once per request.
ALTER TABLE property_requests
    ADD COLUMN unanswered_reminded_at  timestamptz,
    ADD COLUMN unanswered_escalated_at timestamptz;

-- Requests that were already waiting when this was introduced are not chased:
-- nobody is emailed about old requests on the first run.
UPDATE property_requests
SET unanswered_reminded_at = now(), unanswered_escalated_at = now()
WHERE status = 'RECEIVED' AND stage IN ('NEW_ENQUIRY', 'ASSIGNED');

CREATE INDEX property_requests_unanswered_idx ON property_requests (created_at)
    WHERE status = 'RECEIVED' AND stage IN ('NEW_ENQUIRY', 'ASSIGNED');
