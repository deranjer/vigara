package main

import (
	"os"
	"testing"
)

func unsetEnvironment(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		// Setenv registers cleanup for the original value, then remove the key
		// to distinguish an absent setting from an explicitly empty setting.
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLegacyDockerServiceSettingsSurviveSelfUpdate(t *testing.T) {
	settings := map[string]string{
		"DOCKER_ENABLED": "true", "DOCKER_HOST": "unix:///var/run/docker.sock", "DOCKER_MODE": "deploy", "DOCKER_FILES": "read",
		"DOCKER_FILES_BACKUP_DIR": "/var/lib/vigira-agent/mount-file-backups", "COMPOSE_TARGETS_FILE": "/tmp/targets.json", "COMPOSE_MANAGED_ROOT": "/var/lib/vigira-agent/compose-stacks", "COMPOSE_OWNER": "legacy-owner", "COMPOSE_AGE_IDENTITY": "/tmp/local-identity", "SOPS_BINARY": "/usr/bin/sops",
		"AGENT_CONFIG": "/var/lib/vigira-agent/config.json", "NETWORK_CHECKS_CONFIG": "/tmp/network.json",
		"SYNOLOGY_SNMP_TARGET": "192.0.2.10", "SYNOLOGY_SNMP_COMMUNITY": "test-community",
	}
	for suffix, value := range settings {
		unsetEnvironment(t, "VIGARA_"+suffix)
		t.Setenv("VIGIRA_"+suffix, value)
	}
	used, err := inheritLegacyServiceEnvironment()
	if err != nil || !used {
		t.Fatalf("legacy=%v err=%v", used, err)
	}
	for suffix, value := range settings {
		if got := os.Getenv("VIGARA_" + suffix); got != value {
			t.Errorf("setting %s was not preserved", suffix)
		}
	}
	if path, _ := extractStatePath([]string{"run"}); path != settings["AGENT_CONFIG"] {
		t.Fatal("legacy service state path was not used")
	}
}

func TestModernDockerOptInDoesNotInheritOldPermissions(t *testing.T) {
	for _, enabled := range []string{"true", "false", ""} {
		t.Run(enabled, func(t *testing.T) {
			t.Setenv("VIGIRA_DOCKER_ENABLED", "true")
			t.Setenv("VIGIRA_DOCKER_MODE", "deploy")
			t.Setenv("VIGIRA_DOCKER_FILES", "write")
			t.Setenv("VIGARA_DOCKER_ENABLED", enabled)
			unsetEnvironment(t, "VIGARA_DOCKER_MODE", "VIGARA_DOCKER_FILES")
			if _, err := inheritLegacyServiceEnvironment(); err != nil {
				t.Fatal(err)
			}
			if got, ok := os.LookupEnv("VIGARA_DOCKER_ENABLED"); !ok || got != enabled {
				t.Fatal("explicit modern opt-in was overwritten")
			}
			for _, name := range []string{"VIGARA_DOCKER_MODE", "VIGARA_DOCKER_FILES"} {
				if _, set := os.LookupEnv(name); set {
					t.Errorf("unexpected legacy permission in %s", name)
				}
			}
		})
	}
}
