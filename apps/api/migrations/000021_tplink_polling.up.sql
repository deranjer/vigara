ALTER TABLE network_monitors
    ADD COLUMN tplink_due_at timestamptz,
    ADD COLUMN tplink_attempt_at timestamptz,
    ADD COLUMN tplink_snapshot_at timestamptz,
    ADD COLUMN tplink_snapshot jsonb,
    ADD COLUMN tplink_issue text NOT NULL DEFAULT '';

UPDATE network_monitors SET tplink_due_at=now() WHERE tplink_credential IS NOT NULL;
