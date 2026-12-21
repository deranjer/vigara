package dockerapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/deranjer/vigara/internal/composesecrets"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/google/go-containerregistry/pkg/name"
)

const registryHelperName = "docker-credential-vigara"
const registryVaultLimit = 64 << 10

var errRegistryVault = errors.New("agent registry vault unavailable")

type registryVault struct {
	Dir      string
	Original string   `json:"original"`
	Allowed  []string `json:"allowed"`
}

type registryVaultRecord struct {
	Registry   string
	Username   string
	Token      string
	Image      string
	VerifiedAt string
	Status     string
}

func defaultRegistryPolicy(explicit string, set bool) []string {
	if !set {
		return []string{"ghcr.io", "index.docker.io"}
	}
	var allowed []string
	seen := map[string]bool{}
	for _, item := range strings.Split(explicit, ",") {
		host := strings.TrimSpace(item)
		if host == "docker.io" || host == "registry-1.docker.io" {
			host = "index.docker.io"
		}
		if canonicalRegistry(host) == host && host != "" && !seen[host] && len(allowed) < 32 {
			allowed = append(allowed, host)
			seen[host] = true
		}
	}
	return allowed
}

func canonicalRegistry(server string) string {
	switch server {
	case "https://index.docker.io/v1/", "https://index.docker.io", "docker.io", "index.docker.io", "registry-1.docker.io":
		return "index.docker.io"
	}
	if strings.HasPrefix(server, "https://") {
		server = strings.TrimSuffix(strings.TrimPrefix(server, "https://"), "/")
	}
	if !validRegistryHostname(server) {
		return ""
	}
	ref, err := name.ParseReference(server + "/vigara/credential:latest")
	if err != nil || ref.Context().RegistryStr() != server || ref.Context().Registry.Scheme() != "https" {
		return ""
	}
	return server
}

// The container registry parser accepts some characters (including '*') that
// are not valid DNS hostnames. Policy entries must be exact hosts, optionally
// with a numeric TCP port, never glob patterns or URL components.
func validRegistryHostname(server string) bool {
	host := server
	if strings.Contains(server, ":") {
		var port string
		var err error
		host, port, err = net.SplitHostPort(server)
		if err != nil || port == "" {
			return false
		}
		for _, c := range port {
			if c < '0' || c > '9' {
				return false
			}
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// InitRegistryVault is called only for the explicitly locally enabled deploy
// tier on a native Linux agent with HTTPS control transport. It never alters
// the host's Docker config. The isolated config contains no credential values.
func InitRegistryVault(statePath string) error {
	if runtime.GOOS != "linux" {
		return errRegistryVault
	}
	root, err := filepath.Abs(filepath.Join(filepath.Dir(statePath), "registry-vault"))
	if err != nil {
		return errRegistryVault
	}
	original := os.Getenv("DOCKER_CONFIG")
	if original == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return errRegistryVault
		}
		original = filepath.Join(home, ".docker")
	}
	original, err = filepath.Abs(original)
	if err != nil || original == root {
		return errRegistryVault
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return errRegistryVault
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errRegistryVault
	}
	if _, err := composesecrets.EnsureAgeIdentity(filepath.Join(root, "identity.agekey")); err != nil {
		return errRegistryVault
	}
	explicit, set := os.LookupEnv("VIGARA_MANAGED_REGISTRIES")
	v := registryVault{Dir: root, Original: original, Allowed: defaultRegistryPolicy(explicit, set)}
	exe, err := os.Executable()
	if err != nil {
		return errRegistryVault
	}
	helper := filepath.Join(root, registryHelperName)
	if info, err := os.Lstat(helper); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return errRegistryVault
		}
		target, err := os.Readlink(helper)
		if err != nil || target != exe {
			if err := os.Remove(helper); err != nil {
				return errRegistryVault
			}
			if err := os.Symlink(exe, helper); err != nil {
				return errRegistryVault
			}
		}
	} else if !os.IsNotExist(err) || os.Symlink(exe, helper) != nil {
		return errRegistryVault
	}
	// No auths, tokens or copied host config. The helper delegates unmanaged
	// lookups to the original configuration; user-installed CLI plugins remain visible.
	config, _ := json.Marshal(map[string]any{"credsStore": "vigara", "cliPluginsExtraDirs": []string{filepath.Join(original, "cli-plugins")}})
	meta, _ := json.Marshal(v)
	if writeRegistryFile(root, "config.json", config) != nil || writeRegistryFile(root, "policy.json", meta) != nil {
		return errRegistryVault
	}
	if os.Setenv("DOCKER_CONFIG", root) != nil || os.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH")) != nil {
		return errRegistryVault
	}
	return nil
}

