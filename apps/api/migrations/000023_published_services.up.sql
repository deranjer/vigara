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
