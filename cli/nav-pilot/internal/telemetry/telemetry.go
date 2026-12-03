package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr/funcr"
	"github.com/navikt/copilot/cli/nav-pilot/internal/artifacts"
	"github.com/navikt/copilot/cli/nav-pilot/internal/local"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
)

var (
	otelDiagnosticsOnce sync.Once
	devTelemetryOptIn   bool
)

// SetDevOptIn captures the process's dev telemetry opt-in at startup.
func SetDevOptIn(optIn bool) { devTelemetryOptIn = optIn }

// configureOTelDiagnostics installs global OTel error handler and logger so
// that export failures are routed through DebugLog (visible only when DEBUG is
// set) and never written directly to stderr. Safe to call multiple times.
func configureOTelDiagnostics() {
	otelDiagnosticsOnce.Do(func() {
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
			DebugLog("otel telemetry error: %v", err)
		}))
		otel.SetLogger(funcr.New(func(prefix, args string) {
			DebugLog("otel %s %s", prefix, args)
		}, funcr.Options{Verbosity: 0}))
	})
}

const defaultTelemetryEndpoint = "https://collector-internet.nav.cloud.nais.io/v1/metrics"

type Recorder interface {
	RecordCommand(command, mode, scope, result, errorType string, duration time.Duration)
	RecordInstallItems(scope, mode string, count int64)
	RecordSyncUpdates(scope, mode string, count int64)
	RecordSyncConflicts(scope, mode string, count int64)
	RecordInstallPresent(scope, collection string, present bool)
	RecordInstalledItems(scope, itemType, status string, count int64)
	RecordStalenessCheck(component, scope, result string)
	RecordUpToDate(component, scope string, upToDate bool)
	RecordVersionSkewDays(component, scope string, days int64)
	RecordConfig(client, clientMajor, sandbox, cpltVersion, configMode, model, reasoningEffort, contextTier, otelLogLevel string, allowAllTools, askUser bool)
	RecordClientAvailable(client string, available bool)
	RecordLaunchError(client, errorType, exitGroup string)
	RecordLocalSession(client, model, backend, level string, dispatches int64, sawTraffic bool)
	RecordLocalGate(outcome string, count int64)
	RecordLocalReadySeconds(model, outcome string, seconds int64)
	RecordDecide(e DecideEvent)
	RecordHookLoopGuard(rule, session string)
	RecordHookRedact(kind string, count int64)
	RecordHookActionCheck(outcome, category string)
	RecordClientUsage(u ClientUsage)
	RecordCopilotSession(s CopilotSession)
	Shutdown(ctx context.Context) error
}

type NoopRecorder struct{}

func (NoopRecorder) RecordCommand(string, string, string, string, string, time.Duration) {}
func (NoopRecorder) RecordLocalSession(string, string, string, string, int64, bool)      {}
func (NoopRecorder) RecordLocalGate(string, int64)                                       {}
func (NoopRecorder) RecordLocalReadySeconds(string, string, int64)                       {}
func (NoopRecorder) RecordInstallItems(string, string, int64)                            {}
func (NoopRecorder) RecordSyncUpdates(string, string, int64)                             {}
func (NoopRecorder) RecordSyncConflicts(string, string, int64)                           {}
func (NoopRecorder) RecordInstallPresent(string, string, bool)                           {}
func (NoopRecorder) RecordInstalledItems(string, string, string, int64)                  {}
func (NoopRecorder) RecordStalenessCheck(string, string, string)                         {}
func (NoopRecorder) RecordUpToDate(string, string, bool)                                 {}
func (NoopRecorder) RecordVersionSkewDays(string, string, int64)                         {}
func (NoopRecorder) RecordConfig(string, string, string, string, string, string, string, string, string, bool, bool) {
}
func (NoopRecorder) RecordClientAvailable(string, bool)       {}
func (NoopRecorder) RecordLaunchError(string, string, string) {}
func (NoopRecorder) RecordDecide(DecideEvent)                 {}
func (NoopRecorder) RecordHookLoopGuard(string, string)       {}
func (NoopRecorder) RecordHookRedact(string, int64)           {}
func (NoopRecorder) RecordHookActionCheck(string, string)     {}
func (NoopRecorder) RecordClientUsage(ClientUsage)            {}
func (NoopRecorder) RecordCopilotSession(CopilotSession)      {}
func (NoopRecorder) Shutdown(context.Context) error           { return nil }

type otelTelemetry struct {
	provider  *sdkmetric.MeterProvider
	spool     *spoolTransport
	spoolSent <-chan struct{} // closed when the earlier runs' spool is done

	commandDurationMS  metric.Int64Histogram
	commandErrorTotal  metric.Int64Counter
	launchErrorTotal   metric.Int64Counter
	installItemsTotal  metric.Int64Counter
	syncUpdatesTotal   metric.Int64Counter
	syncConflictsTotal metric.Int64Counter
	infoGauge          metric.Int64Gauge
	installPresent     metric.Int64Gauge
	installedItems     metric.Int64Gauge
	configInfo         metric.Int64Gauge
	clientAvailable    metric.Int64Gauge
	stalenessCheck     metric.Int64Counter
	upToDate           metric.Int64Gauge
	versionSkewDays    metric.Int64Histogram
	localDispatches    metric.Int64Histogram
	localReadySeconds  metric.Int64Histogram
	decideResultTotal  metric.Int64Counter
	decideLatencyMS    metric.Int64Histogram
	decidePChoice      metric.Float64Histogram
	hookLoopGuardTotal metric.Int64Counter
	hookRedactTotal    metric.Int64Counter
	hookActionCheck    metric.Int64Counter
	localGateTotal     metric.Int64Counter
	genAITokens        metric.Int64Counter
	genAICalls         metric.Int64Counter
	genAIToolCalls     metric.Int64Counter
	session            sessionInstruments

	version          string
	device           string
	executionContext string
	os               string
	arch             string
	rtkInstalled     string
	projectType      string
}

