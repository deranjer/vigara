package main

import (
	"fmt"
	"os"
)

// Self-updates retain the existing service definition. Older installations
// can therefore still have locally opted-in Docker settings under VIGIRA_.
// Recognize only known settings and keep modern configuration authoritative.
func inheritLegacyServiceEnvironment() (bool, error) {
	used := false
	copyLegacy := func(suffix string) error {
		current := "VIGARA_" + suffix
		if _, set := os.LookupEnv(current); set {
			return nil
		}
		if value, set := os.LookupEnv("VIGIRA_" + suffix); set {
			if err := os.Setenv(current, value); err != nil {
				return fmt.Errorf("could not inherit legacy setting %s", current)
			}
			used = true
		}
		return nil
	}
	for _, suffix := range []string{"AGENT_CONFIG", "NETWORK_CHECKS_CONFIG"} {
		if err := copyLegacy(suffix); err != nil {
			return used, err
		}
	}
	// An explicit modern Docker opt-in, including false or empty, starts a
	// modern configuration group. Do not pick up leftover legacy permissions.
	if _, modern := os.LookupEnv("VIGARA_DOCKER_ENABLED"); !modern {
		if _, legacy := os.LookupEnv("VIGIRA_DOCKER_ENABLED"); legacy {
			for _, suffix := range []string{"DOCKER_ENABLED", "DOCKER_HOST", "DOCKER_MODE", "DOCKER_FILES", "DOCKER_FILES_BACKUP_DIR", "COMPOSE_TARGETS_FILE", "COMPOSE_MANAGED_ROOT", "COMPOSE_OWNER", "COMPOSE_AGE_IDENTITY", "SOPS_BINARY"} {
				if err := copyLegacy(suffix); err != nil {
					return used, err
				}
			}
		}
	}
	// Keep the SNMP target and its community in the same configuration group.
	if _, modern := os.LookupEnv("VIGARA_SYNOLOGY_SNMP_TARGET"); !modern {
		if _, legacy := os.LookupEnv("VIGIRA_SYNOLOGY_SNMP_TARGET"); legacy {
			for _, suffix := range []string{"SYNOLOGY_SNMP_TARGET", "SYNOLOGY_SNMP_COMMUNITY"} {
				if err := copyLegacy(suffix); err != nil {
					return used, err
				}
			}
		}
	}
	return used, nil
}
