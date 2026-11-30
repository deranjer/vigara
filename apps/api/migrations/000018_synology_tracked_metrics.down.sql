-- Discard custom samples before removing their metric definitions.
UPDATE agent_telemetry t
SET payload=jsonb_set(payload,'{metrics}',COALESCE((
    SELECT jsonb_agg(sample) FROM jsonb_array_elements(t.payload->'metrics') sample
    WHERE left(sample->>'name',12) <> 'snmp_custom_'
),'[]'::jsonb))
WHERE EXISTS (SELECT 1 FROM synology_tracked_metrics c WHERE c.device_id=t.agent_id)
  AND jsonb_typeof(t.payload->'metrics')='array';
UPDATE agent_telemetry_latest t
SET payload=jsonb_set(payload,'{metrics}',COALESCE((
    SELECT jsonb_agg(sample) FROM jsonb_array_elements(t.payload->'metrics') sample
    WHERE left(sample->>'name',12) <> 'snmp_custom_'
),'[]'::jsonb))
WHERE EXISTS (SELECT 1 FROM synology_tracked_metrics c WHERE c.device_id=t.agent_id)
  AND jsonb_typeof(t.payload->'metrics')='array';
DELETE FROM telemetry_metric_series s USING synology_tracked_metrics c
WHERE s.agent_id=c.device_id AND s.metric_name=c.metric_name;
DELETE FROM telemetry_metric_rollups r USING synology_tracked_metrics c
WHERE r.agent_id=c.device_id AND r.metric_name=c.metric_name;
DROP TABLE synology_tracked_metrics;
