package runtime

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deranjer/vigara/apps/agent/internal/collector"
	"github.com/deranjer/vigara/apps/agent/internal/selfupdate"
	"github.com/deranjer/vigara/internal/modules"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/restic"
	"github.com/deranjer/vigara/internal/serverurl"
)

var AgentVersion = "0.1.0"

const MaxJobTimeout = 7 * 24 * time.Hour

type Client struct {
	StatePath string
	State     State
	HTTP      *http.Client
	Collector *collector.Collector
	// tiersSuppressed stops offering Docker management tiers after the server
	// rejected them as outside the enrollment scope, so monitoring keeps working.
	tiersSuppressed            atomic.Bool
	telemetryDeliverySupported bool
}

// httpStatusError is returned when the server answers with a non-success status.
type httpStatusError struct{ status int }

func (e *httpStatusError) Error() string { return fmt.Sprintf("server returned HTTP %d", e.status) }

// TelemetryDeliveryError reports a rejected telemetry batch after Cycle has
// still completed the normal poll. The snapshots remain queued for retry.
type TelemetryDeliveryError struct{ Err error }

func (e *TelemetryDeliveryError) Error() string { return "submit queued telemetry: " + e.Err.Error() }
func (e *TelemetryDeliveryError) Unwrap() error { return e.Err }

func NewClient(statePath string) (*Client, error) {
	state, err := Load(statePath)
	if err != nil {
		return nil, err
	}
	return &Client{StatePath: statePath, State: state, HTTP: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}, Collector: collector.New()}, nil
}

func (c *Client) Enroll(ctx context.Context, serverURL, token, name string) error {
	if err := validateServerURL(serverURL, c.State.AllowInsecurePrivateHTTP); err != nil {
		return err
	}
	capability := protocol.CapabilityReport{ProtocolVersion: protocol.CurrentVersion, Platform: runtime.GOOS, Architecture: runtime.GOARCH, AgentVersion: AgentVersion, Capabilities: c.capabilities()}
	identifiers := enrollmentIdentifiers()
	payload := enrollmentPayload(token, name, capability, identifiers)
	var result struct {
		AgentID    string `json:"agentId"`
		Credential string `json:"credential"`
	}
	if err := c.post(ctx, serverURL, "/api/agent/enroll", "", payload, &result); err != nil {
		return fmt.Errorf("enroll agent: %w", err)
	}
	if result.AgentID == "" || result.Credential == "" {
		return fmt.Errorf("server returned an incomplete agent identity")
	}
	c.State.ServerURL, c.State.AgentID, c.State.Credential = strings.TrimRight(serverURL, "/"), result.AgentID, result.Credential
	return Save(c.StatePath, c.State)
}

func enrollmentIdentifiers() []protocol.DeviceIdentifier {
	identifier, ok := platformIdentifier()
	if !ok {
		return nil
	}
	return []protocol.DeviceIdentifier{identifier}
}

func enrollmentPayload(token, name string, capability protocol.CapabilityReport, identifiers []protocol.DeviceIdentifier) map[string]any {
	payload := map[string]any{"token": token, "displayName": name, "capability": capability}
	if len(identifiers) > 0 {
		payload["identifiers"] = identifiers
	}
	return payload
}

