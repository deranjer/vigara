ALTER TABLE push_phones
    ALTER COLUMN endpoint DROP NOT NULL,
    ALTER COLUMN p256dh DROP NOT NULL,
    ALTER COLUMN auth DROP NOT NULL,
    ADD COLUMN direct_install uuid,
    ADD UNIQUE (user_id, direct_install),
    ADD CONSTRAINT push_transport CHECK (
        (direct_install IS NULL AND endpoint IS NOT NULL AND p256dh IS NOT NULL AND auth IS NOT NULL)
        OR (direct_install IS NOT NULL AND endpoint IS NULL AND p256dh IS NULL AND auth IS NULL)
    );

CREATE TABLE direct_push_queue (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    phone_id uuid NOT NULL REFERENCES push_phones(id) ON DELETE CASCADE,
    event_id text,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (phone_id, event_id)
);
CREATE INDEX direct_push_pending ON direct_push_queue(phone_id, id);
