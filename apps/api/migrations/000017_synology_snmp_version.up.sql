ALTER TABLE synology_monitors RENAME COLUMN community TO credentials;
ALTER TABLE synology_monitors ADD COLUMN snmp_version text NOT NULL DEFAULT '2c'
    CHECK (snmp_version IN ('2c', '3'));
