package composedeploy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveGeneratedRecovery(t *testing.T) {
	for _, tc := range []struct {
		name     string
		launcher string
		unknown  bool
		clean    bool
	}{
		{name: "generated", launcher: recoveryHeader, clean: true},
		{name: "user script", launcher: "#!/bin/sh\n"},
		{name: "unknown bundle file", launcher: recoveryHeader, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Targets reach cleanup after path canonicalization. The test's temp
			// directory can have an aliased parent or different casing.
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			paths := map[string]string{
				"start.sh":     tc.launcher,
				"compose.yaml": "services: {}\n",
				".env":         "USER_OWNED=1\n",
				".vigara-recovery/release-123/.gitignore":  "*\n",
				".vigara-recovery/release-123/input-0.env": "RECOVERY_ONLY=1\n",
			}
			if tc.unknown {
				paths[".vigara-recovery/release-123/app.db"] = "application data"
			}
			for path, contents := range paths {
				file := filepath.Join(dir, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for attempt := range 2 {
				if got := removeGeneratedRecovery(dir); got != tc.clean {
					t.Fatalf("cleanup attempt %d = %t, want %t", attempt+1, got, tc.clean)
				}
			}
			for path, contents := range paths {
				data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
				if tc.clean && path != "compose.yaml" && path != ".env" {
					if !os.IsNotExist(err) {
						t.Errorf("%s should have been removed, got %v", path, err)
					}
				} else if err != nil || string(data) != contents {
					t.Errorf("%s should have been kept, got error %v", path, err)
				}
			}
		})
	}
}

func TestRemoveGeneratedRecoveryKeepsSymlinkTarget(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "start.sh"), []byte(recoveryHeader), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(project, recoveryDirectory)); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	file := filepath.Join(other, "release-123", "input-0.env")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{file: "EXTERNAL_VALUE=1\n", filepath.Join(filepath.Dir(file), ".gitignore"): "*\n"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if removeGeneratedRecovery(project) {
		t.Fatal("reported cleanup with a symlinked recovery directory")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("symlink target was changed: %v", err)
	}
}
