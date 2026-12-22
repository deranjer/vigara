// Package composedeploy runs Compose only in locally approved project directories.
package composedeploy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/deranjer/vigara/apps/agent/internal/channel"
	"github.com/deranjer/vigara/apps/agent/internal/registry"
	"github.com/deranjer/vigara/internal/composesecrets"
	"github.com/deranjer/vigara/internal/placement"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
	"gopkg.in/yaml.v3"
)

type Target struct {
	ProjectName string `json:"projectName"`
	Directory   string `json:"directory"`
	Imported    bool   `json:"imported,omitempty"`
}
type Plan = stack.Plan
type Request = stack.DeployRequest
type Runner struct {
	StackOwner                 string
	ManagedRoot                string
	Targets                    map[string]Target
	DockerHost, Identity, SOPS string
	mu                         sync.Mutex
	runCommand                 func(context.Context, string, ...string) ([]byte, error)
	resolveImage               func(context.Context, string) (string, error)
}

var errTarget = errors.New("stack target unavailable, changed, or not approved on this device")
var errCompose = errors.New("Compose validation or deployment failed; check the stack configuration and device prerequisites")
var errDockerExecutable = errors.New("The device agent could not find the Docker CLI. Install Docker or make it available on the agent's PATH.")
var errJournal = errors.New("the deployment journal could not confirm the outcome; inspect this device before retrying")
var errExternalNetwork = errors.New("a required external network is unavailable")
var errExternalVolume = errors.New("a required external volume is unavailable")
var errBindMount = errors.New("a required bind mount is missing on this device")
var errUnsupportedStack = errors.New("this runner supports image-based stacks with interpolation inputs; builds, hooks and service file inputs need migration first")
var errUnsupportedService = errors.New("this runner supports image-based stacks with encrypted interpolation; builds, includes, hooks and service file inputs need migration first")
var errBindSource = errors.New("bind sources must use explicit absolute paths or paths inside the approved project directory. Remove environment variable references and '..' segments from bind sources")
var errDecryptEnvironment = errors.New("encrypted environment could not be decrypted on this device")
var errDecryptServiceEnvironment = errors.New("encrypted service environment could not be decrypted on this device")
var errUndeclaredServiceEnvironment = errors.New("service env_file must reference a declared encrypted environment file")
var immutableImage = regexp.MustCompile(`^[^\s@]+@sha256:[a-f0-9]{64}$`)

type targetLookupError struct {
	stackID     string
	managedRoot string
}

func (e *targetLookupError) Error() string {
	const help = "Check the device's local target configuration. For an imported stack, set the agent's managed Compose directory to the original directory containing the import records."
	if filepath.IsAbs(e.managedRoot) {
		return fmt.Sprintf("could not load an approved target for stack %q with managed Compose directory %q. %s", e.stackID, e.managedRoot, help)
	}
	return fmt.Sprintf("could not load an approved target for stack %q. %s", e.stackID, help)
}

func (e *targetLookupError) Unwrap() error { return errTarget }

// Only known messages and explicitly selected configuration details may cross
// the channel. Command output and wrapped errors may include secrets.
func validationFailure(err error) error {
	var imageError *registry.Error
	if errors.As(err, &imageError) {
		return &protocol.ChannelError{Code: protocol.ErrCodeBadRequest, Message: imageError.Error()}
	}
	var bindError *bindMountError
	if errors.As(err, &bindError) {
		return &protocol.ChannelError{Code: protocol.ErrCodeBadRequest, Message: bindError.Error()}
	}
	var targetError *targetLookupError
	if errors.As(err, &targetError) {
		return &protocol.ChannelError{Code: protocol.ErrCodeBadRequest, Message: targetError.Error()}
	}
	var requirementError profileRequirementError
	if errors.As(err, &requirementError) {
		return &protocol.ChannelError{Code: protocol.ErrCodeBadRequest, Message: requirementError.Error()}
	}
	for _, known := range []error{
		errStackOwner, errRecovery, errTarget, errCompose, errDockerExecutable, errJournal, errRequirements, errExternalNetwork, errExternalVolume,
		errBindMount, errBindSource, errUnsupportedStack, errUnsupportedService, errDecryptEnvironment,
		errDecryptServiceEnvironment, errUndeclaredServiceEnvironment, stack.ErrInvalid,
	} {
		if errors.Is(err, known) {
			return &protocol.ChannelError{Code: protocol.ErrCodeBadRequest, Message: known.Error()}
		}
	}
	return err
}

func deploymentErrorMessage(err error, fallback string) string {
	var diagnostic *protocol.ChannelError
	if errors.As(validationFailure(err), &diagnostic) {
		return diagnostic.Message
	}
	if message := commandInterruption(err); message != "" {
		return message
	}
	return fallback
}

