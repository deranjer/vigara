
DROP VIEW active_device_telemetry_sources;
DELETE FROM devices WHERE id IN (SELECT device_id FROM synology_monitors);
ALTER TABLE agent_telemetry DROP CONSTRAINT agent_telemetry_agent_id_fkey, ADD CONSTRAINT agent_telemetry_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent_identities(id) ON DELETE CASCADE;
ALTER TABLE agent_telemetry_latest DROP CONSTRAINT agent_telemetry_latest_agent_id_fkey, ADD CONSTRAINT agent_telemetry_latest_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent_identities(id) ON DELETE CASCADE;
ALTER TABLE telemetry_ingest_limits DROP CONSTRAINT telemetry_ingest_limits_agent_id_fkey, ADD CONSTRAINT telemetry_ingest_limits_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent_identities(id) ON DELETE CASCADE;
ALTER TABLE telemetry_metric_rollups DROP CONSTRAINT telemetry_metric_rollups_agent_id_fkey, ADD CONSTRAINT telemetry_metric_rollups_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent_identities(id) ON DELETE CASCADE;
ALTER TABLE telemetry_metric_series DROP CONSTRAINT telemetry_metric_series_agent_id_fkey, ADD CONSTRAINT telemetry_metric_series_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent_identities(id) ON DELETE CASCADE;
ALTER TABLE telemetry_report_dedup DROP CONSTRAINT telemetry_report_dedup_agent_id_fkey, ADD CONSTRAINT telemetry_report_dedup_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent_identities(id) ON DELETE CASCADE;
DROP TRIGGER agent_telemetry_source ON agent_identities;
DROP FUNCTION register_agent_telemetry_source();
DROP TABLE telemetry_sources;
DROP TABLE synology_monitors;
