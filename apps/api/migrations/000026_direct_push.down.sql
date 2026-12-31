DROP TABLE direct_push_queue;
DELETE FROM push_phones WHERE direct_install IS NOT NULL;
ALTER TABLE push_phones DROP CONSTRAINT push_transport, DROP COLUMN direct_install,
    ALTER COLUMN endpoint SET NOT NULL,
    ALTER COLUMN p256dh SET NOT NULL,
    ALTER COLUMN auth SET NOT NULL;