func validImages(images map[string]string) bool {
	if len(images) == 0 || len(images) > 256 {
		return false
	}
	for name, image := range images {
		if name == "" || !immutableImage.MatchString(image) {
			return false
		}
	}
	return true
}

// releaseToken binds the reviewed immutable image set to the snapshot and device files.
func releaseToken(t Target, s stack.Snapshot, images map[string]string) (string, error) {
	files, err := fingerprint(t, s)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(images)
	sum := sha256.Sum256(append([]byte("VIGIRA-RELEASE-V1\x00"+s.ID+"\x00"+s.Commit+"\x00"+files+"\x00"), b...))
	return hex.EncodeToString(sum[:]), nil
}

// imageOverride contains no rendered environment values and is safe to retain with the release journal.
func imageOverride(file string, images map[string]string) error {
	if !validImages(images) {
		return stack.ErrInvalid
	}
	services := map[string]any{}
	for name, image := range images {
		services[name] = map[string]string{"image": image}
	}
	b, err := json.Marshal(map[string]any{"services": services})
	if err != nil {
		return errJournal
	}
	// Each release owns a new file. Exclusive creation also refuses a symlink
	// or an orphaned override rather than overwriting an uncertain release.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errJournal
	}
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(file)
		return errJournal
	}
	return nil
}

func Register(c *channel.Client, r *Runner) {
	registerImageTags(c.Calls)
	c.Calls[protocol.MethodComposeImageSources] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var s stack.Snapshot
		if json.Unmarshal(p, &s) != nil {
			return nil, stack.ErrInvalid
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		t, m, err := r.target(s)
		if err != nil {
			return nil, validationFailure(err)
		}
		plan, err := r.composeModel(ctx, s, t, m, nil, true, nil)
		return plan, validationFailure(err)
	}
	c.Calls[protocol.MethodComposeImagePlan] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q struct {
			Snapshot stack.Snapshot    `json:"snapshot"`
			Images   map[string]string `json:"images"`
		}
		if json.Unmarshal(p, &q) != nil || !validImages(q.Images) {
			return nil, stack.ErrInvalid
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		t, m, err := r.target(q.Snapshot)
		if err != nil {
			return nil, validationFailure(err)
		}
		plan, err := r.modelWithImages(ctx, q.Snapshot, t, m, q.Images)
		return plan, validationFailure(err)
	}

	c.Calls[protocol.MethodComposeRefreshPlan] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q protocol.ComposeRefreshPlanRequest
		if json.Unmarshal(p, &q) != nil {
			return nil, stack.ErrInvalid
		}
		for _, entry := range q.Reuse {
			if entry.Source == "" || !immutableImage.MatchString(entry.Image) {
				return nil, stack.ErrInvalid
			}
		}
		plan, err := r.plan(ctx, q.Snapshot, q.Reuse)
		return plan, validationFailure(err)
	}
	c.Calls[protocol.MethodComposeDiscover] = func(ctx context.Context, p json.RawMessage) (any, error) { return r.DiscoverImports(ctx) }
	for method, handler := range map[string]func(context.Context, protocol.ComposeImportRequest) (any, error){
		protocol.MethodComposeImportPreview: func(ctx context.Context, q protocol.ComposeImportRequest) (any, error) {
			return r.PreviewImport(ctx, q)
		},
		protocol.MethodComposeImportPrepare: func(ctx context.Context, q protocol.ComposeImportRequest) (any, error) {
			return r.PrepareImport(ctx, q)
		},
		protocol.MethodComposeImportConfirm: func(ctx context.Context, q protocol.ComposeImportRequest) (any, error) {
			return r.ConfirmImport(ctx, q)
		},
	} {
		c.Calls[method] = func(ctx context.Context, p json.RawMessage) (any, error) {
			var q protocol.ComposeImportRequest
			if json.Unmarshal(p, &q) != nil {
				return nil, stack.ErrInvalid
			}
			return handler(ctx, q)
		}
	}
	c.Calls[protocol.MethodComposeTargets] = func(ctx context.Context, p json.RawMessage) (any, error) { return r.TargetInfo(), nil }
	c.Calls[protocol.MethodComposeRecipient] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q protocol.ComposeCreateTarget
		if json.Unmarshal(p, &q) != nil {
			return nil, stack.ErrInvalid
		}
		return r.EnvironmentRecipient(q)
	}
	c.Calls[protocol.MethodComposeCreate] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q protocol.ComposeCreateTarget
		if json.Unmarshal(p, &q) != nil {
			return nil, stack.ErrInvalid
		}
		return r.CreateTarget(ctx, q)
	}

	c.Calls[protocol.MethodComposeValidate] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var s stack.Snapshot
		if json.Unmarshal(p, &s) != nil {
			return nil, stack.ErrInvalid
		}
		plan, err := r.Plan(ctx, s)
		return plan, validationFailure(err)
	}
	c.Calls[protocol.MethodComposeDeploy] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q Request
		if json.Unmarshal(p, &q) != nil {
			return nil, stack.ErrInvalid
		}
		// The host owns execution once accepted. A Vigara self-update must not
		// kill Compose when replacing the server closes its channel connection.
		deployCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Minute)
		defer cancel()
		result, err := r.Deploy(deployCtx, q)
		if err != nil {
			status := "failed"
			if errors.Is(err, errJournal) {
				status = "unknown"
			}
			message := deploymentErrorMessage(err, "The device agent could not prepare the deployment. Check the agent journal for this job.")
			c.Logger.Warn("could not prepare stack deployment", "jobId", q.Job.ID, "error", err.Error())
			return stack.Result{Status: status, Stage: "validate", Message: message, JobID: q.Job.ID, Commit: q.Job.Snapshot.Commit, ConfigurationRevision: stack.ConfigurationRevision(q.Job.Snapshot), PlanToken: q.Token, Images: q.Images, Readiness: "not-checked"}, nil
		}
		return result, nil
	}
	// A distinct method lets older agents reject recreation explicitly instead
	// of silently ignoring the newer Job.Recreate field.
	c.Calls[protocol.MethodComposeRecreate] = c.Calls[protocol.MethodComposeDeploy]
	c.Calls[protocol.MethodComposeRemove] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q protocol.ComposeRemoveRequest
		if json.Unmarshal(p, &q) != nil {
			return nil, stack.ErrInvalid
		}
		result, err := r.remove(context.WithoutCancel(ctx), protocol.ComposeCleanupRequest{ComposeRemoveRequest: q})
		return result, validationFailure(err)
	}
	c.Calls[protocol.MethodComposeRemovePreview] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q protocol.ComposeCleanupRequest
		if json.Unmarshal(p, &q) != nil {
			return nil, stack.ErrInvalid
		}
		preview, err := r.removePreview(ctx, q)
		return preview, validationFailure(err)
	}
	c.Calls[protocol.MethodComposeRemoveVolumes] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q protocol.ComposeCleanupRequest
		if json.Unmarshal(p, &q) != nil || q.Token == "" {
			return nil, stack.ErrInvalid
		}
		result, err := r.remove(context.WithoutCancel(ctx), q)
		return result, validationFailure(err)
	}
	c.Calls[protocol.MethodComposeStatus] = func(ctx context.Context, p json.RawMessage) (any, error) {
		var q struct {
			StackID string `json:"stackId"`
			JobID   string `json:"jobId"`
		}
		if json.Unmarshal(p, &q) != nil || !stack.ValidID(q.StackID) || !stack.CommitPattern.MatchString(q.JobID) {
			return nil, stack.ErrInvalid
		}
		t, ok := r.lookup(q.StackID)
		if !ok {
			return nil, errTarget
		}
		var result stack.Result
		b, e := os.ReadFile(filepath.Join(t.Directory, ".vigara-jobs", q.JobID+".json"))
		if e != nil || json.Unmarshal(b, &result) != nil {
			return stack.Result{Status: "unknown", Stage: "reconcile", Message: "No final result recorded. Inspect the device before another deployment."}, nil
		}
		return result, nil
	}
}