func telemetryEndpoint() (string, error) {
	endpoint := strings.TrimSpace(os.Getenv("NAV_PILOT_TELEMETRY_ENDPOINT"))
	if endpoint == "" {
		endpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	}
	if endpoint == "" {
		endpoint = defaultTelemetryEndpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("invalid OTLP metrics endpoint: expected an HTTP or HTTPS URL with a host")
	}
	// Match the OTLP HTTP exporter's scheme, host and path for spool replays.
	path := strings.TrimSpace(u.Path)
	if path == "" {
		path = "/"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}).String(), nil
}

func InitTelemetry(ctx context.Context, cliVersion string, rtkInstalled string) (Recorder, error) {
	if !TelemetryEnabled() {
		// Turned off: what an earlier run left unsent is not sent either.
		if d := spoolRoot(); d != "" {
			os.RemoveAll(d)
		}
		return NoopRecorder{}, nil
	}
	if !buildAllowsTelemetry(cliVersion, devTelemetryOptIn) {
		return NoopRecorder{}, nil
	}
	endpoint, err := telemetryEndpoint()
	if err != nil {
		return NoopRecorder{}, err
	}
	configureOTelDiagnostics()

	deviceID, err := GetOrCreateDeviceID()
	if err != nil {
		DebugLog("failed to get device ID: %v; continuing without it", err)
		deviceID = "unknown"
	}
	executionContext := detectExecutionContext()
	version := normalizeTelemetryDimension(cliVersion, "dev")
	device := normalizeTelemetryDimension(deviceID, "unknown")
	osName := normalizeTelemetryDimension(runtime.GOOS, "unknown")
	arch := normalizeTelemetryDimension(runtime.GOARCH, "unknown")
	execCtx := normalizeTelemetryDimension(executionContext, "unknown")
	projType := normalizeTelemetryDimension(detectProjectType(), "na")

	dir := spoolDir(cliVersion, endpoint)
	spool := newSpoolTransport(&http.Transport{Proxy: http.ProxyFromEnvironment}, dir)
	client := &http.Client{Transport: spool, Timeout: 10 * time.Second, CheckRedirect: noTelemetryRedirect}
	// What the child of an earlier run did not send. Sent before any export
	// of this run's own (spoolTransport.ready).
	// Exit ends it, and Shutdown waits for that, so a file it claimed is
	// given back for the child instead of left claimed by a dead process.
	spoolSent := make(chan struct{})
	spool.ready = spoolSent
	go func() {
		defer close(spoolSent)
		if dir != "" {
			ctx, cancel := context.WithTimeout(spool.exiting, spoolSendTimeout)
			defer cancel()
			sendSpoolLocked(ctx, dir, endpoint, &http.Client{Transport: spool.next, Timeout: 10 * time.Second})
		}
	}()

	opts := []otlpmetrichttp.Option{
		otlpmetrichttp.WithTemporalitySelector(temporalityFor),
		otlpmetrichttp.WithHTTPClient(client),
		otlpmetrichttp.WithEndpointURL(endpoint),
	}

	exporter, err := otlpmetrichttp.New(ctx, opts...)
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create OTLP metrics exporter: %w", err)
	}

	res, err := resource.New(ctx, resource.WithAttributes(
		attribute.String("service.name", "nav-pilot"),
		attribute.String("service.version", version),
		attribute.String("os", osName),
		attribute.String("arch", arch),
		attribute.String("device_id", device),
		attribute.String("execution_context", execCtx),
	))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create telemetry resource: %w", err)
	}

	reader := sdkmetric.NewPeriodicReader(&newOnlyExporter{Exporter: exporter},
		sdkmetric.WithInterval(10*time.Second),
		sdkmetric.WithTimeout(2*time.Second),
	)
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(reader),
		sdkmetric.WithResource(res),
	)

	meter := provider.Meter("github.com/navikt/copilot/cli/nav-pilot")
	commandDurationMS, err := meter.Int64Histogram("nav_pilot_command_duration_ms")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create command duration histogram: %w", err)
	}
	commandErrorTotal, err := meter.Int64Counter("nav_pilot_command_error_total")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create command error counter: %w", err)
	}
	launchErrorTotal, err := meter.Int64Counter("nav_pilot_launch_error_total",
		metric.WithDescription("Counts client launch failures by client and error type."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create launch error counter: %w", err)
	}
	installItemsTotal, err := meter.Int64Counter("nav_pilot_install_items_total")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create install items counter: %w", err)
	}
	syncUpdatesTotal, err := meter.Int64Counter("nav_pilot_sync_updates_total")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create sync updates counter: %w", err)
	}
	syncConflictsTotal, err := meter.Int64Counter("nav_pilot_sync_conflicts_total")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create sync conflicts counter: %w", err)
	}
	infoGauge, err := meter.Int64Gauge("nav_pilot_info")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create info gauge: %w", err)
	}
	installPresent, err := meter.Int64Gauge("nav_pilot_install_present")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create install present gauge: %w", err)
	}
	installedItems, err := meter.Int64Gauge("nav_pilot_installed_items")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create installed items gauge: %w", err)
	}
	configInfo, err := meter.Int64Gauge("nav_pilot_config_info")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create config info gauge: %w", err)
	}
	clientAvailable, err := meter.Int64Gauge("nav_pilot_client_available")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create client available gauge: %w", err)
	}
	stalenessCheck, err := meter.Int64Counter("nav_pilot_staleness_check_total")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create staleness check counter: %w", err)
	}
	upToDate, err := meter.Int64Gauge("nav_pilot_up_to_date")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create up to date gauge: %w", err)
	}
	versionSkewDays, err := meter.Int64Histogram("nav_pilot_version_skew_days")
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create version skew days histogram: %w", err)
	}

	localDispatches, err := meter.Int64Histogram("nav_pilot_local_dispatches",
		metric.WithDescription("Tasks a session handed to the local worker. Zero is a result: it means the orchestrator had a worker and chose not to use it."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create local dispatches histogram: %w", err)
	}
	localReadySeconds, err := meter.Int64Histogram("nav_pilot_local_ready_seconds",
		metric.WithDescription("Seconds a start took, split by outcome: ready, failed or interrupted."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create local ready histogram: %w", err)
	}
	decideResultTotal, err := meter.Int64Counter("nav_pilot_decide_result_total",
		metric.WithDescription("alpha decide calls by outcome. Attributes are enums and the manifest model id; never the question, options or evidence."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create decide result counter: %w", err)
	}
	decideLatencyMS, err := meter.Int64Histogram("nav_pilot_decide_latency_ms",
		metric.WithDescription("Milliseconds an answered alpha decide call took, lock wait included."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create decide latency histogram: %w", err)
	}
	decidePChoice, err := meter.Float64Histogram("nav_pilot_decide_p_choice",
		metric.WithDescription("Probability the model gave the option it chose."),
		metric.WithExplicitBucketBoundaries(decidePBuckets...))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create decide p histogram: %w", err)
	}
	hookLoopGuardTotal, err := meter.Int64Counter("nav_pilot_hook_loop_guard_total",
		metric.WithDescription("Loop guard trips by rule, in local sessions (the guard proxy) and cloud sessions (the postToolUse hook)."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create hook loop guard counter: %w", err)
	}
	hookRedactTotal, err := meter.Int64Counter("nav_pilot_hook_redact_total",
		metric.WithDescription("Redactions the postToolUse hook made, by kind. Counts only."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create hook redact counter: %w", err)
	}
	hookActionCheck, err := meter.Int64Counter("nav_pilot_hook_action_check_total",
		metric.WithDescription("Action checks the preToolUse hook ran on a risky shell command, by outcome and command category. Never the command."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create hook action check counter: %w", err)
	}

	localGateTotal, err := meter.Int64Counter("nav_pilot_local_gate_total",
		metric.WithDescription("Dispatch gate decisions at local_dispatch = balanced or aggressive, by outcome: deny_files, deny_sites, deny_scripted, deny_interpreter, deny_create, deny_tmp, dispatched_after_deny, verify_nudge, create_retry, create_retry_passed, create_retry_failed, pinned_deny."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create local gate counter: %w", err)
	}
	genAITokens, err := meter.Int64Counter("nav_pilot_genai_session_tokens_total",
		metric.WithDescription("Tokens a client session used, read from the client's own session store when it ends, by model and token type."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create genai token counter: %w", err)
	}
	genAICalls, err := meter.Int64Counter("nav_pilot_genai_session_calls_total",
		metric.WithDescription("Model calls (assistant messages) in a client session, by model."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create genai calls counter: %w", err)
	}
	genAIToolCalls, err := meter.Int64Counter("nav_pilot_genai_session_tool_calls_total",
		metric.WithDescription("Tool calls in a client session, by tool name."))
	if err != nil {
		return NoopRecorder{}, fmt.Errorf("create genai tool calls counter: %w", err)
	}
	session, err := newSessionInstruments(meter)
	if err != nil {
		return NoopRecorder{}, err
	}

	tel := &otelTelemetry{
		provider:           provider,
		spool:              spool,
		spoolSent:          spoolSent,
		localGateTotal:     localGateTotal,
		session:            session,
		genAITokens:        genAITokens,
		genAICalls:         genAICalls,
		genAIToolCalls:     genAIToolCalls,
		commandDurationMS:  commandDurationMS,
		commandErrorTotal:  commandErrorTotal,
		launchErrorTotal:   launchErrorTotal,
		installItemsTotal:  installItemsTotal,
		syncUpdatesTotal:   syncUpdatesTotal,
		syncConflictsTotal: syncConflictsTotal,
		infoGauge:          infoGauge,
		installPresent:     installPresent,
		installedItems:     installedItems,
		configInfo:         configInfo,
		clientAvailable:    clientAvailable,
		stalenessCheck:     stalenessCheck,
		upToDate:           upToDate,
		versionSkewDays:    versionSkewDays,
		localDispatches:    localDispatches,
		localReadySeconds:  localReadySeconds,
		decideResultTotal:  decideResultTotal,
		decideLatencyMS:    decideLatencyMS,
		decidePChoice:      decidePChoice,
		hookLoopGuardTotal: hookLoopGuardTotal,
		hookRedactTotal:    hookRedactTotal,
		hookActionCheck:    hookActionCheck,
		version:            version,
		device:             device,
		executionContext:   execCtx,
		os:                 osName,
		arch:               arch,
		rtkInstalled:       rtkInstalled,
		projectType:        projType,
	}
	tel.recordInfo()

	return tel, nil
}

// TelemetryEnabled reports whether the user has left telemetry enabled.
//
// DO_NOT_TRACK first, because it is the answer a developer has already given.
// It is the console convention (consoledonottrack.com), it is set once for every
// tool on the machine rather than per tool, and a person who has set it should not
// have to discover that each new CLI invented its own variable.
//
// "0" and "false" both count as not set. The convention says any value but "0",
// but a variable explicitly set to "false" means the opposite of opting out, and
// honouring it literally would silence telemetry for someone who wrote down that
// they did not want it silenced.
//
// nav-pilot's own variable still works, for turning this off without touching a
// machine-wide setting.
func TelemetryEnabled() bool {
	if dnt := strings.ToLower(strings.TrimSpace(os.Getenv("DO_NOT_TRACK"))); dnt != "" && dnt != "0" && dnt != "false" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NAV_PILOT_TELEMETRY_ENABLED"))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// BuildTelemetryEnabled applies both the user's preference and the build and benchmark gates.
func BuildTelemetryEnabled(version string) bool {
	return TelemetryEnabled() && buildAllowsTelemetry(version, devTelemetryOptIn)
}

func buildAllowsTelemetry(version string, devOptIn bool) bool {
	return !local.BenchmarkRun() && (artifacts.VersionParseable(version) || devOptIn)
}

func detectExecutionContext() string {
	if override := normalizeExecutionContextOverride(os.Getenv("NAV_PILOT_EXECUTION_CONTEXT")); override != "" {
		return override
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("GITHUB_ACTIONS")), "true") {
		return "ci_github_actions"
	}
	if isGenericCI() {
		return "ci_other"
	}
	return "organic"
}

func normalizeExecutionContextOverride(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "organic", "ci_github_actions", "ci_other", "unknown":
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return ""
	}
}

func isGenericCI() bool {
	if envTruthy("CI") {
		return true
	}
	for _, key := range []string{"GITLAB_CI", "JENKINS_URL", "BUILDKITE", "CIRCLECI", "TF_BUILD", "BUILD_ID"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func envTruthy(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (t *otelTelemetry) recordInfo() {
	t.infoGauge.Record(context.Background(), 1, metric.WithAttributes(
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
		attribute.String("os", t.os),
		attribute.String("arch", t.arch),
		attribute.String("rtk_installed", t.rtkInstalled),
		attribute.String("project_type", t.projectType),
	))
}

// RecordConfig emits the resolved per-launch configuration preferences as a
// gauge so we can see which clients, modes and models users actually run with.
// All labels are bounded enums (validated upstream), a clamped model id, or
// booleans, so cardinality stays low and no PII is recorded.
//
// clientMajor is the launched client's major version, so far only for opencode,
// to count launches still on opencode 1 before its end of support (#1907):
// "1", "2", "unknown" for any other value, "unset" when not probed.
//
// sandbox is "cplt" or "none", and cpltVersion the raw cplt release
// (2026.11.24-112325-0b16284) when known. Only the date part is sent.
func (t *otelTelemetry) RecordConfig(client, clientMajor, sandbox, cpltVersion, configMode, model, reasoningEffort, contextTier, otelLogLevel string, allowAllTools, askUser bool) {
	t.configInfo.Record(context.Background(), 1, metric.WithAttributes(
		attribute.String("client", orUnset(client)),
		attribute.String("client_major", clientMajorLabel(clientMajor)),
		attribute.String("sandbox", sandboxLabel(sandbox)),
		attribute.String("cplt_version", cpltVersionLabel(sandbox, cpltVersion)),
		attribute.String("config_mode", orUnset(configMode)),
		attribute.String("model", orUnset(model)),
		attribute.String("reasoning_effort", orUnset(reasoningEffort)),
		attribute.String("context_tier", orUnset(contextTier)),
		attribute.String("otel_log_level", orUnset(otelLogLevel)),
		attribute.String("allow_all_tools", strconv.FormatBool(allowAllTools)),
		attribute.String("ask_user", strconv.FormatBool(askUser)),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// RecordLocalSession emits how many tasks a session handed to the local worker.
//
// Zero is the interesting value, not a missing one: it means the orchestrator had
// a worker available and decided against using it, which is the ratio that decides
// whether the feature saves anything. Measured because it cannot be measured any
// other way: the saving turned out to depend on the codebase, 2.5x cheaper on one
// and 1.8x dearer on another, so no amount of benchmarking here answers it for
// someone else's repository.
//
// The model id is sent whole rather than collapsed to "custom" as the config gauge
// does. During the alpha we would rather know which local model a developer is on
// than protect a cardinality budget of at most a handful of manifest entries.
// backend is mlx or endpoint; an endpoint's model id is typed by the developer,
// so the caller passes "custom" for it (local.TelemetryModel).
func (t *otelTelemetry) RecordLocalSession(client, model, backend, level string, dispatches int64, sawTraffic bool) {
	t.localDispatches.Record(context.Background(), dispatches, metric.WithAttributes(
		attribute.String("client", orUnset(client)),
		// local_dispatch, so the dispatch rate can be read per level.
		attribute.String("dispatch_level", oneOf(level, "off", "conservative", "balanced", "aggressive")),
		// Whether the client sent this guard anything at all. Zero dispatches
		// with traffic is the orchestrator declining; zero without is wiring
		// that never reached it. Reported as an attribute rather than a second
		// metric so a single query can separate them.
		attribute.Bool("saw_traffic", sawTraffic),
		attribute.String("model", orUnset(model)),
		attribute.String("backend", oneOf(backend, "mlx", "endpoint")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
	))
}

// RecordLocalReadySeconds emits how long a start took, and how it ended.
//
// outcome is what makes the histogram readable. Recorded only on success, this
// instrument cannot see the starts that hung: the slow tail is exactly what
// goes missing, and a p95 read off it is a p95 of the starts that worked. The
// documentation quoted minutes from one machine on that basis; the fleet says
// under a minute, and that correction is only worth as much as the sample it
// came from.
func (t *otelTelemetry) RecordLocalReadySeconds(model, outcome string, seconds int64) {
	t.localReadySeconds.Record(context.Background(), seconds, metric.WithAttributes(
		attribute.String("model", orUnset(model)),
		attribute.String("outcome", orUnset(outcome)),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
	))
}

// RecordClientAvailable emits whether a coding-agent client is on PATH.
func (t *otelTelemetry) RecordClientAvailable(client string, available bool) {
	v := int64(0)
	if available {
		v = 1
	}
	t.clientAvailable.Record(context.Background(), v, metric.WithAttributes(
		attribute.String("client", client),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordCommand(command, mode, scope, result, errorType string, duration time.Duration) {
	attrs := []attribute.KeyValue{
		attribute.String("command", normalizeTelemetryDimension(command, "unknown")),
		attribute.String("mode", normalizeTelemetryDimension(mode, "non_interactive")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("result", normalizeTelemetryDimension(result, "error")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	}

	t.commandDurationMS.Record(context.Background(), maxInt64(0, duration.Milliseconds()), metric.WithAttributes(attrs...))

	if result == "error" {
		t.commandErrorTotal.Add(context.Background(), 1, metric.WithAttributes(
			attribute.String("command", normalizeTelemetryDimension(command, "unknown")),
			attribute.String("mode", normalizeTelemetryDimension(mode, "non_interactive")),
			attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
			attribute.String("error_type", normalizeTelemetryDimension(errorType, "unknown")),
			attribute.String("version", t.version),
			attribute.String("device_id", t.device),
			attribute.String("execution_context", t.executionContext),
		))
	}
}

func (t *otelTelemetry) RecordInstallItems(scope, mode string, count int64) {
	if count <= 0 {
		return
	}
	t.installItemsTotal.Add(context.Background(), count, metric.WithAttributes(
		attribute.String("command", "install"),
		attribute.String("mode", normalizeTelemetryDimension(mode, "non_interactive")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordSyncUpdates(scope, mode string, count int64) {
	if count <= 0 {
		return
	}
	t.syncUpdatesTotal.Add(context.Background(), count, metric.WithAttributes(
		attribute.String("command", "sync"),
		attribute.String("mode", normalizeTelemetryDimension(mode, "non_interactive")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordSyncConflicts(scope, mode string, count int64) {
	if count <= 0 {
		return
	}
	t.syncConflictsTotal.Add(context.Background(), count, metric.WithAttributes(
		attribute.String("command", "sync"),
		attribute.String("mode", normalizeTelemetryDimension(mode, "non_interactive")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordInstallPresent(scope, collection string, present bool) {
	value := int64(0)
	if present {
		value = 1
	}
	t.installPresent.Record(context.Background(), value, metric.WithAttributes(
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("collection", normalizeTelemetryDimension(collection, "other")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordInstalledItems(scope, itemType, status string, count int64) {
	if count < 0 {
		return
	}
	t.installedItems.Record(context.Background(), count, metric.WithAttributes(
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("type", normalizeTelemetryDimension(itemType, "unknown")),
		attribute.String("status", normalizeTelemetryDimension(status, "active")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordStalenessCheck(component, scope, result string) {
	t.stalenessCheck.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("component", normalizeTelemetryDimension(component, "unknown")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("result", normalizeTelemetryDimension(result, "error")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordUpToDate(component, scope string, upToDate bool) {
	value := int64(0)
	if upToDate {
		value = 1
	}
	t.upToDate.Record(context.Background(), value, metric.WithAttributes(
		attribute.String("component", normalizeTelemetryDimension(component, "unknown")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func (t *otelTelemetry) RecordVersionSkewDays(component, scope string, days int64) {
	if days < 0 {
		days = 0
	}
	t.versionSkewDays.Record(context.Background(), days, metric.WithAttributes(
		attribute.String("component", normalizeTelemetryDimension(component, "unknown")),
		attribute.String("scope", normalizeTelemetryDimension(scope, "unknown")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// Shutdown writes the last export to the spool; it does not touch the
// network, and ends an export in flight.
func (t *otelTelemetry) Shutdown(ctx context.Context) error {
	if t.spool != nil {
		t.spool.exit()
	}
	err := t.provider.Shutdown(ctx)
	if t.spoolSent != nil {
		select { // cancelled by exit, so this is quick
		case <-t.spoolSent:
		case <-ctx.Done():
		}
	}
	return err
}

// Spooled reports whether Shutdown left an export in the spool to send.
func (t *otelTelemetry) Spooled() bool {
	return t.spool != nil && t.spool.wrote.Load()
}

// ForceFlush exports what is recorded so far. A launch calls it as the
// session starts, so the export when it ends has a connection already open.
func (t *otelTelemetry) ForceFlush(ctx context.Context) error {
	return t.provider.ForceFlush(ctx)
}

// RecordLaunchError records a client launch failure with a normalized error type.
// client: "copilot", "opencode", "pi"
// errorType: "client_not_found", "client_unsupported", "cplt_too_old", "launch_failed", "unknown"
// exitGroup: how the client ended, see provider.exitGroup; "na" when it never ran
func (t *otelTelemetry) RecordLaunchError(client, errorType, exitGroup string) {
	t.launchErrorTotal.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("client", normalizeTelemetryDimension(client, "unknown")),
		attribute.String("error_type", normalizeTelemetryDimension(errorType, "unknown")),
		attribute.String("exit_group", normalizeTelemetryDimension(exitGroup, "na")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// DecideEvent is one `alpha decide` call as raw facts. The recorder turns them
// into bounded attributes; nothing of the question, the options or the evidence
// is in here, only their sizes. Model must already be a manifest model id,
// "custom" or empty: the caller sanitises it against the manifest.
type DecideEvent struct {
	Result        string // decided, below_threshold, no_server, timeout, error
	Model         string
	Backend       string // mlx or endpoint (local_endpoint)
	Evidence      bool
	EvidenceBytes int
	Options       int
	ThresholdUsed bool
	Caller        string // tty, hook, script
	Answered      bool   // the model gave probabilities: MS and PChoice are set
	MS            int64
	PChoice       float64
}

var decidePBuckets = []float64{0.5, 0.6, 0.7, 0.8, 0.9, 0.95, 0.99}

// sandboxLabel bounds RecordConfig's sandbox to cplt, none or unset.
func sandboxLabel(v string) string {
	if v == "" {
		return "unset"
	}
	return oneOf(v, "cplt", "none")
}

var cpltDate = regexp.MustCompile(`^(\d{4}\.\d{2}\.\d{2})-\d{6}-[0-9a-f]{7,40}$`)

// cpltVersionLabel is the cplt release date (YYYY.MM.DD), "unknown" when the
// launch goes through cplt but its version is not known, and "none" otherwise.
// The build time and hash are dropped to keep cardinality low.
func cpltVersionLabel(sandbox, v string) string {
	if sandbox != "cplt" {
		return "none"
	}
	if m := cpltDate.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	return "unknown"
}

// clientMajorLabel bounds RecordConfig's client_major to unset, 1, 2 or unknown.
func clientMajorLabel(v string) string {
	if v == "" {
		return "unset"
	}
	return oneOf(v, "1", "2")
}

// oneOf returns v if it is one of allowed, otherwise "unknown". Every attribute
// the decide and hook instruments carry, except the model, goes through it or
// a bucket function, so no caller can put free text on a series by mistake.
func oneOf(v string, allowed ...string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return "unknown"
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func optionsBucket(n int) string {
	switch {
	case n <= 2:
		return "2"
	case n <= 4:
		return "3-4"
	case n <= 11:
		return "5-11"
	default:
		return "12+"
	}
}

func evidenceSizeBucket(has bool, n int) string {
	switch {
	case !has:
		return "none"
	case n < 1<<10:
		return "<1k"
	case n < 8<<10:
		return "1-8k"
	case n <= 32<<10:
		return "8-32k"
	default:
		return "32k+"
	}
}

// RecordDecide emits the outcome of one decide call, and for an answered call
// its latency and the probability of the chosen option.
func (t *otelTelemetry) RecordDecide(e DecideEvent) {
	ctx := context.Background()
	model := orUnset(e.Model)
	t.decideResultTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("result", oneOf(e.Result, "decided", "below_threshold", "no_server", "timeout", "error")),
		attribute.String("model", model),
		attribute.String("backend", oneOf(e.Backend, "mlx", "endpoint")),
		attribute.String("evidence", yesNo(e.Evidence)),
		attribute.String("options", optionsBucket(e.Options)),
		attribute.String("threshold_used", yesNo(e.ThresholdUsed)),
		attribute.String("caller", oneOf(e.Caller, "tty", "hook", "script")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
	if !e.Answered {
		return
	}
	t.decideLatencyMS.Record(ctx, maxInt64(0, e.MS), metric.WithAttributes(
		attribute.String("model", model),
		attribute.String("evidence_size", evidenceSizeBucket(e.Evidence, e.EvidenceBytes)),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
	t.decidePChoice.Record(ctx, e.PChoice, metric.WithAttributes(
		attribute.String("model", model),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// RecordHookLoopGuard counts one loop guard trip. session is local (the guard
// proxy in front of the local model) or cloud (the postToolUse hook).
func (t *otelTelemetry) RecordHookLoopGuard(rule, session string) {
	t.hookLoopGuardTotal.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("rule", oneOf(rule, "same_result", "cycle", "backstop")),
		attribute.String("session", oneOf(session, "local", "cloud")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// RecordLocalGate counts the dispatch gate's decisions of one outcome in a
// session, recorded at exit like nav_pilot_local_dispatches.
func (t *otelTelemetry) RecordLocalGate(outcome string, count int64) {
	if count <= 0 || t.localGateTotal == nil {
		return
	}
	t.localGateTotal.Add(context.Background(), count, metric.WithAttributes(
		attribute.String("outcome", oneOf(outcome, "deny_files", "deny_sites", "deny_scripted", "deny_interpreter", "deny_create", "deny_tmp", "dispatched_after_deny", "verify_nudge", "create_retry", "create_retry_passed", "create_retry_failed", "pinned_deny")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// RecordHookRedact counts redactions of one kind: secret, fnr or
// injection_note.
func (t *otelTelemetry) RecordHookRedact(kind string, count int64) {
	if count <= 0 {
		return
	}
	t.hookRedactTotal.Add(context.Background(), count, metric.WithAttributes(
		attribute.String("kind", oneOf(kind, "secret", "fnr", "injection_note")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

// RecordHookActionCheck counts one action check: flagged (the model found the
// command risky), passed, or skipped (timeout, no_server, error), with the
// classifier's category of the command.
func (t *otelTelemetry) RecordHookActionCheck(outcome, category string) {
	if t.hookActionCheck == nil {
		return
	}
	t.hookActionCheck.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("outcome", oneOf(outcome, "flagged", "passed", "skipped_timeout", "skipped_no_server", "skipped_error")),
		attribute.String("category", oneOf(category, "kubectl", "nais", "gcloud", "helm", "terraform", "rm", "git", "disk", "sql")),
		attribute.String("version", t.version),
		attribute.String("device_id", t.device),
		attribute.String("execution_context", t.executionContext),
	))
}

func normalizeTelemetryDimension(v, fallback string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return fallback
	}
	switch v {
	// alpha, update and auto_sync were missing and have no dot or hyphen to hit
	// the escape hatch below, so all three reported as command="unknown" and
	// were indistinguishable from each other on every panel. Alpha adoption was
	// invisible while we were running an alpha.
	case "install", "sync", "rollback", "upgrade", "list", "startup", "launch", "doctor",
		"alpha", "update", "auto_sync",
		// alpha split per subcommand (alphaCommand in internal/cli), so decide
		// and each local command are their own series instead of one "alpha".
		"alpha decide", "alpha decide eval",
		"alpha local init", "alpha local start", "alpha local stop", "alpha local restart", "alpha local status", "alpha local models", "alpha local use",
		"alpha local on", "alpha local off", "alpha local ask", "alpha local purge", "alpha local doctor", "alpha local setup",
		"init", "export", "uninstall", "config", "validate", "env", "feedback", "models", "ignore", "add", "budget",
		// A dry-run sync builds mode as "<mode>_dry_run"; unlisted, both spellings
		// fell back to "non_interactive", so the dry-run distinction the code
		// deliberately makes was discarded and an interactive dry run was
		// recorded as non-interactive.
		"interactive", "non_interactive", "interactive_dry_run", "non_interactive_dry_run",
		"repo", "user", "auto", "none", "unknown",
		"go", "node", "jvm", "python", "na",
		"success", "error", "updates_available", "dev",
		"all", "other",
		"fullstack", "kotlin-backend", "frontend", "nextjs-frontend", "platform",
		"agent", "skill", "instruction", "prompt",
		"active", "ignored", "conflict",
		"collection", "cli",
		"up_to_date", "stale", "lookup_failed", "cooldown", "no_install", "corrupted",
		"organic", "ci_github_actions", "ci_other",
		"darwin", "linux", "windows",
		"amd64", "arm64", "arm", "386",
		"copilot", "opencode", "pi",
		"client_not_found", "client_unsupported", "cplt_too_old", "client_exit", "launch_failed", "network_error", "auth_error", "sync_failed", "panic",
		"exit_1", "exit_2", "exit_126", "exit_127", "exit_other", "signal", "start_failed", "routine",
		"yes", "no", "aborted", "brew_failed", "brew_missing", "init_failed", "already_installed":
		return v
	default:
		if strings.Count(v, ".") >= 1 || strings.Count(v, "-") >= 1 {
			return v
		}
		return fallback
	}
}

func orUnset(v string) string {
	if strings.TrimSpace(v) == "" {
		return "unset"
	}
	return v
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func detectProjectType() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "na"
	}

	dir := cwd
	for i := 0; i < 4; i++ {
		if exists(filepath.Join(dir, "go.mod")) {
			return "go"
		}
		if exists(filepath.Join(dir, "package.json")) {
			return "node"
		}
		if exists(filepath.Join(dir, "pom.xml")) || exists(filepath.Join(dir, "build.gradle")) || exists(filepath.Join(dir, "build.gradle.kts")) {
			return "jvm"
		}
		if exists(filepath.Join(dir, "requirements.txt")) || exists(filepath.Join(dir, "pyproject.toml")) {
			return "python"
		}
		if exists(filepath.Join(dir, ".git")) {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "na"
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// temporalityFor is the export shape per instrument kind, named rather than
// inline so a test can pin it. It is the one property that differs between the
// local instruments that reach Mimir and the one that does not, so a change here
// should be deliberate and visible in a diff.
func temporalityFor(sdkmetric.InstrumentKind) metricdata.Temporality {
	// Cumulative for everything, including counters.
	//
	// Delta was the reasonable default for a CLI: each invocation reports what
	// it did and there is no series to reset. In practice every delta counter
	// nav-pilot has ever emitted was lost, while cumulative histograms from the
	// same processes arrived every time. That is the evidence, and it is the
	// whole of it.
	//
	// An earlier version of this comment also blamed delta for those counters
	// carrying no device_id. Wrong, and worth recording because it sent the
	// next reader down the wrong path: device_id is attached per instrument, by
	// hand, and seventeen metrics simply never had it typed in — including
	// nav_pilot_command_duration_ms, a histogram recorded from the same call
	// that arrived perfectly well without it.
	//
	// A process that lives seconds has no reset problem for delta to solve, and
	// a Prometheus-lineage backend ingests cumulative natively without a
	// conversion step. So the temporality that was buying nothing was costing
	// every counter we have.
	return metricdata.CumulativeTemporality
}

// newOnlyExporter sends each counter and histogram point as what it gained
// since the last export that went through, and leaves out the ones that did
// not change.
//
// The points stay marked cumulative (temporalityFor), because that is what
// reaches Mimir, but the backend cannot count them as cumulative: the series
// carry no per-process label, so every process on a device writes into the
// same series, each starting from its own 1, and increase() reads that as
// flat and returns 0. The dashboards therefore sum_over_time the samples, and
// that is only right if each sample is new counts. Without this, a launch
// re-exported everything it recorded at startup every 10 s, and a five-minute
// session counted its sync about 30 times (#1246).
//
// An export that fails is not remembered, so the next one carries its counts.
// One sent but not answered does not fail: spoolTransport sends it again
// unchanged, so a copy the collector took is not counted twice.
// Gauges pass as they are. An export with nothing left is not sent.
type newOnlyExporter struct {
	sdkmetric.Exporter
	mu   sync.Mutex
	sent map[streamKey]any // last cumulative value that went through
}

type streamKey struct {
	name  string
	attrs attribute.Distinct
}

func (e *newOnlyExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sent == nil {
		e.sent = map[streamKey]any{}
	}
	next := map[streamKey]any{}
	out := *rm
	out.ScopeMetrics = nil
	for _, sm := range rm.ScopeMetrics {
		ms := sm.Metrics
		sm.Metrics = nil
		for _, m := range ms {
			keep := true
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				m.Data, keep = sumGained(e.sent, next, m.Name, d)
			case metricdata.Sum[float64]:
				m.Data, keep = sumGained(e.sent, next, m.Name, d)
			case metricdata.Histogram[int64]:
				m.Data, keep = histogramGained(e.sent, next, m.Name, d)
			case metricdata.Histogram[float64]:
				m.Data, keep = histogramGained(e.sent, next, m.Name, d)
			}
			if keep {
				sm.Metrics = append(sm.Metrics, m)
			}
		}
		if len(sm.Metrics) > 0 {
			out.ScopeMetrics = append(out.ScopeMetrics, sm)
		}
	}
	if len(out.ScopeMetrics) == 0 {
		return nil // nothing new to say
	}
	if err := e.Exporter.Export(ctx, &out); err != nil {
		return err
	}
	for k, v := range next {
		e.sent[k] = v
	}
	return nil
}

func sumGained[N int64 | float64](sent, next map[streamKey]any, name string, d metricdata.Sum[N]) (metricdata.Sum[N], bool) {
	var pts []metricdata.DataPoint[N]
	for _, p := range d.DataPoints {
		k := streamKey{name, p.Attributes.Equivalent()}
		prev, _ := sent[k].(N)
		if p.Value == prev {
			continue
		}
		next[k] = p.Value
		p.Value -= prev
		pts = append(pts, p)
	}
	d.DataPoints = pts
	return d, len(pts) > 0
}

func histogramGained[N int64 | float64](sent, next map[streamKey]any, name string, d metricdata.Histogram[N]) (metricdata.Histogram[N], bool) {
	var pts []metricdata.HistogramDataPoint[N]
	for _, p := range d.DataPoints {
		k := streamKey{name, p.Attributes.Equivalent()}
		prev, seen := sent[k].(metricdata.HistogramDataPoint[N])
		if seen && p.Count == prev.Count {
			continue
		}
		// The SDK reuses its slices between collections: keep a copy.
		kept := p
		kept.BucketCounts = slices.Clone(p.BucketCounts)
		next[k] = kept
		if seen && len(prev.BucketCounts) == len(p.BucketCounts) {
			p.Count -= prev.Count
			p.Sum -= prev.Sum
			p.BucketCounts = slices.Clone(p.BucketCounts)
			for i := range p.BucketCounts {
				p.BucketCounts[i] -= prev.BucketCounts[i]
			}
		}
		pts = append(pts, p)
	}
	d.DataPoints = pts
	return d, len(pts) > 0
}
