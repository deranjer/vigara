package composedeploy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Remove only the launcher and files matching the runner's recovery layout.
// Leave arbitrary files and directories in the project, including unknown
// content found under the recovery path.
func removeGeneratedRecovery(directory string) bool {
	real, err := filepath.EvalSymlinks(directory)
	if err != nil || !filepath.IsAbs(directory) || filepath.Clean(real) != filepath.Clean(directory) {
		return false
	}
	project, err := os.OpenRoot(directory)
	if err != nil {
		return false
	}
	defer project.Close()

	_, launcherErr := project.Lstat("start.sh")
	_, recoveryErr := project.Lstat(recoveryDirectory)
	if errors.Is(launcherErr, os.ErrNotExist) && errors.Is(recoveryErr, os.ErrNotExist) {
		return true
	}
	if !rootFileMatches(project, "start.sh", recoveryHeader, false) {
		return false
	}
	if !errors.Is(recoveryErr, os.ErrNotExist) && !removeRecoveryBundles(project) {
		return false
	}
	return project.Remove("start.sh") == nil
}

func rootFileMatches(root *os.Root, path, expected string, exact bool) bool {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || (exact && info.Size() != int64(len(expected))) {
		return false
	}
	file, err := root.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || (exact && opened.Size() != int64(len(expected))) {
		return false
	}
	content := make([]byte, len(expected))
	_, err = io.ReadFull(file, content)
	return err == nil && string(content) == expected
}

func removeRecoveryBundles(project *os.Root) bool {
	info, err := project.Lstat(recoveryDirectory)
	if err != nil || !info.IsDir() {
		return false
	}
	recovery, err := project.OpenRoot(recoveryDirectory)
	if err != nil {
		return false
	}
	defer recovery.Close()
	current, err := recovery.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return false
	}
	bundles, err := readRecoveryDir(recovery)
	if err != nil {
		return false
	}
	clean := true
	for _, bundle := range bundles {
		name, ok := strings.CutPrefix(bundle.Name(), "release-")
		if !bundle.IsDir() || !ok || !allDigits(name) || !removeRecoveryBundle(recovery, bundle) {
			clean = false
		}
	}
	return clean && project.Remove(recoveryDirectory) == nil
}

func readRecoveryDir(root *os.Root) ([]os.DirEntry, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

func removeRecoveryBundle(recovery *os.Root, entry os.DirEntry) bool {
	info, err := entry.Info()
	if err != nil {
		return false
	}
	bundle, err := recovery.OpenRoot(entry.Name())
	if err != nil {
		return false
	}
	defer bundle.Close()
	current, err := bundle.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return false
	}
	files, err := readRecoveryDir(bundle)
	if err != nil || (len(files) != 0 && !rootFileMatches(bundle, ".gitignore", "*\n", true)) {
		return false
	}
	for _, file := range files {
		if file.Name() == ".gitignore" {
			continue
		}
		number, prefix := strings.CutPrefix(file.Name(), "input-")
		number, suffix := strings.CutSuffix(number, ".env")
		if !file.Type().IsRegular() || !prefix || !suffix || !allDigits(number) {
			return false
		}
	}
	for _, file := range files {
		if file.Name() != ".gitignore" && bundle.Remove(file.Name()) != nil {
			return false
		}
	}
	if len(files) != 0 && bundle.Remove(".gitignore") != nil {
		return false
	}
	return recovery.Remove(entry.Name()) == nil
}
