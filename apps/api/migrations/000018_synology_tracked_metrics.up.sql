CREATE TABLE synology_tracked_metrics (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    device_id uuid NOT NULL REFERENCES synology_monitors(device_id) ON DELETE CASCADE,
    oid text NOT NULL,
    display_name text NOT NULL,
    unit text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('gauge', 'counter')),
    enabled boolean NOT NULL DEFAULT true,
    metric_name text GENERATED ALWAYS AS ('snmp_custom_' || id::text) STORED,
    prior_counter text,
    prior_bits smallint,
    prior_at timestamptz,
    UNIQUE (device_id, oid),
    UNIQUE (device_id, metric_name)
);
