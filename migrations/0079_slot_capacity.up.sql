-- 0079: how many appointments one slot takes (API 0.81.0, FR-020).
--
-- 1 (the default) is what every professional had: one appointment at a time.
-- A higher number lets that many people book the same slot (a group viewing,
-- an open house).
ALTER TABLE appointment_settings
    ADD COLUMN slot_capacity integer NOT NULL DEFAULT 1
        CONSTRAINT appointment_settings_slot_capacity_check CHECK (slot_capacity BETWEEN 1 AND 50);
