CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE devices (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    display_name TEXT NOT NULL,
    platform_id TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX devices_platform_id_unique ON devices (platform_id) WHERE platform_id IS NOT NULL;

CREATE TABLE agent_identities (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    device_id UUID NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    credential_hash BYTEA NOT NULL UNIQUE,
    protocol_version TEXT NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE app_setup (
    singleton_id SMALLINT PRIMARY KEY CHECK (singleton_id = 1),
    completed_at TIMESTAMPTZ
);

CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    username TEXT NOT NULL UNIQUE CHECK (username = lower(username)),
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'admin' CHECK (role IN ('viewer', 'operator', 'admin')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE user_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash BYTEA NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX user_sessions_expiry_idx ON user_sessions (expires_at);

-- Retain the last stack and Compose key even after removal. A new stack
-- with the same name cannot inherit an orphan's publication or source.
CREATE TABLE published_services (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    stack_id TEXT NOT NULL,
    compose_service TEXT NOT NULL,
    name TEXT NOT NULL,
    url TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    categories TEXT[] NOT NULL DEFAULT '{}',
    widget_type TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT 'manual',
    published BOOLEAN NOT NULL DEFAULT false,
    orphaned BOOLEAN NOT NULL DEFAULT false,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (NOT (published AND orphaned))
);
CREATE UNIQUE INDEX published_services_link ON published_services(stack_id, compose_service, url)
    WHERE NOT orphaned;
CREATE UNIQUE INDEX published_services_source ON published_services(stack_id, source)
    WHERE NOT orphaned AND source <> 'manual';

CREATE TABLE service_credentials (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    audience TEXT NOT NULL,
    token_hash BYTEA NOT NULL UNIQUE,
    scope TEXT NOT NULL DEFAULT 'services.read' CHECK (scope = 'services.read'),
    show_vigara_link BOOLEAN NOT NULL DEFAULT false,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE device_sessions (
    session_id UUID PRIMARY KEY REFERENCES user_sessions(id) ON DELETE CASCADE,
    label TEXT NOT NULL,
    refresh_hash BYTEA NOT NULL UNIQUE,
    last_used TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_until TIMESTAMPTZ NOT NULL DEFAULT now() + interval '365 days'
);
CREATE TABLE spent_refresh_tokens (
    token_hash BYTEA PRIMARY KEY,
    session_id UUID NOT NULL REFERENCES device_sessions(session_id) ON DELETE CASCADE
);
CREATE INDEX spent_refresh_session_idx ON spent_refresh_tokens(session_id);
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
