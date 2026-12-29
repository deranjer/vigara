-- No PID labels or per-process indexes. TOAST can compress the whole sample.
CREATE TABLE process_samples (
    agent_id uuid NOT NULL REFERENCES agent_identities(id) ON DELETE CASCADE,
    observed_at timestamptz NOT NULL,
    spike boolean NOT NULL,
    slot bigint NOT NULL,
    payload text NOT NULL CHECK (octet_length(payload) <= 32768),
    PRIMARY KEY (agent_id, spike, slot)
);
CREATE INDEX process_samples_time ON process_samples(agent_id, observed_at DESC);
CREATE INDEX process_samples_expiry ON process_samples(spike, observed_at);
