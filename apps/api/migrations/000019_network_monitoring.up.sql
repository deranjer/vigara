CREATE TABLE network_monitors (
    device_id uuid PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    address inet NOT NULL,
    port integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
    next_poll_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (address, port)
);

ALTER TABLE telemetry_sources
    ADD COLUMN network_monitor_id uuid REFERENCES network_monitors(device_id) ON DELETE CASCADE,
    ADD CONSTRAINT telemetry_sources_network_monitor_check CHECK
        (num_nonnulls(agent_id, monitor_id, network_monitor_id) = 1
         AND id = COALESCE(agent_id, monitor_id, network_monitor_id));
ALTER TABLE telemetry_sources DROP CONSTRAINT telemetry_sources_check;

CREATE OR REPLACE VIEW active_device_telemetry_sources AS
    SELECT id, device_id FROM agent_identities WHERE revoked_at IS NULL
    UNION ALL SELECT device_id, device_id FROM synology_monitors
    UNION ALL SELECT device_id, device_id FROM network_monitors;
