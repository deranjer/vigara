CREATE OR REPLACE VIEW active_device_telemetry_sources AS
    SELECT id, device_id FROM agent_identities WHERE revoked_at IS NULL
    UNION ALL SELECT device_id, device_id FROM synology_monitors;

DELETE FROM devices WHERE id IN (SELECT device_id FROM network_monitors);

ALTER TABLE telemetry_sources
    DROP CONSTRAINT telemetry_sources_network_monitor_check,
    DROP COLUMN network_monitor_id,
    ADD CONSTRAINT telemetry_sources_check CHECK
        ((agent_id IS NOT NULL AND agent_id = id AND monitor_id IS NULL)
         OR (monitor_id IS NOT NULL AND monitor_id = id AND agent_id IS NULL));

DROP TABLE network_monitors;