func (r *Runner) target(s stack.Snapshot) (Target, stack.Manifest, error) {
	_, _, m, e := placement.ResolveRuntime(s)
	if e != nil {
		return Target{}, m, e
	}
	t, ok := r.lookup(s.ID)
	if !ok {
		return t, m, &targetLookupError{stackID: s.ID, managedRoot: r.ManagedRoot}
	}
	if t.ProjectName != m.ProjectName || !filepath.IsAbs(t.Directory) || runtime.GOOS == "windows" {
		return t, m, errTarget
	}
	actual, e := filepath.EvalSymlinks(t.Directory)
	if e != nil || filepath.Clean(actual) != filepath.Clean(t.Directory) {
		return t, m, errTarget
	}
	info, e := os.Stat(t.Directory)
	if e != nil || !info.IsDir() {
		return t, m, errTarget
	}
	return t, m, nil
}
func safeFile(root, p string) error {
	if !stack.ValidPath(p) {
		return stack.ErrInvalid
	}
	current := root
	for _, part := range strings.Split(p, "/") {
		current = filepath.Join(current, part)
		info, e := os.Lstat(current)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || info.Mode()&os.ModeSymlink != 0 {
			return errTarget
		}
	}
	return nil
}
func fingerprint(t Target, s stack.Snapshot) (string, error) {
	h := sha256.New()
	h.Write([]byte(stack.Digest(s) + "\x00" + t.Directory + "\x00" + t.ProjectName))
	keys := []string{}
	for p := range s.Files {
		keys = append(keys, p)
	}
	if m, err := stack.Validate(s); err == nil {
		for _, input := range m.Compose.EnvironmentFiles {
			keys = append(keys, input.Target)
		}
	}
	sort.Strings(keys)
	for _, p := range keys {
		if e := safeFile(t.Directory, p); e != nil {
			return "", e
		}
		full := filepath.Join(t.Directory, filepath.FromSlash(p))
		info, e := os.Lstat(full)
		if os.IsNotExist(e) {
			h.Write([]byte(p + "\x00missing\x00"))
			continue
		}
		if e != nil || !info.Mode().IsRegular() || info.Size() > 128<<10 {
			return "", errTarget
		}
		b, e := os.ReadFile(full)
		if e != nil {
			return "", errTarget
		}
		sum := sha256.Sum256(b)
		h.Write([]byte(p + "\x00" + hex.EncodeToString(sum[:]) + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func (r *Runner) command(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.commandWithStderr(ctx, dir, io.Discard, args...)
}

func (r *Runner) commandWithStderr(ctx context.Context, dir string, stderr io.Writer, args ...string) ([]byte, error) {
	if r.runCommand != nil {
		return r.runCommand(ctx, dir, args...)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	// Do not interpolate server or agent service secrets into Compose.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "DOCKER_HOST=" + r.DockerHost, "COMPOSE_DISABLE_ENV_FILE=1", "COMPOSE_ANSI=never", "COMPOSE_PROGRESS=plain"}
	// Only inherit trusted agent configuration, never interpolated stack secrets.
	for _, key := range []string{"DOCKER_CONFIG", "USERPROFILE", "SystemRoot"} {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	out := &limitWriter{limit: 2 << 20}
	cmd.Stdout = out
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errDockerExecutable
		}
		return nil, errCompose
	}
	return out.Bytes(), nil
}

func (r *Runner) composeConfig(ctx context.Context, dir string, resolvingImages bool, args ...string) ([]byte, error) {
	var stderr applyDiagnostics
	out, err := r.commandWithStderr(ctx, dir, &stderr, args...)
	if errors.Is(err, errCompose) {
		return nil, &protocol.ChannelError{Code: protocol.ErrCodeBadRequest, Message: describeConfigFailure(stderr.buf.String(), resolvingImages)}
	}
	return out, err
}

type limitWriter struct {
	bytes.Buffer
	limit int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.Len()+len(p) > w.limit {
		return 0, errCompose
	}
	return w.Buffer.Write(p)
}

func (r *Runner) workspace(ctx context.Context, s stack.Snapshot, m stack.Manifest, original ...string) (string, []string, error) {
	dir, e := os.MkdirTemp("", "vigara-compose-")
	if e != nil {
		return "", nil, errTarget
	}
	fail := func(e error) (string, []string, error) { os.RemoveAll(dir); return "", nil, e }
	for p, v := range s.Files {
		dest := filepath.Join(dir, filepath.FromSlash(p))
		if os.MkdirAll(filepath.Dir(dest), 0700) != nil || os.WriteFile(dest, []byte(v), 0600) != nil {
			return fail(errTarget)
		}
	}
	projectDir := dir
	if len(original) > 0 && original[0] != "" {
		projectDir = original[0]
	}
	args := []string{"compose", "-p", m.ProjectName, "--project-directory", projectDir}
	for _, p := range m.Compose.Files {
		args = append(args, "-f", filepath.Join(dir, filepath.FromSlash(p)))
	}
	for i, input := range m.Compose.InterpolationFiles {
		plain, e := composesecrets.DecryptDotenv(ctx, r.SOPS, r.identityPath(), []byte(s.Files[input.Path]))
		if e != nil {
			return fail(errDecryptEnvironment)
		}
		env := filepath.Join(dir, fmt.Sprintf(".vigara-input-%d", i))
		if os.WriteFile(env, plain, 0600) != nil {
			return fail(errTarget)
		}
		args = append(args, "--env-file", env)
	}
	for _, input := range m.Compose.EnvironmentFiles {
		plain, err := composesecrets.DecryptDotenv(ctx, r.SOPS, r.identityPath(), []byte(s.Files[input.Path]))
		if err != nil {
			return fail(errDecryptServiceEnvironment)
		}
		file := filepath.Join(dir, filepath.FromSlash(input.Target))
		if os.MkdirAll(filepath.Dir(file), 0700) != nil || os.WriteFile(file, plain, 0600) != nil {
			return fail(errTarget)
		}
	}
	for _, path := range m.Compose.Files {
		var doc map[string]any
		if yaml.Unmarshal([]byte(s.Files[path]), &doc) != nil {
			return fail(stack.ErrInvalid)
		}
		services, _ := doc["services"].(map[string]any)
		for _, value := range services {
			service, _ := value.(map[string]any)
			if service == nil {
				continue
			}
			if raw, exists := service["env_file"]; exists {
				refs, err := environmentReferences(raw)
				if err != nil {
					return fail(err)
				}
				mapped := []any{}
				for _, ref := range refs {
					found := false
					for _, input := range m.Compose.EnvironmentFiles {
						if input.Target == ref {
							mapped = append(mapped, filepath.Join(dir, filepath.FromSlash(input.Target)))
							found = true
							break
						}
					}
					if !found {
						return fail(errUndeclaredServiceEnvironment)
					}
				}
				service["env_file"] = mapped
			}
		}
		raw, err := yaml.Marshal(doc)
		if err != nil || os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), raw, 0600) != nil {
			return fail(errTarget)
		}
	}
	return dir, args, nil
}

func environmentReferences(raw any) ([]string, error) {
	var items []any
	switch v := raw.(type) {
	case string:
		items = []any{v}
	case []any:
		items = v
	default:
		return nil, stack.ErrInvalid
	}
	refs := []string{}
	for _, item := range items {
		var path string
		switch v := item.(type) {
		case string:
			path = v
		case map[string]any:
			var ok bool
			path, ok = v["path"].(string)
			if !ok || len(v) > 2 || v["format"] != nil {
				return nil, stack.ErrInvalid
			}
			for key := range v {
				if key != "path" && key != "required" {
					return nil, stack.ErrInvalid
				}
			}
			if required, exists := v["required"]; exists && required != true {
				return nil, stack.ErrInvalid
			}
		default:
			return nil, stack.ErrInvalid
		}
		path = strings.TrimPrefix(path, "./")
		if !stack.ValidPath(path) {
			return nil, stack.ErrInvalid
		}
		refs = append(refs, path)
	}
	return refs, nil
}

// model checks storage before applying. Relative binds are resolved against the original approved directory.
// Builds, includes, hooks, service env files and file-based configs/secrets are excluded in this first runner.
func (r *Runner) model(ctx context.Context, s stack.Snapshot, t Target, m stack.Manifest) (Plan, error) {
	return r.modelWithImages(ctx, s, t, m, nil)
}

func (r *Runner) modelWithImages(ctx context.Context, s stack.Snapshot, t Target, m stack.Manifest, images map[string]string) (Plan, error) {
	return r.composeModel(ctx, s, t, m, images, false, nil)
}

func (r *Runner) composeModel(ctx context.Context, s stack.Snapshot, t Target, m stack.Manifest, images map[string]string, sourcesOnly bool, reuse map[string]protocol.ComposeImageReuse) (Plan, error) {
	plan := Plan{ProjectName: m.ProjectName, Services: []string{}}
	if err := validateRecoveryPaths(s, m); err != nil {
		return plan, err
	}
	if err := checkRecoveryTarget(t); err != nil {
		return plan, err
	}
	p, _, _, e := placement.ResolveRuntime(s)
	if e != nil {
		return plan, e
	}
	if e = r.preflight(ctx, t.Directory, p); e != nil {
		return plan, e
	}
	for _, p := range m.Compose.Files {
		var raw map[string]any
		if yaml.Unmarshal([]byte(s.Files[p]), &raw) != nil {
			return plan, stack.ErrInvalid
		}
		for _, key := range []string{"include", "configs", "secrets"} {
			if _, ok := raw[key]; ok {
				return plan, stack.ErrInvalid
			}
		}
		services, ok := raw["services"].(map[string]any)
		if !ok {
			if raw["services"] == nil {
				continue
			}
			return plan, stack.ErrInvalid
		}
		for _, value := range services {
			service, ok := value.(map[string]any)
			if !ok {
				return plan, stack.ErrInvalid
			}
			for _, key := range []string{"build", "develop", "extends", "configs", "secrets", "post_start", "pre_start", "pre_stop", "label_file", "credential_spec", "use_api_socket", "provider", "profiles"} {
				if _, ok := service[key]; ok {
					return plan, errUnsupportedService
				}
			}
			if volumes, ok := service["volumes"].([]any); ok {
				for _, v := range volumes {
					var source string
					switch mount := v.(type) {
					case string:
						source, _, _ = strings.Cut(mount, ":")
					case map[string]any:
						source, _ = mount["source"].(string)
					}
					// Parent-relative or interpolated storage paths cannot be proven equivalent in the private validation workspace.
					if !t.Imported && (strings.Contains(source, "$") || source == ".." || strings.HasPrefix(source, "../") || strings.Contains(source, "/../")) {
						return plan, errBindSource
					}
				}
			}
		}
	}
	projectDir := ""
	if t.Imported {
		projectDir = t.Directory
	}
	dir, args, e := r.workspace(ctx, s, m, projectDir)
	if e != nil {
		return plan, e
	}
	defer os.RemoveAll(dir)
	if images != nil {
		override := filepath.Join(dir, ".vigara-images.json")
		if e := imageOverride(override, images); e != nil {
			return plan, e
		}
		args = append(args, "-f", override)
	}
	configArgs := append(args, "config", "--format", "json")
	b, e := r.composeConfig(ctx, dir, false, configArgs...)
	if e != nil {
		return plan, e
	}
	if images == nil {
		// Preserve the interpolated source references for monitoring.
		var source struct {
			Services map[string]struct{ Image string }
		}
		if json.Unmarshal(b, &source) != nil {
			return plan, errCompose
		}
		plan.Tracking = map[string]string{}
		for name, svc := range source.Services {
			plan.Tracking[name] = svc.Image
		}
		if sourcesOnly {
			plan.Images = plan.Tracking
			for name := range plan.Tracking {
				plan.Services = append(plan.Services, name)
			}
			sort.Strings(plan.Services)
			return plan, nil
		}
	}
	var model struct {
		Networks map[string]struct {
			Name     string
			External bool
		} `json:"networks"`
		Volumes map[string]struct {
			Name     string
			External bool
		} `json:"volumes"`
		Services map[string]struct {
			Image     string              `json:"image"`
			Platform  string              `json:"platform"`
			Build     any                 `json:"build"`
			Develop   any                 `json:"develop"`
			Extends   any                 `json:"extends"`
			EnvFile   any                 `json:"env_file"`
			PostStart any                 `json:"post_start"`
			PreStop   any                 `json:"pre_stop"`
			PreStart  any                 `json:"pre_start"`
			Volumes   []composeBindVolume `json:"volumes"`
			Configs   any                 `json:"configs"`
			Secrets   any                 `json:"secrets"`
		} `json:"services"`
	}
	if json.Unmarshal(b, &model) != nil || len(model.Services) == 0 {
		return plan, errCompose
	}
	plan.Images = make(map[string]string, len(model.Services))
	plan.Platforms = make(map[string]string)
	for _, network := range model.Networks {
		if network.External {
			if _, e := r.command(ctx, dir, "network", "inspect", "--format", "{{.Name}}", network.Name); e != nil {
				return plan, errExternalNetwork
			}
		}
	}
	for _, volume := range model.Volumes {
		if volume.External {
			if _, e := r.command(ctx, dir, "volume", "inspect", "--format", "{{.Name}}", volume.Name); e != nil {
				return plan, errExternalVolume
			}
		}
	}
	var omittedCreation *bool
	resolved := make(map[string]string)
	resolve := r.resolveImage
	if resolve == nil {
		resolve = registry.Default.Resolve
	}
	serviceNames := make([]string, 0, len(model.Services))
	for name := range model.Services {
		serviceNames = append(serviceNames, name)
	}
	sort.Strings(serviceNames)
	for _, name := range serviceNames {
		svc := model.Services[name]
		if previous, ok := reuse[name]; images == nil && ok && previous.Source == svc.Image && svc.Platform == "" && !immutableImage.MatchString(svc.Image) {
			svc.Image = previous.Image
		}
		if images == nil && !immutableImage.MatchString(svc.Image) {
			if pinned, ok := resolved[svc.Image]; ok {
				svc.Image = pinned
			} else {
				source := svc.Image
				pinned, err := resolve(ctx, source)
				if err != nil {
					return plan, err
				}
				resolved[source], svc.Image = pinned, pinned
			}
		}
		if !immutableImage.MatchString(svc.Image) || svc.Build != nil || svc.Develop != nil || svc.Extends != nil || (svc.EnvFile != nil && len(m.Compose.EnvironmentFiles) == 0) || svc.Configs != nil || svc.Secrets != nil || svc.PostStart != nil || svc.PreStop != nil || svc.PreStart != nil {
			return plan, errUnsupportedStack
		}
		for _, v := range svc.Volumes {
			if v.Type == "bind" {
				source := v.Source
				if rel, e := filepath.Rel(dir, source); e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
					source = filepath.Join(t.Directory, rel)
				}
				if !filepath.IsAbs(source) {
					return plan, errTarget
				}
				if _, e := os.Stat(source); e != nil {
					if os.IsNotExist(e) {
						creation := omittedCreation
						if v.Bind != nil && v.Bind.CreateHostPath != nil {
							creation = v.Bind.CreateHostPath
						}
						if creation == nil {
							value, err := r.omittedBindCreation(ctx, dir)
							if err != nil {
								return plan, err
							}
							omittedCreation = &value
							creation = omittedCreation
						}
						// Leave directory creation to Compose during up.
						if *creation {
							continue
						}
					}
					return plan, newBindMountError(name, source, v.Target, e)
				}
			}
		}
		plan.Services = append(plan.Services, name)
		plan.Images[name] = svc.Image
		if svc.Platform != "" {
			plan.Platforms[name] = svc.Platform
		}
	}
	if !validImages(plan.Images) || (images != nil && !stack.Equal(images, plan.Images)) {
		return plan, errCompose
	}
	sort.Strings(plan.Services)
	plan.Token, e = releaseToken(t, s, plan.Images)
	return plan, e
}
func (r *Runner) Plan(ctx context.Context, s stack.Snapshot) (Plan, error) {
	return r.plan(ctx, s, nil)
}

func (r *Runner) plan(ctx context.Context, s stack.Snapshot, reuse map[string]protocol.ComposeImageReuse) (Plan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, m, e := r.target(s)
	if e != nil {
		return Plan{}, e
	}
	plan, err := r.composeModel(ctx, s, t, m, nil, false, reuse)
	if err == nil {
		plan.ImageReview = r.reviewImages(ctx, t.Directory, plan)
	}
	return plan, err
}

func (r *Runner) Deploy(ctx context.Context, q Request) (stack.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := q.Job.Snapshot
	t, m, e := r.target(s)
	if e != nil {
		return stack.Result{}, e
	}
	owner, e := r.stackOwnership()
	if e != nil {
		return stack.Result{}, e
	}
	if !stack.CommitPattern.MatchString(q.Job.ID) || !stack.CommitPattern.MatchString(s.Commit) || q.Token == "" || !validImages(q.Images) {
		return stack.Result{}, stack.ErrInvalid
	}
	journal := filepath.Join(t.Directory, ".vigara-jobs")
	if info, e := os.Lstat(journal); e == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return stack.Result{}, errTarget
	}
	if os.MkdirAll(journal, 0700) != nil {
		return stack.Result{}, errTarget
	}
	record := filepath.Join(journal, q.Job.ID+".json")
	if b, e := os.ReadFile(record); e == nil {
		var result stack.Result
		if json.Unmarshal(b, &result) == nil && result.JobID == q.Job.ID && result.Commit == s.Commit && result.ConfigurationRevision == stack.ConfigurationRevision(s) && result.PlanToken == q.Token && stack.Equal(result.Images, q.Images) {
			if result.Status == "running" {
				result.Status = "unknown"
				result.Stage = "reconcile"
				result.Message = "No final result recorded. Inspect the device before another deployment."
			}
			return result, nil
		}
		return stack.Result{}, errJournal
	} else if !os.IsNotExist(e) {
		return stack.Result{}, errJournal
	}
	lock := filepath.Join(journal, "active")
	if os.Mkdir(lock, 0700) != nil {
		return stack.Result{}, errors.New("another deployment is active or an interrupted deployment needs device review")
	}
	defer os.Remove(lock)
	// Another process may have finished this job between our first read and
	// acquiring the directory lock. Never replace its final/uncertain record.
	if _, e := os.Lstat(record); !os.IsNotExist(e) {
		return stack.Result{}, errJournal
	}
	result := stack.Result{Status: "failed", Stage: "validate", JobID: q.Job.ID, Commit: s.Commit, ConfigurationRevision: stack.ConfigurationRevision(s), PlanToken: q.Token, Images: q.Images, Readiness: "not-checked"}
	persist := func() bool {
		b, _ := json.Marshal(result)
		f, e := os.CreateTemp(journal, ".vigara-result-")
		if e != nil {
			return false
		}
		tmp := f.Name()
		defer os.Remove(tmp)
		_, e = f.Write(b)
		syncErr := f.Sync()
		closeErr := f.Close()
		if e != nil || syncErr != nil || closeErr != nil || os.Rename(tmp, record) != nil {
			return false
		}
		// A durable rename is essential: an acknowledged release must survive a restart
		// without allowing an uncertain apply to execute again.
		d, e := os.Open(journal)
		if e != nil {
			return false
		}
		e = d.Sync()
		closeErr = d.Close()
		return e == nil && closeErr == nil
	}
	// Record execution before any mutation. A repeated request never silently re-runs an uncertain deployment.
	result.Status = "running"
	result.Message = "Deployment started; inspect device state if no final result follows."
	if !persist() {
		return stack.Result{}, errJournal
	}
	fail := func(stage, message string) (stack.Result, error) {
		result.Status = "failed"
		result.Stage = stage
		result.Message = message
		if !persist() {
			return stack.Result{}, errJournal
		}
		return result, nil
	}
	plan, e := r.modelWithImages(ctx, s, t, m, q.Images)
	if e != nil {
		return fail("validate", deploymentErrorMessage(e, "The agent could not validate the selected release on this device."))
	}
	if plan.Token != q.Token {
		return fail("validate", "Device files or resolved release inputs changed after the deployment preview. Review a new preview.")
	}
	result.Stage = "write"
	result.Message = "Saving the selected revision on this device."
	if !persist() {
		return stack.Result{}, errJournal
	}
	dir, args, e := r.workspace(ctx, s, m)
	if e != nil {
		return fail("validate", deploymentErrorMessage(e, "The agent could not prepare the Compose configuration on this device."))
	}
	defer os.RemoveAll(dir)
	// Apply files only after validation, preserving the existing project directory and data paths.
	// No files or volumes are deleted, and no compose down operation is issued.
	ownershipRoot := r.ManagedRoot
	if ownershipRoot == "" {
		ownershipRoot = filepath.Dir(t.Directory)
	}
	if owner.directory(ownershipRoot, t.Directory) != nil {
		return fail("write", errStackOwner.Error())
	}
	for p, v := range s.Files {
		if safeFile(t.Directory, p) != nil {
			return fail("write", "Target path changed.")
		}
		full := filepath.Join(t.Directory, filepath.FromSlash(p))
		if owner.parents(t.Directory, p) != nil {
			return fail("write", "Could not prepare stack files.")
		}
		temp, e := os.CreateTemp(filepath.Dir(full), ".vigara-write-")
		if e != nil {
			return fail("write", "Could not save stack files.")
		}
		tmp := temp.Name()
		_ = temp.Chmod(0600)
		if owner.file(temp) != nil {
			_ = temp.Close()
			_ = os.Remove(tmp)
			return fail("write", errStackOwner.Error())
		}
		_, e = temp.WriteString(v)
		closeErr := temp.Close()
		if e != nil || closeErr != nil || os.Rename(tmp, full) != nil {
			os.Remove(tmp)
			return fail("write", "Could not replace a stack file.")
		}
	}
	for _, input := range m.Compose.EnvironmentFiles {
		if safeFile(t.Directory, input.Target) != nil {
			return fail("write", "Environment target path changed.")
		}
		plain, e := os.ReadFile(filepath.Join(dir, filepath.FromSlash(input.Target)))
		if e != nil {
			return fail("write", "Could not prepare environment input.")
		}
		full := filepath.Join(t.Directory, filepath.FromSlash(input.Target))
		if owner.parents(t.Directory, input.Target) != nil {
			return fail("write", "Could not prepare environment target.")
		}
		f, e := os.CreateTemp(filepath.Dir(full), ".vigara-env-")
		if e != nil {
			return fail("write", "Could not save environment input.")
		}
		temporary := f.Name()
		_ = f.Chmod(0600)
		if owner.file(f) != nil {
			_ = f.Close()
			_ = os.Remove(temporary)
			return fail("write", errStackOwner.Error())
		}
		_, e = f.Write(plain)
		closeErr := f.Close()
		if e != nil || closeErr != nil || os.Rename(temporary, full) != nil {
			os.Remove(temporary)
			return fail("write", "Could not save environment input.")
		}
	}
	// Compose applies exactly the registry digests reviewed in the preview, even if tags moved.
	// Keep this non-secret override beside the journal for post-deployment inspection.
	override := filepath.Join(journal, q.Job.ID+".images.json")
	if imageOverride(override, q.Images) != nil {
		return stack.Result{}, errJournal
	}
	args, e = r.recovery(ctx, t, m, dir, override)
	if e != nil {
		return fail("write", "Could not prepare validated standalone recovery files on this device.")
	}
	if q.Job.Pull {
		missing := r.missingPullServices(ctx, t.Directory, plan)
		if len(missing) > 0 {
			result.Stage = "pull"
			result.Message = "Downloading container images."
			if !persist() {
				return stack.Result{}, errJournal
			}
			var stderr applyDiagnostics
			pullArgs := append(append([]string{}, args...), "pull", "--quiet", "--policy", "always", "--")
			pullArgs = append(pullArgs, missing...)
			if _, e = r.commandWithStderr(ctx, t.Directory, &stderr, pullArgs...); e != nil {
				reason := commandInterruption(e)
				if reason == "" {
					missingImages := make(map[string]string, len(missing))
					for _, service := range missing {
						missingImages[service] = q.Images[service]
					}
					reason = describeRegistryPullFailure(stderr.buf.String(), missingImages)
				}
				if reason == "" {
					reason = "Docker could not download the reviewed images. Check registry access and available disk space on the target device."
				}
				return fail("pull", reason)
			}
		}
	}
	result.Stage = "apply"
	result.Message = "Applying saved configuration and waiting for services."
	if !persist() {
		return stack.Result{}, errJournal
	}
	var stderr applyDiagnostics
	if _, e = r.commandWithStderr(ctx, t.Directory, &stderr, append(args, deploymentUpArgs(q.Job.Recreate)...)...); e != nil {
		if message := commandInterruption(e); message != "" {
			return fail("apply", message)
		}
		message, readiness := describeApplyFailure(stderr.buf.String(), q.Images)
		result.Readiness = readiness
		return fail("apply", message)
	}
	result.Status = "succeeded"
	result.Stage = "complete"
	result.Readiness = "compose-wait-passed"
	result.Message = "Compose --wait completed. Readiness follows Compose conditions; services without healthchecks may only be running. Application readiness was not independently checked."
	if !persist() {
		return stack.Result{}, errJournal
	}
	return result, nil
}

func deploymentUpArgs(recreate bool) []string {
	args := []string{"up", "--detach", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "120"}
	if recreate {
		args = append(args, "--force-recreate")
	}
	return args
}