func (c *Client) Cycle(ctx context.Context) (time.Duration, error) {
	release, err := selfupdate.Operation(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	if c.State.AgentID == "" || c.State.Credential == "" || c.State.ServerURL == "" {
		return 0, fmt.Errorf("agent is not enrolled; run enroll first")
	}
	if err := c.collectTelemetry(ctx); err != nil {
		return 0, err
	}
	if err := c.flushReports(ctx); err != nil {
		return 0, err
	}
	if c.State.ActiveJob != nil {
		if err := recoverInterruptedBackup(&c.State); err != nil {
			return 0, err
		}
		if err := Save(c.StatePath, c.State); err != nil {
			return 0, err
		}
		if err := c.flushReports(ctx); err != nil {
			return 0, err
		}
	}
	telemetryErr := c.flushTelemetry(ctx)
	request := protocol.AgentRequest{ProtocolVersion: protocol.CurrentVersion, AgentID: c.State.AgentID, AgentVersion: AgentVersion, Platform: runtime.GOOS, Architecture: runtime.GOARCH, Capabilities: c.capabilities(), SupportsBackupProgress: true, SupportsManagedBackups: c.State.ManagedBackups, ManagedBackupStatus: c.State.ManagedBackupStatus}
	if c.telemetryDeliverySupported {
		request.TelemetryDelivery = c.telemetryQueueStatus()
	}
	if c.State.Configuration != nil {
		request.KnownConfigVersion = c.State.Configuration.Version
	}
	var response protocol.AgentResponse
	err = c.post(ctx, c.State.ServerURL, "/api/agent/poll", c.State.Credential, request, &response)
	var rejected *httpStatusError
	if err != nil && errors.As(err, &rejected) && rejected.status == http.StatusForbidden && len(dockerTierCapabilities()) > 0 && !c.tiersSuppressed.Load() {
		// The server only rejects a report that exceeds the enrollment scope. Keep monitoring
		// working by dropping the Docker tiers, and say clearly how to enable them.
		slog.Warn("the server does not allow this agent's Docker management tiers; they are disabled until the device is re-enrolled with that access (or VIGARA_DOCKER_MODE is unset)")
		c.tiersSuppressed.Store(true)
		request.Capabilities = c.capabilities()
		response = protocol.AgentResponse{}
		err = c.post(ctx, c.State.ServerURL, "/api/agent/poll", c.State.Credential, request, &response)
	}
	if err != nil {
		return 0, fmt.Errorf("poll server: %w", err)
	}
	if response.ProtocolVersion != protocol.CurrentVersion {
		return 0, fmt.Errorf("server returned unsupported protocol %q", response.ProtocolVersion)
	}
	c.telemetryDeliverySupported = response.SupportsTelemetryDelivery
	if c.Collector != nil {
		c.Collector.ResourcesEnabled = response.SupportsResources
	}
	previousManagedProfile := c.State.ManagedBackupProfile
	c.applyManagedBackup(ctx, response.ManagedBackup)
	if response.Configuration != nil {
		c.State.Configuration = response.Configuration
		if err := Save(c.StatePath, c.State); err != nil {
			if response.ManagedBackup != nil && c.State.ManagedBackups {
				c.State.ManagedBackupProfile = previousManagedProfile
				c.State.ManagedBackupStatus = &protocol.ManagedBackupStatus{Revision: response.ManagedBackup.Revision, ErrorCode: "state_unavailable"}
			}
			return 0, err
		}
	}
	if response.Job != nil {
		if len(c.State.Pending) >= MaxQueuedReports {
			return 0, fmt.Errorf("offline report queue is full (%d)", MaxQueuedReports)
		}
		resultID, err := randomID()
		if err != nil {
			return 0, err
		}
		if response.Job.ModuleID == resticModuleID {
			c.State.ActiveJob = &ExecutionJournal{Job: *response.Job, ResultID: resultID, StartedAt: time.Now().UTC()}
			if err := Save(c.StatePath, c.State); err != nil {
				c.State.ActiveJob = nil
				return 0, err
			}
		}
		workCtx, workCancel := context.WithCancel(ctx)
		var progress func(restic.Progress) error
		stopProgress := func() error { return nil }
		if response.BackupProgressEnabled {
			progress, stopProgress = c.progressReporter(workCtx, workCancel, *response.Job)
		}
		result := c.executeJob(workCtx, *response.Job, resultID, progress)
		if progressErr := stopProgress(); progressErr != nil {
			result.Status = protocol.JobFailed
			result.Error = &protocol.Failure{Code: "progress_unavailable", Message: "Backup progress could not be confirmed; the backup process was stopped", Retryable: false}
		}
		workCancel()
		result.AttemptToken = response.Job.AttemptToken
		if err := c.State.Enqueue(result); err != nil {
			return 0, err
		}
		c.State.ActiveJob = nil
	}
	if err := Save(c.StatePath, c.State); err != nil {
		return 0, err
	}
	delay := time.Duration(response.PollAfterSeconds) * time.Second
	if delay < 5*time.Second {
		delay = 5 * time.Second
	}
	if delay > 300*time.Second {
		delay = 300 * time.Second
	}
	delay += time.Duration(rand.Int64N(int64(delay/10 + 1)))
	if telemetryErr != nil {
		return delay, &TelemetryDeliveryError{Err: telemetryErr}
	}
	return delay, nil
}

func recoverInterruptedBackup(state *State) error {
	if state.ActiveJob == nil {
		return nil
	}
	j := state.ActiveJob
	unknown := protocol.JobResult{ProtocolVersion: protocol.CurrentVersion, ID: j.ResultID, JobID: j.Job.ID, AttemptToken: j.Job.AttemptToken, AgentID: state.AgentID, ModuleID: j.Job.ModuleID, ModuleVersion: j.Job.ModuleVersion, Status: protocol.JobFailed, StartedAt: j.StartedAt, FinishedAt: time.Now().UTC(), Output: map[string]any{"resticStatus": restic.Interrupted, "backupOutcome": "unknown", "errorCode": "unknown_outcome"}, Error: &protocol.Failure{Code: "unknown_outcome", Message: "The agent restarted while this backup was running; its outcome is unknown and it was not replayed", Retryable: false}}
	if j.LastProgress != nil {
		unknown.Output["lastProgress"] = safeProgressData(*j.LastProgress)
	}
	if err := state.Enqueue(unknown); err != nil {
		return err
	}
	state.ActiveJob = nil
	return nil
}

// Capabilities reports what this agent offers, including the Docker tiers the
// local operator enabled.
func (c *Client) Capabilities() []string { return c.capabilities() }

func (c *Client) capabilities() []string {
	capabilities := []string{}
	if c.State.ShellEnabled && (runtime.GOOS == "linux" || runtime.GOOS == "windows") {
		capabilities = append(capabilities, protocol.CapabilityHostExec)
	}
	if c.State.ManagedBackups || resticCapabilityEnabled(c.State.ResticProfiles) {
		capabilities = append(capabilities, resticCapability)
	}
	if c.tiersSuppressed.Load() {
		return capabilities
	}
	return append(capabilities, dockerTierCapabilities()...)
}

// dockerTierCapabilities returns the Docker management tiers the local operator
// has enabled. They apply only when Docker collection itself is enabled, and an
// invalid VIGARA_DOCKER_MODE offers nothing rather than guessing.
func dockerTierCapabilities() []string {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("VIGARA_DOCKER_ENABLED")), "true") {
		return nil
	}
	capabilities, err := protocol.DockerTierCapabilities(os.Getenv("VIGARA_DOCKER_MODE"))
	if err != nil {
		slog.Warn("ignoring invalid Docker mode; no management capability is offered", "error", err)
		return nil
	}
	return capabilities
}

