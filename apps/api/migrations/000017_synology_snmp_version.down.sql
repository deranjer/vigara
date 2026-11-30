DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM synology_monitors WHERE snmp_version = '3') THEN
        RAISE EXCEPTION 'Change SNMPv3 monitors to v2c before rolling back this migration';
    END IF;
END;
$$;
ALTER TABLE synology_monitors DROP COLUMN snmp_version;
ALTER TABLE synology_monitors RENAME COLUMN credentials TO community;
