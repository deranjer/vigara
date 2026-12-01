package runtime

import (
	"os"
	"path/filepath"
	goruntime "runtime"
)

// DefaultStatePath prefers the installed identity on Windows and keeps legacy
// credentials readable until the installer migrates them.
func DefaultStatePath(userConfigDir string) string {
	var candidates []string
	if goruntime.GOOS == "windows" && os.Getenv("ProgramData") != "" {
		candidates = append(candidates,
			filepath.Join(os.Getenv("ProgramData"), "Vigara", "agent.json"),
			filepath.Join(os.Getenv("ProgramData"), "Vigira", "agent.json"))
	}
	candidates = append(candidates,
		filepath.Join(userConfigDir, "vigara", "agent.json"),
		filepath.Join(userConfigDir, "vigira", "agent.json"))
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil || !os.IsNotExist(err) {
			return candidate
		}
	}
	return filepath.Join(userConfigDir, "vigara", "agent.json")
}