func currentRegistryVault() *registryVault {
	dir := os.Getenv("DOCKER_CONFIG")
	if !filepath.IsAbs(dir) || filepath.Base(dir) != "registry-vault" {
		return nil
	}
	data, err := readRegistryFile(filepath.Join(dir, "policy.json"))
	if err != nil {
		return nil
	}
	var v registryVault
	if json.Unmarshal(data, &v) != nil || v.Dir != dir || !filepath.IsAbs(v.Original) || v.Original == dir || len(v.Allowed) > 32 {
		return nil
	}
	return &v
}

func (v *registryVault) allowed(registry string) bool {
	for _, host := range v.Allowed {
		if registry == host {
			return true
		}
	}
	return false
}

func registryRecordName(registry string) string {
	hash := sha256.Sum256([]byte(registry))
	return hex.EncodeToString(hash[:]) + ".age"
}

func (v *registryVault) save(record registryVaultRecord) error {
	if !v.allowed(record.Registry) || record.Token == "" {
		return errRegistryVault
	}
	pub, err := composesecrets.EnsureAgeIdentity(filepath.Join(v.Dir, "identity.agekey"))
	if err != nil {
		return errRegistryVault
	}
	recipient, err := age.ParseX25519Recipient(pub)
	if err != nil {
		return errRegistryVault
	}
	plaintext, err := json.Marshal(record)
	if err != nil {
		return errRegistryVault
	}
	defer clear(plaintext)
	var ciphertext bytes.Buffer
	w, err := age.Encrypt(&ciphertext, recipient)
	if err != nil {
		return errRegistryVault
	}
	if _, err := w.Write(plaintext); err != nil {
		return errRegistryVault
	}
	if err := w.Close(); err != nil {
		return errRegistryVault
	}
	return writeRegistryFile(v.Dir, registryRecordName(record.Registry), ciphertext.Bytes())
}

func (v *registryVault) read(registry string) (registryVaultRecord, error) {
	var record registryVaultRecord
	if !v.allowed(registry) {
		return record, os.ErrNotExist
	}
	cipher, err := readRegistryFile(filepath.Join(v.Dir, registryRecordName(registry)))
	if err != nil {
		return record, err
	}
	key, err := readRegistryFile(filepath.Join(v.Dir, "identity.agekey"))
	if err != nil {
		return record, errRegistryVault
	}
	defer clear(key)
	identities, err := age.ParseIdentities(bytes.NewReader(key))
	if err != nil {
		return record, errRegistryVault
	}
	reader, err := age.Decrypt(bytes.NewReader(cipher), identities...)
	if err != nil {
		return record, errRegistryVault
	}
	data, err := io.ReadAll(io.LimitReader(reader, registryVaultLimit+1))
	defer clear(data)
	if err != nil || len(data) > registryVaultLimit || json.Unmarshal(data, &record) != nil || record.Registry != registry || record.Token == "" {
		return registryVaultRecord{}, errRegistryVault
	}
	return record, nil
}

func (v *registryVault) list() []protocol.RegistryCredentialInfo {
	items := make([]protocol.RegistryCredentialInfo, 0, len(v.Allowed))
	for _, registry := range v.Allowed {
		if record, err := v.read(registry); err == nil {
			items = append(items, protocol.RegistryCredentialInfo{Registry: registry, Username: record.Username, Image: record.Image, VerifiedAt: record.VerifiedAt, Status: record.Status})
		}
	}
	return items
}

func (v *registryVault) remove(registry string) error {
	if !v.allowed(registry) {
		return errRegistryVault
	}
	err := os.Remove(filepath.Join(v.Dir, registryRecordName(registry)))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func registryTimestamp() string { return time.Now().UTC().Format(time.RFC3339) }

func readRegistryFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > registryVaultLimit {
		return nil, errRegistryVault
	}
	return os.ReadFile(path)
}

func writeRegistryFile(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, ".registry-")
	if err != nil {
		return errRegistryVault
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil || os.Rename(f.Name(), filepath.Join(dir, name)) != nil {
		return errRegistryVault
	}
	return nil
}
