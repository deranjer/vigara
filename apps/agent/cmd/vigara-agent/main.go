package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	agentchannel "github.com/deranjer/vigara/apps/agent/internal/channel"
	"github.com/deranjer/vigara/apps/agent/internal/collector"
	dockercollector "github.com/deranjer/vigara/apps/agent/internal/collector/docker"
	"github.com/deranjer/vigara/apps/agent/internal/composedeploy"
	"github.com/deranjer/vigara/apps/agent/internal/dockerapi"
	"github.com/deranjer/vigara/apps/agent/internal/dockerchannel"
	"github.com/deranjer/vigara/apps/agent/internal/hostshell"
	"github.com/deranjer/vigara/apps/agent/internal/mountfiles"
	agentruntime "github.com/deranjer/vigara/apps/agent/internal/runtime"
	"github.com/deranjer/vigara/apps/agent/internal/selfupdate"
	"github.com/deranjer/vigara/internal/composeadoption"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/serverurl"
)

func main() {
	if filepath.Base(os.Args[0]) == "docker-credential-vigara" {
		if err := dockerapi.ServeRegistryHelper(os.Args[1:], os.Stdin, os.Stdout); err != nil {
			// Docker recognizes this exact absence diagnostic. Other failures
			// contain no registry response, credential or local path.
			fmt.Fprintln(os.Stdout, err.Error())
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	legacy, err := inheritLegacyServiceEnvironment()
	if err != nil {
		logger.Error("could not load legacy agent service configuration", "error", err)
		os.Exit(1)
	}
	if legacy {
		logger.Warn("legacy VIGIRA_ service settings are in use; migrate them to VIGARA_ during maintenance")
	}
	if err := execute(os.Args[1:], logger); err != nil {
		logger.Error("agent stopped", "error", err)
		os.Exit(1)
	}
}

func execute(args []string, logger *slog.Logger) error {
	if len(args) == 0 {
		args = []string{"run"}
	}
	statePath, rest := extractStatePath(args)
	if len(rest) == 0 {
		return fmt.Errorf("usage: vigara-agent [--config PATH] enroll --server URL | run | compose-discover --root PATH")
	}
	switch rest[0] {
	case "configure-shell":
		if len(rest) != 2 || (rest[1] != "true" && rest[1] != "false") {
			return errors.New("configure-shell requires true or false")
		}
		state, err := agentruntime.Load(statePath)
		if err != nil {
			return err
		}
		state.ShellEnabled = rest[1] == "true"
		return agentruntime.Save(statePath, state)
	case "configure-updater":
		return selfupdate.Configure(statePath)
	case "update-client":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		return selfupdate.Run(ctx)
	case "enable-managed-backups":
		return agentruntime.ConfigureManagedBackups(statePath)
	case "enroll":
		client, err := agentruntime.NewClient(statePath)
		if err != nil {
			return err
		}
		flags := flag.NewFlagSet("enroll", flag.ContinueOnError)
		server := flags.String("server", "", "Vigara server URL (HTTPS, or loopback HTTP)")
		name := flags.String("name", hostname(), "device display name")
		insecure := flags.Bool("allow-insecure-private-http", false, "allow plain HTTP to a private-network or Tailscale server address (credentials and telemetry are unencrypted)")
		if err := flags.Parse(rest[1:]); err != nil {
			return err
		}
		if *server == "" {
			return fmt.Errorf("enroll requires --server")
		}
		client.State.AllowInsecurePrivateHTTP = *insecure
		if err := serverurl.Validate(*server, *insecure); err != nil {
			return err
		}
		if *insecure && !serverurl.IsSecure(*server) {
			logger.Warn("server connection is not encrypted; use only on a trusted private network or VPN", "server", *server)
		}
		logger.Info("enter one-time enrollment token")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read enrollment token: %w", err)
		}
		token := strings.TrimSpace(line)
		if token == "" {
			return fmt.Errorf("enrollment token is empty")
		}
		if err := client.Enroll(context.Background(), *server, token, *name); err != nil {
			return err
		}
		logger.Info("agent enrolled", "agentId", client.State.AgentID, "server", client.State.ServerURL, "stateFile", statePath)
		return nil
	case "run":
		client, err := agentruntime.NewClient(statePath)
		if err != nil {
			return err
		}
		if client.State.AgentID == "" {
			return fmt.Errorf("agent is not enrolled; run enroll first")
		}
		return runAgent(client, logger)
	case "compose-discover":
		return discoverCompose(rest[1:])
	default:
		return fmt.Errorf("usage: vigara-agent [--config PATH] enroll --server URL | run | compose-discover --root PATH")
	}
}

// discoverCompose is an operator-invoked, read-only local discovery command.
// Its JSON contains only paths, project labels, runtime state, IDs/start times,
// and mount bindings; no env, Config.Env, raw labels, or Compose values.
func discoverCompose(args []string) error {
	flags := flag.NewFlagSet("compose-discover", flag.ContinueOnError)
	root := flags.String("root", "", "local directory containing Compose applications")
	if err := flags.Parse(args); err != nil {
		return errors.New("invalid compose-discover options")
	}
	if *root == "" {
		return errors.New("compose-discover requires --root")
	}
	host := strings.TrimSpace(os.Getenv("VIGARA_DOCKER_HOST"))
	if host == "" {
		return errors.New("compose-discover requires locally configured VIGARA_DOCKER_HOST")
	}
	collector, err := dockercollector.New(dockercollector.Config{Enabled: true, Host: host})
	if err != nil {
		return errors.New("local Docker endpoint configuration is invalid")
	}
	snapshot, err := collector.ObserveCompose(context.Background())
	if err != nil {
		return err
	}
	preview, err := composeadoption.Discover(*root, snapshot)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(preview); err != nil {
		return errors.New("could not write adoption preview")
	}
	return nil
}

func extractStatePath(args []string) (string, []string) {
	path := os.Getenv("VIGARA_AGENT_CONFIG")
	if path == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			path = agentruntime.DefaultStatePath(dir)
		}
	}
	if path == "" {
		path = filepath.Join(".", "vigara-agent.json")
	}
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			path = args[i+1]
			args = append(args[:i], args[i+2:]...)
			break
		}
	}
	return path, args
}

