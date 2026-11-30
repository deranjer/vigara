
CREATE TABLE synology_monitors (
    device_id uuid PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    address inet NOT NULL UNIQUE,
    community bytea NOT NULL,
    next_poll_at timestamptz NOT NULL DEFAULT now()
);

-- Agent-backed telemetry keeps its existing IDs. Server-polled devices use
-- their inventory ID and have no agent credentials or enrollment record.
CREATE TABLE telemetry_sources (
    id uuid PRIMARY KEY,
    agent_id uuid REFERENCES agent_identities(id) ON DELETE CASCADE,
    monitor_id uuid REFERENCES synology_monitors(device_id) ON DELETE CASCADE,
    CHECK ((agent_id IS NOT NULL AND agent_id = id AND monitor_id IS NULL)
        OR (monitor_id IS NOT NULL AND monitor_id = id AND agent_id IS NULL))
);
INSERT INTO telemetry_sources(id,agent_id) SELECT id,id FROM agent_identities;

CREATE FUNCTION register_agent_telemetry_source() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO telemetry_sources(id,agent_id) VALUES (NEW.id,NEW.id);
    RETURN NEW;
END;
$$;
CREATE TRIGGER agent_telemetry_source AFTER INSERT ON agent_identities
    FOR EACH ROW EXECUTE FUNCTION register_agent_telemetry_source();

CREATE VIEW active_device_telemetry_sources AS
    SELECT id, device_id FROM agent_identities WHERE revoked_at IS NULL
    UNION ALL SELECT device_id, device_id FROM synology_monitors;

ALTER TABLE agent_telemetry DROP CONSTRAINT agent_telemetry_agent_id_fkey, ADD CONSTRAINT agent_telemetry_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES telemetry_sources(id) ON DELETE CASCADE;
ALTER TABLE agent_telemetry_latest DROP CONSTRAINT agent_telemetry_latest_agent_id_fkey, ADD CONSTRAINT agent_telemetry_latest_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES telemetry_sources(id) ON DELETE CASCADE;
ALTER TABLE telemetry_ingest_limits DROP CONSTRAINT telemetry_ingest_limits_agent_id_fkey, ADD CONSTRAINT telemetry_ingest_limits_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES telemetry_sources(id) ON DELETE CASCADE;
ALTER TABLE telemetry_metric_rollups DROP CONSTRAINT telemetry_metric_rollups_agent_id_fkey, ADD CONSTRAINT telemetry_metric_rollups_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES telemetry_sources(id) ON DELETE CASCADE;
ALTER TABLE telemetry_metric_series DROP CONSTRAINT telemetry_metric_series_agent_id_fkey, ADD CONSTRAINT telemetry_metric_series_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES telemetry_sources(id) ON DELETE CASCADE;
ALTER TABLE telemetry_report_dedup DROP CONSTRAINT telemetry_report_dedup_agent_id_fkey, ADD CONSTRAINT telemetry_report_dedup_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES telemetry_sources(id) ON DELETE CASCADE;
