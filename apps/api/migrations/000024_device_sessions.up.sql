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