func hostname() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "Vigara agent"
	}
	return name
}

func runAgent(client *agentruntime.Client, logger *slog.Logger) error {
	return runAsService(func(ctx context.Context) error {
		logger.Info("agent service started", "agentId", client.State.AgentID)
		live := agentchannel.NewClient(client.State.ServerURL, client.State.Credential, agentruntime.AgentVersion, client.State.AllowInsecurePrivateHTTP, client.Capabilities, logger)
		if runtime.GOOS == "linux" && serverurl.IsSecure(client.State.ServerURL) &&
			strings.EqualFold(strings.TrimSpace(os.Getenv("VIGARA_DOCKER_ENABLED")), "true") &&
			protocol.DockerTier(live.Capabilities()) == protocol.DockerModeDeploy {
			if err := dockerapi.InitRegistryVault(client.StatePath); err != nil {
				logger.Warn("Managed registry vault unavailable; existing Docker credential helpers remain in use")
			}
		}
		registerDocker(live, logger)
		hostshell.Register(live)
		live.Calls[protocol.MethodProcesses] = func(ctx context.Context, _ json.RawMessage) (any, error) { return collector.LiveProcesses(ctx) }
		guardUpdates(live)
		go live.Run(ctx)
		return client.Run(ctx)
	})
}

// registerDocker offers the Docker read methods over the live channel, but only when
// the local operator enabled Docker collection with a valid endpoint.
func registerDocker(live *agentchannel.Client, logger *slog.Logger) {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("VIGARA_DOCKER_ENABLED")), "true") {
		return
	}
	api, err := dockerapi.New(strings.TrimSpace(os.Getenv("VIGARA_DOCKER_HOST")), nil)
	if err != nil {
		logger.Warn("Docker live views are unavailable: the Docker endpoint configuration is invalid")
		return
	}
	if protocol.DockerTier(live.Capabilities()) == protocol.DockerModeDeploy {
		targets := map[string]composedeploy.Target{}
		validTargets := true
		if file := os.Getenv("VIGARA_COMPOSE_TARGETS_FILE"); file != "" {
			data, readErr := os.ReadFile(file)
			if readErr != nil || json.Unmarshal(data, &targets) != nil {
				logger.Warn("Compose deployment targets are invalid")
				validTargets = false
			}
		}
		managedRoot := os.Getenv("VIGARA_COMPOSE_MANAGED_ROOT")
		if managedRoot == "" {
			managedRoot = "/var/lib/vigira-agent/compose-stacks"
		}
		if validTargets {
			composedeploy.Register(live, &composedeploy.Runner{ManagedRoot: managedRoot, StackOwner: strings.TrimSpace(os.Getenv("VIGARA_COMPOSE_OWNER")), Targets: targets, DockerHost: strings.TrimSpace(os.Getenv("VIGARA_DOCKER_HOST")), SOPS: os.Getenv("VIGARA_SOPS_BINARY"), Identity: os.Getenv("VIGARA_COMPOSE_AGE_IDENTITY")})
		}
	}
	dockerchannel.Register(live, api)
	dockerchannel.RegisterResources(live, api)
	filesMode := strings.ToLower(strings.TrimSpace(os.Getenv("VIGARA_DOCKER_FILES")))
	if filesMode == "read" || filesMode == "write" {
		if runtime.GOOS != "linux" || !strings.HasPrefix(strings.TrimSpace(os.Getenv("VIGARA_DOCKER_HOST")), "unix://") {
			logger.Warn("mount file access requires an agent on the native Linux Docker host with a local Unix socket")
		} else if protocol.DockerTierRank(protocol.DockerTier(live.Capabilities())) >= protocol.DockerTierRank(protocol.DockerModeExec) {
			backupDir := os.Getenv("VIGARA_DOCKER_FILES_BACKUP_DIR")
			if backupDir == "" {
				backupDir = "/var/lib/vigira-agent/mount-file-backups"
			}
			dockerchannel.RegisterFiles(live, &mountfiles.Service{Resolver: api, Writable: filesMode == "write", BackupDirectory: backupDir})
			logger.Info("mount file access is enabled", "mode", filesMode)
		}
	}
	if protocol.DockerTierRank(protocol.DockerTier(live.Capabilities())) >= protocol.DockerTierRank(protocol.DockerModeManage) {
		dockerchannel.RegisterManage(live, api)
		dockerchannel.RegisterResourceManagement(live, api)
		logger.Info("container management is enabled on this host", "tier", protocol.DockerTier(live.Capabilities()))
	}
	if protocol.DockerTierRank(protocol.DockerTier(live.Capabilities())) >= protocol.DockerTierRank(protocol.DockerModeExec) {
		dockerchannel.RegisterExec(live, api)
		logger.Info("container terminals are enabled on this host")
	}
}

func interruptContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
