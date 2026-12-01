ALTER TABLE network_monitors
    DROP COLUMN tplink_due_at,
    DROP COLUMN tplink_attempt_at,
    DROP COLUMN tplink_snapshot_at,
    DROP COLUMN tplink_snapshot,
    DROP COLUMN tplink_issue;