func (c *Client) executeJob(parent context.Context, job protocol.Job, resultID string, progressCallbacks ...func(restic.Progress) error) (result protocol.JobResult) {
	var onProgress func(restic.Progress) error
	if len(progressCallbacks) > 0 {
		onProgress = progressCallbacks[0]
	}
	started := time.Now().UTC()
	result = protocol.JobResult{ProtocolVersion: protocol.CurrentVersion, ID: resultID, JobID: job.ID, AgentID: c.State.AgentID, ModuleID: job.ModuleID, ModuleVersion: job.ModuleVersion, Status: protocol.JobFailed, StartedAt: started}
	defer func() {
		if recovered := recover(); recovered != nil {
			result.Status = protocol.JobFailed
			result.Error = &protocol.Failure{Code: "module_panic", Message: "The requested module failed unexpectedly", Retryable: false}
		}
		result.FinishedAt = time.Now().UTC()
	}()
	if job.ID == "" || job.ModuleID != resticModuleID || job.ModuleVersion != resticModuleVersion || job.Kind != "backup" {
		result.Error = &protocol.Failure{Code: "unsupported_capability", Message: "This agent cannot execute the requested module job", Retryable: false}
		return result
	}
	if !moduleEnabled(c.State.Configuration, resticModuleID, resticModuleVersion) {
		result.Error = &protocol.Failure{Code: "module_disabled", Message: "The requested module is not enabled in local desired configuration", Retryable: false}
		return result
	}
	if job.TimeoutSeconds <= 0 || job.TimeoutSeconds > int(MaxJobTimeout/time.Second) {
		result.Error = &protocol.Failure{Code: "invalid_timeout", Message: "The job has no valid execution timeout", Retryable: false}
		return result
	}
	deadline := started.Add(time.Duration(job.TimeoutSeconds) * time.Second)
	if !job.Deadline.IsZero() && job.Deadline.Before(deadline) {
		deadline = job.Deadline
	}
	if !deadline.After(started) {
		result.Status = protocol.JobTimedOut
		result.Error = &protocol.Failure{Code: "deadline_exceeded", Message: "The job deadline has expired", Retryable: true}
		return result
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	configuration := make(map[string]any, len(job.Settings))
	for key, value := range job.Settings {
		configuration[key] = value
	}
	grants := make([]modules.PermissionGrant, 0, len(job.Permissions))
	for _, grant := range job.Permissions {
		grants = append(grants, modules.PermissionGrant{Name: grant.Name, Scope: grant.Scope})
	}
	module := resticBackupModule{profiles: c.backupProfiles()}
	outcome, err := module.ExecuteWithProgress(ctx, modules.JobContext{JobID: job.ID, Configuration: configuration, Permissions: grants, StartedAt: started}, onProgress)
	if err != nil {
		code := err.Error()
		if !validProfileID(code) {
			code = "module_failed"
		}
		result.Error = &protocol.Failure{Code: code, Message: "The backup profile or its permission grant is invalid", Retryable: false}
		return result
	}
	result.Output = outcome.Output
	status, _ := outcome.Output["resticStatus"].(restic.Status)
	result.Output["backupOutcome"] = status
	if ctx.Err() == context.DeadlineExceeded {
		result.Status = protocol.JobTimedOut
		result.Error = &protocol.Failure{Code: "deadline_exceeded", Message: "The backup job exceeded its deadline", Retryable: true}
		return result
	}
	if parent.Err() != nil || status == restic.Canceled {
		result.Status = protocol.JobCancelled
		result.Error = &protocol.Failure{Code: "canceled", Message: "The backup job was canceled", Retryable: true}
		return result
	}
	if status == restic.Succeeded {
		result.Status = protocol.JobSucceeded
		return result
	}
	// v1 has no partial/interrupted job state. Preserve the runner's exact
	// outcome in output and report both as failed at the protocol boundary.
	code, _ := outcome.Output["errorCode"].(string)
	if code == "" {
		code = string(status)
	}
	message := "The backup did not complete successfully"
	if status == restic.Partial {
		message = "The backup saved a snapshot, but some files could not be read"
	}
	if status == restic.Interrupted {
		message = "The backup was interrupted; its snapshot outcome may be incomplete"
	}
	result.Error = &protocol.Failure{Code: code, Message: message, Retryable: false}
	return result
}

func safeProgressData(p protocol.BackupProgress) map[string]any {
	return map[string]any{"sequence": p.Sequence, "observedAt": p.ObservedAt, "phase": p.Phase, "filesDone": p.FilesDone, "filesTotal": p.FilesTotal, "bytesDone": p.BytesDone, "bytesTotal": p.BytesTotal, "percentDone": p.PercentDone}
}

func (c *Client) progressReporter(ctx context.Context, cancel context.CancelFunc, job protocol.Job) (func(restic.Progress) error, func() error) {
	var mu sync.Mutex
	lastSent := time.Time{}
	lastSentPhase := ""
	lastValue := restic.Progress{Phase: "starting"}
	var progressErr error
	send := func(value restic.Progress, force bool) error {
		mu.Lock()
		defer mu.Unlock()
		if c.State.ActiveJob == nil || c.State.ActiveJob.Job.ID != job.ID {
			progressErr = errors.New("backup journal unavailable")
			cancel()
			return progressErr
		}
		now := time.Now().UTC()
		if value.Phase != "" {
			lastValue = value
		}
		phaseChanged := value.Phase != "" && value.Phase != lastSentPhase
		if !force && !lastSent.IsZero() && now.Sub(lastSent) < 15*time.Second && !(phaseChanged && now.Sub(lastSent) >= 8*time.Second) {
			return nil
		}
		j := c.State.ActiveJob
		j.ProgressSequence++
		id, err := randomID()
		if err != nil {
			progressErr = errors.New("could not create progress identity")
			cancel()
			return progressErr
		}
		phase := lastValue.Phase
		if phase == "" {
			phase = "backup"
		}
		progress := protocol.BackupProgress{ProtocolVersion: protocol.CurrentVersion, ID: id, JobID: job.ID, AttemptToken: job.AttemptToken, AgentID: c.State.AgentID, Sequence: j.ProgressSequence, ObservedAt: now, Phase: phase, FilesDone: lastValue.FilesDone, FilesTotal: lastValue.FilesTotal, BytesDone: lastValue.BytesDone, BytesTotal: lastValue.BytesTotal, PercentDone: lastValue.PercentDone}
		j.LastProgress = &progress
		if err = Save(c.StatePath, c.State); err != nil {
			progressErr = errors.New("could not persist backup progress")
			cancel()
			return progressErr
		}
		// A rejected or unreachable heartbeat stops the child process so the server
		// cannot consider this attempt stale while it continues writing snapshots.
		for attempt := 0; attempt < 3; attempt++ {
			reportCtx, reportCancel := context.WithTimeout(ctx, 10*time.Second)
			err = c.post(reportCtx, c.State.ServerURL, "/api/agent/backups/progress", c.State.Credential, progress, nil)
			reportCancel()
			if err == nil {
				break
			}
			if attempt < 2 {
				timer := time.NewTimer(time.Duration(attempt+1) * 250 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					attempt = 2
				case <-timer.C:
				}
			}
		}
		if err != nil {
			progressErr = errors.New("backup progress was not accepted")
			cancel()
			return progressErr
		}
		lastSent = now
		lastSentPhase = phase
		return nil
	}
	if err := send(lastValue, true); err != nil {
		progressErr = err
		cancel()
	}
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := send(restic.Progress{}, true); err != nil {
					mu.Lock()
					if progressErr == nil {
						progressErr = err
					}
					mu.Unlock()
					cancel()
					return
				}
			}
		}
	}()
	callback := func(value restic.Progress) error {
		if value.Phase == "" {
			value.Phase = "backup"
		}
		return send(value, false)
	}
	finish := func() error { close(stop); <-stopped; mu.Lock(); defer mu.Unlock(); return progressErr }
	return callback, finish
}

