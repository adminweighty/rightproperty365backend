-- Over-quota grace (API 0.74.0, FR-008). When a package ends or is
-- downgraded and the account has more active listings than it allows, a
-- grace period starts; when it ends, the listings over the limit leave
-- public view (nothing is deleted) until the account is back within it.

-- Set while the listing is hidden for being over its account's quota. It
-- counts only for the publication it was set in: a later go-live
-- (published_at after it) is public again.
ALTER TABLE listings ADD COLUMN quota_hidden_at timestamptz;
CREATE INDEX listings_quota_hidden ON listings (market_id) WHERE quota_hidden_at IS NOT NULL;

-- One row per account and market that is, or was made to be, over its limit.
CREATE TABLE package_over_quota (
    account_kind  text NOT NULL CHECK (account_kind IN ('ORGANISATION', 'DIRECT_OWNER')),
    account_id    uuid NOT NULL,
    market_code   text NOT NULL,
    since         timestamptz NOT NULL,
    grace_ends_at timestamptz NOT NULL,
    -- Set when the grace ended and listings were hidden.
    enforced_at   timestamptz,
    updated_at    timestamptz NOT NULL,
    PRIMARY KEY (account_kind, account_id, market_code)
);