func moduleEnabled(configuration *protocol.AgentConfiguration, moduleID, version string) bool {
	if configuration == nil {
		return false
	}
	for _, module := range configuration.Modules {
		if module.ModuleID == moduleID && module.ModuleVersion == version {
			return module.Enabled
		}
	}
	return false
}

func (c *Client) Run(ctx context.Context) error {
	backoff := time.Second
	for {
		delay, err := c.Cycle(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var deliveryErr *TelemetryDeliveryError
			if errors.As(err, &deliveryErr) {
				slog.Warn("telemetry delivery failed; queued snapshots retained while polling continues", "error", deliveryErr.Err)
				backoff = time.Second
			} else {
				timer := time.NewTimer(backoff + time.Duration(rand.Int64N(int64(backoff/4+1))))
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil
				case <-timer.C:
				}
				backoff *= 2
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
				continue
			}
		}
		backoff = time.Second
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func (c *Client) flushReports(ctx context.Context) error {
	for len(c.State.Pending) > 0 {
		count := len(c.State.Pending)
		if count > 100 {
			count = 100
		}
		batch := struct {
			Results []protocol.JobResult `json:"results,omitempty"`
		}{Results: c.State.Pending[:count]}
		err := c.post(ctx, c.State.ServerURL, "/api/agent/reports", c.State.Credential, batch, nil)
		if err != nil {
			return fmt.Errorf("submit queued reports: %w", err)
		}
		c.State.Pending = append([]protocol.JobResult(nil), c.State.Pending[count:]...)
		if err := Save(c.StatePath, c.State); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) flushTelemetry(ctx context.Context) error {
	for len(c.State.Telemetry) > 0 {
		count := len(c.State.Telemetry)
		if count > 5 {
			count = 5
		}
		batch := protocol.TelemetrySnapshotBatch{ProtocolVersion: protocol.CurrentVersion, AgentID: c.State.AgentID, Snapshots: c.State.Telemetry[:count]}
		body, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		for len(body) > protocol.MaxTelemetryRequestBytes && count > 1 {
			count--
			batch.Snapshots = batch.Snapshots[:count]
			body, err = json.Marshal(batch)
			if err != nil {
				return err
			}
		}
		if len(body) > protocol.MaxTelemetryRequestBytes && len(batch.Snapshots[0].DockerContainers) > 0 {
			// Preserve host telemetry if the inventory alone is too large to deliver.
			snapshot := batch.Snapshots[0]
			snapshot.DockerContainers = nil
			snapshot.Errors = append([]protocol.CollectionError{{Capability: "docker_inventory", Message: "inventory omitted because telemetry exceeds the request size limit"}}, snapshot.Errors...)
			if len(snapshot.Errors) > 128 {
				snapshot.Errors = snapshot.Errors[:128]
			}
			batch.Snapshots = []protocol.TelemetrySnapshot{snapshot}
			body, err = json.Marshal(batch)
			if err != nil {
				return err
			}
		}
		if err := c.post(ctx, c.State.ServerURL, "/api/agent/telemetry", c.State.Credential, json.RawMessage(body), nil); err != nil {
			return err
		}
		c.State.Telemetry = append([]protocol.TelemetrySnapshot(nil), c.State.Telemetry[count:]...)
		if err := Save(c.StatePath, c.State); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) collectTelemetry(ctx context.Context) error {
	if c.Collector == nil {
		c.Collector = collector.New()
	}
	if len(c.State.Telemetry) >= MaxQueuedTelemetry {
		return nil
	}
	collectionCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	snapshot := c.Collector.Collect(collectionCtx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	id, err := randomID()
	if err != nil {
		return err
	}
	snapshot.ID, snapshot.AgentID = id, c.State.AgentID
	snapshot.Host.AgentVersion = AgentVersion
	if err := c.State.EnqueueTelemetry(snapshot); err != nil {
		return err
	}
	return Save(c.StatePath, c.State)
}

func (c *Client) post(ctx context.Context, base, path, credential string, body, output any) error {
	if err := validateServerURL(base, c.State.AllowInsecurePrivateHTTP); err != nil {
		return err
	}
	endpoint, err := url.JoinPath(strings.TrimRight(base, "/"), path)
	if err != nil {
		return err
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	response, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &httpStatusError{status: response.StatusCode}
	}
	if output != nil {
		decoder := json.NewDecoder(io.LimitReader(response.Body, 1<<20))
		if err := decoder.Decode(output); err != nil {
			return fmt.Errorf("decode server response: %w", err)
		}
	}
	return nil
}

func validateServerURL(raw string, allowInsecurePrivateHTTP bool) error {
	return serverurl.Validate(raw, allowInsecurePrivateHTTP)
}

func randomID() (string, error) {
	data := make([]byte, 16)
	if _, err := cryptorand.Read(data); err != nil {
		return "", err
	}
	data[6] = data[6]&0x0f | 0x40
	data[8] = data[8]&0x3f | 0x80
	encoded := base64.RawURLEncoding.EncodeToString(data)
	return encoded, nil
}

func (c *Client) telemetryQueueStatus() *protocol.TelemetryQueueStatus {
	status := &protocol.TelemetryQueueStatus{QueuedSnapshots: len(c.State.Telemetry)}
	for _, snapshot := range c.State.Telemetry {
		at := snapshot.ObservedAt
		if status.OldestQueuedAt == nil || at.Before(*status.OldestQueuedAt) {
			status.OldestQueuedAt = &at
		}
		if status.NewestQueuedAt == nil || at.After(*status.NewestQueuedAt) {
			status.NewestQueuedAt = &at
		}
	}
	return status
}
