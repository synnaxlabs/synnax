// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package driver runs the embedded C++ Driver as a subprocess of the Core. It starts
// the Driver, pipes its logs into the Core, and stops it when the Core shuts down.
package driver

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/driver/internal/log"
	"github.com/synnaxlabs/synnax/pkg/driver/internal/restart"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// trustAnchorFilename is the file in the Driver's working directory that holds the
// certificates it verifies the Core against.
const trustAnchorFilename = "trust-anchors.pem"

// grpcRootsEnv is the gRPC environment variable that replaces the system trust store
// with a PEM file.
const grpcRootsEnv = "GRPC_DEFAULT_SSL_ROOTS_FILE_PATH"

// connectionEnv lists the Driver environment variables for settings that the Core gives
// the embedded Driver. The Driver reads its environment after its config file, so a
// variable meant for a standalone Driver would replace the Core's value.
var connectionEnv = []string{
	"SYNNAX_DRIVER_HOST",
	"SYNNAX_DRIVER_PORT",
	"SYNNAX_DRIVER_USERNAME",
	"SYNNAX_DRIVER_PASSWORD",
	"SYNNAX_DRIVER_API_KEY",
	"SYNNAX_DRIVER_INSECURE",
	"SYNNAX_DRIVER_SECURE",
	"SYNNAX_DRIVER_CA_CERT",
}

// stateFilename is the file in the kept state directory that holds the Driver's
// persisted state. Without it, the Driver uses a machine-wide directory that the Core's
// user may not be able to write and that other Drivers on the host share.
const stateFilename = "state.json"

const configFilename = "config.json"

// keptStateDirname is the directory in KeyDirname that holds the Driver's persisted
// state, and the files of its integrations, between starts. The Driver saves each API
// key that it rotates in its state file there.
const keptStateDirname = "embedded-driver"

// legacyKeyFilename is the file in KeyDirname that held the API key before the Driver
// kept it in its persisted state.
const legacyKeyFilename = "embedded-driver-key"

// connParamsEntry is the entry of the persisted state that holds the Driver's
// connection and API key, as a JSON string.
const connParamsEntry = "conn_params"

const apiKeyName = "Embedded Driver"

// Config is the configuration for opening an embedded Driver.
type Config struct {
	// Insecure sets whether not to use TLS for communication. If insecure is set to
	// true, TrustAnchorsPEM is ignored.
	//
	// [REQUIRED]
	Insecure *bool `json:"insecure"`
	// Enabled is used to enable or disable the embedded Driver.
	//
	// [OPTIONAL] - Defaults to true.
	Enabled *bool `json:"enabled"`
	// Debug sets whether to enable debug logging.
	//
	// [OPTIONAL] - Defaults to false.
	Debug *bool `json:"debug"`
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Keys creates and checks the API key the Driver logs in with as its rack.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	Keys *apikey.Service `json:"-"`
	// DB is the database that Keys stores the API key in.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	DB *gorp.DB `json:"-"`
	// License is the license of the Core. An unlicensed Core refuses the Driver's rack,
	// so Open then waits only until the Driver prints its first log line. When a
	// license activates, the Driver restarts to register at once.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	License *license.Service `json:"-"`
	// TrustAnchorsPEM holds the PEM certificates the Driver verifies the Core against.
	// Not required if the Core serves a certificate the system trust store already
	// recognizes. When set, they replace the system trust store for the Driver.
	//
	// [OPTIONAL]
	TrustAnchorsPEM []byte `json:"trust_anchors_pem"`
	// Address is the reachable address of the Core for the Driver to connect to. Its
	// port is required.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	Address net.Address `json:"address"`
	// ParentDirname is the parent directory in which the Driver will create a 'driver'
	// directory to extract and execute the Driver binary and extract configuration
	// files into.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	ParentDirname string `json:"parent_dirname"`
	// FS is the filesystem containing the Driver binary. The binary is read from this
	// filesystem at the OS-specific name (driver / driver.exe), extracted to disk under
	// BinaryDirname, and executed. When FS holds no binary, Open returns a no-op
	// Driver.
	//
	// [OPTIONAL] - Defaults to the files that the build embeds.
	FS fs.FS `json:"-"`
	// BinaryDirname is the directory that keeps extracted Driver binaries between
	// starts. Several Cores on one host may share it.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	BinaryDirname string `json:"-"`
	// BinaryFS is the file system that holds BinaryDirname.
	//
	// [OPTIONAL] - Defaults to xfs.Default.
	BinaryFS xfs.FS `json:"-"`
	// EnabledIntegrations are the only integrations that the Driver runs, when it holds
	// any. Open leaves out, with a warning, one that the Driver does not run on this
	// platform.
	//
	// [OPTIONAL] - Defaults to each integration that the Driver runs on this platform.
	EnabledIntegrations []string `json:"enabled_integrations"`
	// DisabledIntegrations are integrations that the Driver does not run.
	//
	// [OPTIONAL]
	DisabledIntegrations []string `json:"disabled_integrations"`
	// StartTimeout is the longest time from the first launch of the Driver process to
	// its successful start. The time before that launch does not count: the check of
	// the
	// API key, the write of the config, and the extraction of the binary.
	//
	// [OPTIONAL] - Defaults to 10s.
	StartTimeout time.Duration `json:"start_timeout"`
	// StopTimeout is the time to wait for the Driver to exit gracefully after sending
	// STOP before escalating to a forceful kill.
	//
	// [OPTIONAL] - Defaults to 10s.
	StopTimeout time.Duration `json:"stop_timeout"`
	// RestartBaseInterval is the initial backoff before restarting the Driver after an
	// unexpected exit; it grows exponentially with each consecutive failure. Core-side
	// supervision only, not forwarded to the Driver.
	//
	// [OPTIONAL] - Defaults to 2s.
	RestartBaseInterval time.Duration `json:"-"`
	// RestartMaxRetries caps consecutive restarts after unexpected exits before the
	// supervisor gives up. The counter resets after a healthy run (see
	// RestartHealthyUptime).
	//
	// [OPTIONAL] - Defaults to 100.
	RestartMaxRetries int `json:"-"`
	// RestartHealthyUptime is the minimum run time after which an exit is treated as a
	// healthy run rather than a crash loop, resetting the restart counter.
	//
	// [OPTIONAL] - Defaults to 1m.
	RestartHealthyUptime time.Duration `json:"-"`
	// PipeRestartInterval is how long the Core waits before it restarts a reader of the
	// Driver's output that panicked. Core-side only, not forwarded to the Driver.
	//
	// [OPTIONAL] - Defaults to 1s.
	PipeRestartInterval time.Duration `json:"-"`
	// TaskOpTimeout sets the duration before reporting stuck task operations.
	//
	// [OPTIONAL] - Defaults to 60s.
	TaskOpTimeout time.Duration `json:"task_op_timeout"`
	// TaskPollInterval sets the interval between task timeout checks.
	//
	// [OPTIONAL] - Defaults to 1s.
	TaskPollInterval time.Duration `json:"task_poll_interval"`
	// TaskShutdownTimeout sets the max time to wait for task workers during shutdown.
	//
	// [OPTIONAL] - Defaults to 30s.
	TaskShutdownTimeout time.Duration `json:"task_shutdown_timeout"`
	// KeyDirname is the owner-only directory that keeps the Driver's persisted state,
	// API key included, between starts. It must outlive the process and belong to this
	// node. When empty, each start creates a new key.
	//
	// [OPTIONAL]
	KeyDirname string `json:"-"`
	// RackKey is the key of the rack that the Driver logs in as.
	//
	// [REQUIRED] - Unless the Driver is disabled or FS holds no binary.
	RackKey rack.Key `json:"rack_key"`
	// SecretsDir is the absolute path of the secrets folder of the rack, which the
	// Driver reads file secrets from. Empty for none.
	//
	// [OPTIONAL]
	SecretsDir string `json:"secrets_dir"`
	// TaskWorkerCount sets the number of worker threads for task operations.
	//
	// [OPTIONAL] - Defaults to 4.
	TaskWorkerCount uint8 `json:"task_worker_count"`
}

func (c Config) format(integrations []string) map[string]any {
	formatted := map[string]any{
		"connection": map[string]any{
			"host":     c.Address.Host,
			"port":     *c.Address.Port,
			"insecure": *c.Insecure,
		},
		"retry": map[string]any{
			"base_interval": 1,
			"max_retries":   40,
			"scale":         1.1,
		},
		"manager": map[string]any{
			"op_timeout":       c.TaskOpTimeout.Seconds(),
			"poll_interval":    c.TaskPollInterval.Seconds(),
			"shutdown_timeout": c.TaskShutdownTimeout.Seconds(),
			"worker_count":     c.TaskWorkerCount,
		},
		"integrations": integrations,
		"debug":        *c.Debug,
	}
	if c.SecretsDir != "" {
		formatted["secrets_dir"] = c.SecretsDir
	}
	return formatted
}

// ErrNotLoaded marks the error of a Driver that exited before any of its processes
// printed a first log line or crash dump, such as one the dynamic loader refuses. A
// restart cannot fix it.
var ErrNotLoaded = errors.New("embedded Driver did not load")

var _ config.Config[Config] = Config{}

// integrations returns the integrations that the embedded Driver runs on the platform
// goos, which takes the values of runtime.GOOS.
func integrations(goos string) []string {
	runs := []rack.Integration{
		rack.IntegrationArc,
		rack.IntegrationEtherCAT,
		rack.IntegrationFile,
		rack.IntegrationHTTP,
		rack.IntegrationLabjack,
		rack.IntegrationLogix,
		rack.IntegrationModbus,
		rack.IntegrationOpc,
		rack.IntegrationSerial,
		rack.IntegrationTCP,
		rack.IntegrationUDP,
		rack.IntegrationWebsocket,
	}
	switch goos {
	case "linux", "windows":
		runs = append(runs, rack.IntegrationCAN, rack.IntegrationNI)
	}
	names := lo.Map(runs, func(i rack.Integration, _ int) string { return string(i) })
	slices.Sort(names)
	return names
}

// Integrations returns each integration that the embedded Driver runs on some
// platform.
func Integrations() []string {
	all := lo.Uniq(append(integrations("linux"), integrations("windows")...))
	slices.Sort(all)
	return all
}

// resolveIntegrations returns the integrations that the embedded Driver runs on goos:
// each one that enabled holds when it holds any, and otherwise each one that disabled
// does not hold. It also returns the names in enabled or disabled that the Driver does
// not run on goos, which it ignores.
func resolveIntegrations(
	goos string,
	enabled, disabled []string,
) (runs, ignored []string) {
	available := integrations(goos)
	ignored = lo.Uniq(lo.Reject(append(slices.Clone(enabled), disabled...),
		func(i string, _ int) bool { return lo.Contains(available, i) },
	))
	if len(enabled) > 0 {
		return lo.Filter(lo.Uniq(enabled), func(i string, _ int) bool {
			return lo.Contains(available, i)
		}), ignored
	}
	return lo.Filter(available, func(i string, _ int) bool {
		return !lo.Contains(disabled, i)
	}), ignored
}

func defaultConfig() Config {
	return Config{
		BinaryFS:             xfs.Default,
		Enabled:              new(true),
		Debug:                new(false),
		StartTimeout:         time.Second * 10,
		StopTimeout:          10 * time.Second,
		RestartBaseInterval:  2 * time.Second,
		RestartMaxRetries:    100,
		RestartHealthyUptime: time.Minute,
		PipeRestartInterval:  time.Second,
		TaskOpTimeout:        time.Second * 60,
		TaskPollInterval:     time.Second * 1,
		TaskShutdownTimeout:  time.Second * 30,
		TaskWorkerCount:      4,
	}
}

// Override implements [config.Config.Override].
func (c Config) Override(other Config) Config {
	c.Enabled = override.Nil(c.Enabled, other.Enabled)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Address = override.If(c.Address, other.Address, other.Address.Host != "")
	c.RackKey = override.Numeric(c.RackKey, other.RackKey)
	c.Keys = override.Nil(c.Keys, other.Keys)
	c.DB = override.Nil(c.DB, other.DB)
	c.License = override.Nil(c.License, other.License)
	c.KeyDirname = override.String(c.KeyDirname, other.KeyDirname)
	c.SecretsDir = override.String(c.SecretsDir, other.SecretsDir)
	c.EnabledIntegrations = override.Slice(
		c.EnabledIntegrations,
		other.EnabledIntegrations,
	)
	c.DisabledIntegrations = override.Slice(
		c.DisabledIntegrations,
		other.DisabledIntegrations,
	)
	c.Insecure = override.Nil(c.Insecure, other.Insecure)
	c.TrustAnchorsPEM = override.Slice(c.TrustAnchorsPEM, other.TrustAnchorsPEM)
	c.Debug = override.Nil(c.Debug, other.Debug)
	c.StartTimeout = override.Numeric(c.StartTimeout, other.StartTimeout)
	c.ParentDirname = override.String(c.ParentDirname, other.ParentDirname)
	c.FS = override.Nil(c.FS, other.FS)
	c.BinaryDirname = override.String(c.BinaryDirname, other.BinaryDirname)
	c.BinaryFS = override.Nil(c.BinaryFS, other.BinaryFS)
	c.TaskOpTimeout = override.Numeric(c.TaskOpTimeout, other.TaskOpTimeout)
	c.TaskPollInterval = override.Numeric(c.TaskPollInterval, other.TaskPollInterval)
	c.TaskShutdownTimeout = override.Numeric(
		c.TaskShutdownTimeout, other.TaskShutdownTimeout,
	)
	c.TaskWorkerCount = override.Numeric(c.TaskWorkerCount, other.TaskWorkerCount)
	c.StopTimeout = override.Numeric(c.StopTimeout, other.StopTimeout)
	c.RestartBaseInterval = override.Numeric(
		c.RestartBaseInterval, other.RestartBaseInterval,
	)
	c.RestartMaxRetries = override.Numeric(c.RestartMaxRetries, other.RestartMaxRetries)
	c.RestartHealthyUptime = override.Numeric(
		c.RestartHealthyUptime, other.RestartHealthyUptime,
	)
	c.PipeRestartInterval = override.Numeric(
		c.PipeRestartInterval, other.PipeRestartInterval,
	)
	return c
}

// Validate implements [config.Config.Validate].
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("enabled", c.Enabled)
	v.NotNil("insecure", c.Insecure)
	if v.Error() != nil {
		return v.Error()
	}
	if !*c.Enabled || !holdsBinary(c.FS) {
		return nil
	}
	v.NotEmptyString("address.host", c.Address.Host)
	v.NotNil("address.port", c.Address.Port)
	v.NotNil("keys", c.Keys)
	v.NotNil("db", c.DB)
	v.NotNil("license", c.License)
	v.NonZero("rack_key", c.RackKey)
	v.NotNil("debug", c.Debug)
	v.NotEmptyString("parent_dirname", c.ParentDirname)
	v.NotEmptyString("binary_dirname", c.BinaryDirname)
	v.NotNil("binary_fs", c.BinaryFS)
	v.InBounds("task_worker_count", c.TaskWorkerCount, 1, 64)
	v.Positive("pipe_restart_interval", c.PipeRestartInterval)
	v.Ternary(
		"secrets_dir",
		c.SecretsDir != "" && !filepath.IsAbs(c.SecretsDir),
		"must be an absolute path",
	)
	return v.Error()
}

// restartScale is the exponential growth factor applied to the restart backoff after
// each consecutive unexpected Driver exit.
const restartScale = 1.1

// Driver manages the lifecycle of an embedded C++ Driver subprocess. The Driver binary
// is read from the configured filesystem (Config.FS), extracted to disk, and executed
// as a child process that communicates with the Core.
//
// On startup, Open launches the subprocess and goroutines that pipe its stdout and
// stderr through PipeToLogger, wait for it to exit, and stop it on a restart request.
// All run under an isolated signal context. Open blocks until the subprocess prints
// "started successfully" (when unlicensed, its first log line), the supervisor stops
// retrying, ctx is canceled, or the StartTimeout expires, which counts from the first
// launch of the subprocess. If startup fails, Open cleans up the process and returns
// (nil, err). When the Core changes from unlicensed to licensed, the Driver restarts at
// once, and the restart does not count toward the restart limit.
//
// On shutdown, Close cancels the supervisor context. The subprocess is launched via
// exec.CommandContext, so the cancellation asks it to stop gracefully (a STOP write via
// cmd.Cancel) and escalates to a kill after StopTimeout (cmd.WaitDelay); Close then
// waits for the supervisor goroutines to exit. Close is idempotent — concurrent and
// repeated calls return the result of the first invocation.
//
// When the binary is unavailable, or Enabled is false, Open returns a Driver whose
// methods are no-ops.
type Driver struct {
	cfg Config
	// integrations are the integrations that the Driver runs.
	integrations []string
	// started is closed once the subprocess prints "started successfully". Open blocks
	// on this channel to know when startup is complete.
	started chan struct{}
	// failed receives the supervisor's terminal error once it stops relaunching the
	// subprocess. Open selects on it so a Driver that gives up reports why instead of
	// waiting out the remaining StartTimeout. Buffered so the send never blocks after a
	// successful start, when nothing receives.
	failed chan error
	// shutdown cancels the supervisor context and waits for its goroutines to exit.
	// Canceling the context stops the running subprocess (see setupCmd), so Close needs
	// nothing more than this. Nil when the Driver is disabled.
	shutdown io.Closer
	// closeOnce ensures close() executes exactly once, making Close idempotent.
	closeOnce sync.Once
	// closeErr stores the result of the single close() invocation for subsequent Close
	// calls to return.
	closeErr error
	// launched is closed once the first Driver process launches, or once the supervisor
	// ends without a launch.
	launched     chan struct{}
	launchedOnce sync.Once
	// running is closed once a Driver process prints its first log line, which shows
	// that it loaded.
	running     chan struct{}
	runningOnce sync.Once
	// lastErr holds the last error that the latest Driver process printed before it
	// exited on its own, so a start that times out names why.
	lastErr atomic.Pointer[string]
	// restart holds one pending restart request for the supervisor.
	restart chan struct{}
	// licensed is whether the latest license change left the Core licensed.
	licensed atomic.Bool
	// disconnect stops license change notifications. Nil when the Driver is disabled.
	disconnect observe.Disconnect
}

// Open creates and starts an embedded Driver. When cfg.FS holds the Driver binary, Open
// extracts it and executes it as a subprocess. Otherwise, Open returns a [Driver] whose
// methods are no-ops. Open also returns a no-op Driver when cfg.Enabled is false.
func Open(ctx context.Context, cfgs ...Config) (*Driver, error) {
	cfg, err := config.New(Config{FS: defaultFS}.Override(defaultConfig()), cfgs...)
	if err != nil {
		return nil, err
	}
	d := &Driver{
		cfg:      cfg,
		started:  make(chan struct{}),
		launched: make(chan struct{}),
		running:  make(chan struct{}),
		failed:   make(chan error, 1),
		restart:  make(chan struct{}, 1),
	}
	if !d.enabled() {
		if !*cfg.Enabled {
			cfg.L.Info("embedded Driver disabled")
		} else {
			cfg.L.Info("Core built without embedded Driver")
		}
		return d, nil
	}
	var ignored []string
	d.integrations, ignored = resolveIntegrations(
		runtime.GOOS,
		cfg.EnabledIntegrations,
		cfg.DisabledIntegrations,
	)
	for _, i := range ignored {
		cfg.L.Warn(
			"integration is not available on this platform, ignoring",
			zap.String("integration", i),
			zap.String("platform", runtime.GOOS),
		)
	}
	if err := d.start(ctx); err != nil {
		return nil, err
	}
	return d, nil
}

// enabled reports whether Open should launch the Driver subprocess. The subprocess is
// only launched when the configuration enables it AND a Driver binary is available via
// the configured filesystem.
func (d *Driver) enabled() bool { return *d.cfg.Enabled && holdsBinary(d.cfg.FS) }

// Bundled returns true when the build embeds a Driver binary for this platform.
func Bundled() bool { return holdsBinary(defaultFS) }

func (d *Driver) start(ctx context.Context) error {
	d.cfg.L.Info("starting embedded Driver")
	sCtx, cancel := signal.Isolated(signal.WithInstrumentation(d.cfg.Instrumentation))
	// HardShutdown cancels the context before waiting. Cancellation both stops the
	// running subprocess (exec.CommandContext) and wakes the restart backoff
	// (Policy.Decide); a graceful wait-then-cancel would instead deadlock against a
	// supervisor parked in that backoff.
	d.shutdown = signal.NewHardShutdown(sCtx, cancel)
	policy, err := restart.New(restart.Config{
		BaseInterval:  d.cfg.RestartBaseInterval,
		Scale:         restartScale,
		MaxRetries:    d.cfg.RestartMaxRetries,
		HealthyUptime: d.cfg.RestartHealthyUptime,
	})
	if err != nil {
		return err
	}
	// Subscribe before the read, so a license that activates in between is not lost.
	d.disconnect = d.cfg.License.OnChange(d.onLicenseChange)
	licensed := d.cfg.License.Retrieve().State == license.StateOk
	d.licensed.Store(licensed)
	sCtx.Go(func(ctx context.Context) error {
		err := d.supervise(ctx, policy)
		d.failed <- err
		d.markLaunched()
		return err
	})
	d.awaitLaunch(ctx)
	ctx, stopTimer := context.WithTimeout(ctx, d.cfg.StartTimeout)
	defer stopTimer()
	// An unlicensed Driver cannot register its rack yet, so it never reports a start.
	// Open waits only until it runs, which a Driver that cannot load never does.
	ready := d.started
	if !licensed {
		ready = d.running
	}
	select {
	case <-ready:
		return nil
	case err := <-d.failed:
		if err == nil {
			err = errors.New("embedded Driver stopped before it finished starting")
		}
		return errors.Combine(err, d.Close())
	case <-ctx.Done():
		closeErr := d.Close()
		timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
		if last := d.lastErr.Load(); timedOut && last != nil {
			return errors.Combine(
				errors.Newf("embedded Driver did not start: %s", *last),
				closeErr,
			)
		}
		if timedOut {
			return errors.Combine(
				errors.New(
					"timed out waiting for embedded Driver to start. This occurs either because the Driver could not reach the Core or a task took an unusual amount of time to start. Check logs above categorized 'driver' for more information.",
				),
				closeErr,
			)
		}
		return errors.Combine(
			errors.Wrap(ctx.Err(), "failed to start embedded Driver"),
			closeErr,
		)
	}
}

// supervise relaunches the Driver subprocess until the restart policy stops allowing it
// or ctx is canceled. It returns the error that ended supervision, or nil when ctx
// cancellation (a Close) ended it.
func (d *Driver) supervise(ctx context.Context, policy *restart.Policy) error {
	// startedOnce is shared across restarts so d.started is closed exactly once, by
	// whichever run first reports a successful start. A per-run Once would let a
	// restarted run close the already-closed channel and panic.
	startedOnce := &sync.Once{}
	for {
		action, err := d.runOnce(ctx, policy, startedOnce)
		// A canceled context means Close initiated shutdown. Stop quietly regardless of
		// the action, so a restart decision that raced the cancel never relaunches.
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		switch action {
		case restart.Restart:
			continue
		case restart.GiveUp:
			err = errors.Wrap(err, "embedded Driver exceeded restart limit")
			d.cfg.L.Error("giving up on embedded Driver", zap.Error(err))
			return err
		case restart.Stop:
			// A launch failure or a Driver that never loaded (an expected exit was
			// caught above).
			d.cfg.L.Error("stopped embedded Driver", zap.Error(err))
			return err
		default:
			return errors.Newf("unknown restart action %d", action)
		}
	}
}

// awaitLaunch blocks until launched closes or ctx is canceled. It has no limit, because
// a slow disk or a virus scanner can make the extraction of the binary longer than the
// whole start of the Driver. A limit could not end a step that hangs: Close waits for
// the supervisor, and so for that step.
func (d *Driver) awaitLaunch(ctx context.Context) {
	select {
	case <-d.launched:
	case <-ctx.Done():
	}
}

func (d *Driver) markLaunched() { d.launchedOnce.Do(func() { close(d.launched) }) }

func (d *Driver) markRunning() { d.runningOnce.Do(func() { close(d.running) }) }

func (d *Driver) loaded() bool {
	select {
	case <-d.running:
		return true
	default:
		return false
	}
}

// onLicenseChange restarts the Driver when the Core becomes licensed, so it registers
// at once instead of after its retry backoff.
func (d *Driver) onLicenseChange(context.Context, string) {
	licensed := d.cfg.License.Retrieve().State == license.StateOk
	if d.licensed.Swap(licensed) || !licensed {
		return
	}
	d.cfg.L.Info("license activated, restarting embedded Driver")
	// Only the supervisor launches processes, so a request that it never receives
	// after a stop or a give-up has no effect.
	select {
	case d.restart <- struct{}{}:
	default:
	}
}

// runOnce launches the Driver subprocess, pipes its output, and blocks until it exits.
// Its deferred temp-file and context cleanup run before it returns, so a supervisor
// that calls runOnce in a loop neither accumulates cleanups nor grows its stack per
// restart. It returns the restart Action for the exit and the exit (or launch) error.
func (d *Driver) runOnce(
	ctx context.Context,
	policy *restart.Policy,
	startedOnce *sync.Once,
) (restart.Action, error) {
	d.lastErr.Store(nil)
	// A process that starts after a restart request already is the new one.
	select {
	case <-d.restart:
	default:
	}
	// Each launch checks the key, so a key that expired while the Driver could not
	// rotate it is replaced before the Driver logs in with it.
	if err := d.resolveKey(ctx); err != nil {
		return restart.Stop, err
	}
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	cmd, tempFiles, err := d.setupCmd(runCtx)
	defer d.removeFiles(tempFiles)
	if err != nil {
		return restart.Stop, err
	}
	launchedAt := time.Now()
	stdoutPipe, stderrPipe, err := startCmd(cmd)
	if err != nil {
		return restart.Stop, err
	}
	startedAt := time.Now()
	d.markLaunched()
	d.cfg.L.Info(
		"started Driver process",
		zap.Int("pid", cmd.Process.Pid),
		zap.Duration("duration", startedAt.Sub(launchedAt)),
	)

	internalSCtx, cancel := signal.Isolated(
		signal.WithInstrumentation(d.cfg.Instrumentation),
	)
	defer cancel()

	// Wait closes the pipes, so it runs only after both readers reach EOF, or a
	// loader error written just before the exit can be lost. Cancel and the kill
	// after WaitDelay do not depend on Wait.
	out := d.pipeOutput(internalSCtx, stdoutPipe, stderrPipe, startedOnce, startedAt)
	exited := make(chan struct{})
	restarted := d.watchRestart(internalSCtx, stopRun, exited)
	internalSCtx.Go(func(context.Context) error {
		defer close(exited)
		out.reads.Wait()
		return cmd.Wait()
	},
		signal.WithKey("wait"),
		signal.RecoverWithErrOnPanic())
	err = internalSCtx.Wait()
	return d.exitAction(ctx, policy, exit{
		err:       err,
		output:    cmp.Or(out.stderrErr, out.stdoutErr),
		startedAt: startedAt,
		restarted: restarted.Load(),
		crashed:   out.crashed.Load(),
	})
}

// removeFiles removes the temp files of a run, last first, and logs the files it fails
// to remove.
func (d *Driver) removeFiles(files []string) {
	for _, f := range slices.Backward(files) {
		if err := os.Remove(f); err != nil {
			d.cfg.L.Error(
				"failed to remove Driver file",
				zap.String("path", f),
				zap.Error(err),
			)
		}
	}
}

// startCmd opens the output pipes of cmd and starts it.
func startCmd(cmd *exec.Cmd) (stdout, stderr io.ReadCloser, err error) {
	if stdout, err = cmd.StdoutPipe(); err != nil {
		return nil, nil, err
	}
	if stderr, err = cmd.StderrPipe(); err != nil {
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, nil, err
	}
	return stdout, stderr, nil
}

// output is the state of the output pipes of one run of the Driver subprocess.
type output struct {
	// reads is done when both pipes reach EOF.
	reads                sync.WaitGroup
	stdoutErr, stderrErr string
	// crashed is set when this run prints a crash dump before its first log line.
	// The crash shows that it loaded, but an unlicensed Open must not return on it.
	crashed atomic.Bool
}

// pipeOutput forwards stdout and stderr to the logger in goroutines of sCtx. The
// fields of the returned output other than reads are valid once reads is done.
func (d *Driver) pipeOutput(
	sCtx signal.Context,
	stdout, stderr io.ReadCloser,
	startedOnce *sync.Once,
	startedAt time.Time,
) *output {
	out := &output{}
	var firstOutput sync.Once
	onRead := func() {
		firstOutput.Do(func() {
			d.cfg.L.Info(
				"Driver wrote its first output",
				zap.Duration("since_start", time.Since(startedAt)),
			)
		})
	}
	onLoaded := func(crash bool) {
		if crash {
			out.crashed.Store(true)
		} else {
			d.markRunning()
		}
	}
	pipe := func(key string, r io.ReadCloser, lastErr *string) {
		sCtx.Go(func(context.Context) error {
			*lastErr = log.PipeToLogger(
				readNotifier{ReadCloser: r, onRead: onRead},
				d.cfg.L,
				d.started,
				startedOnce,
				onLoaded,
			)
			out.reads.Done()
			return nil
		},
			signal.WithKey(key),
			signal.RecoverWithErrOnPanic(),
			signal.WithRetryOnPanic(),
			signal.WithBaseRetryInterval(d.cfg.PipeRestartInterval),
		)
	}
	out.reads.Add(2)
	pipe("stdout_pipe", stdout, &out.stdoutErr)
	pipe("stderr_pipe", stderr, &out.stderrErr)
	return out
}

// readNotifier calls onRead after each read that returns data. It sees output
// that PipeToLogger does not count as loaded, such as a loader message on stderr.
type readNotifier struct {
	io.ReadCloser
	onRead func()
}

func (r readNotifier) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.onRead()
	}
	return n, err
}

// watchRestart calls stopRun in a goroutine of sCtx when a restart request arrives
// before exited closes. It returns a flag that is set when that happens.
func (d *Driver) watchRestart(
	sCtx signal.Context,
	stopRun context.CancelFunc,
	exited <-chan struct{},
) *atomic.Bool {
	var restarted atomic.Bool
	sCtx.Go(func(context.Context) error {
		select {
		case <-d.restart:
			restarted.Store(true)
			stopRun()
		case <-exited:
		}
		return nil
	}, signal.WithKey("restart"))
	return &restarted
}

// exit is the outcome of one run of the Driver subprocess.
type exit struct {
	// err is the error the run exited with.
	err error
	// output is the last error the process printed, or "" if it printed none.
	output    string
	startedAt time.Time
	// restarted is set when a restart request stopped the run.
	restarted bool
	// crashed is set when the run printed a crash dump before its first log line.
	crashed bool
}

// exitAction returns the restart Action for e and the error to report for it.
func (d *Driver) exitAction(
	ctx context.Context,
	policy *restart.Policy,
	e exit,
) (restart.Action, error) {
	err := e.err
	// A canceled context means Close stopped the process: the exit is expected, not a
	// crash, so it must not count toward the restart policy.
	expected := ctx.Err() != nil
	if !expected && e.restarted {
		return policy.Requested(time.Since(e.startedAt)), nil
	}
	if !expected && e.output != "" && err != nil {
		d.lastErr.Store(&e.output)
		err = errors.Wrap(err, e.output)
	}
	if !expected && !d.loaded() && !e.crashed {
		if err == nil {
			err = errors.New("exited")
		}
		err = errors.Wrap(err, "embedded Driver did not start")
		return restart.Stop, errors.Mark(err, ErrNotLoaded)
	}
	if !expected {
		d.cfg.L.Warn("embedded Driver process exited unexpectedly", zap.Error(err))
	}
	return policy.Decide(ctx, expected, time.Since(e.startedAt)), err
}

// resolveKey keeps the API key in the Driver's persisted state when the Core still
// accepts it for the Driver's rack. The Driver rotates that key and saves each new key
// there, so the state is the only copy. Otherwise, resolveKey creates a key with the
// longest expiry that the maximum key lifetime allows, saves it in the state, and
// deletes the other embedded Driver keys of the rack, which no Driver logs in with
// again.
func (d *Driver) resolveKey(ctx context.Context) error {
	if err := d.secureState(); err != nil {
		return err
	}
	state, conn, err := d.readState()
	if err != nil {
		return err
	}
	if saved, _ := conn["api_key"].(string); saved != "" {
		id, err := d.cfg.Keys.Authenticate(ctx, auth.Proof{
			Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: saved},
			},
		})
		if err == nil && id.Subject == d.cfg.RackKey.ResourceID() {
			return nil
		}
		if err != nil && !errors.Is(err, auth.ErrInvalidCredentials) {
			return err
		}
	}
	created, token, err := d.replaceKey(ctx)
	if err != nil {
		return err
	}
	conn["api_key"] = token
	// A key that was never saved cannot be used again, so it must not stay stored.
	if err = d.writeState(state, conn); err != nil {
		return errors.Combine(
			err,
			d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return d.cfg.Keys.NewWriter(tx).Delete(ctx, created.Key)
			}),
		)
	}
	if d.cfg.KeyDirname == "" {
		return nil
	}
	return xfs.RemoveFile(filepath.Join(d.cfg.KeyDirname, legacyKeyFilename))
}

// replaceKey creates an API key for the Driver's rack and deletes the rack's other
// embedded Driver keys.
func (d *Driver) replaceKey(ctx context.Context) (apikey.APIKey, string, error) {
	var (
		created apikey.APIKey
		token   string
	)
	err := d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		w := d.cfg.Keys.NewWriter(tx)
		created, token, err = w.Create(
			ctx,
			d.cfg.RackKey.ResourceID(),
			apiKeyName,
			apikey.Expiry{Variant: apikey.LongestExpiry{}},
		)
		if err != nil {
			return err
		}
		var rackKeys []apikey.APIKey
		if err = d.cfg.Keys.NewRetrieve().
			Where(apikey.MatchSubjects(d.cfg.RackKey.ResourceID())).
			Entries(&rackKeys).
			Exec(ctx, tx); err != nil {
			return err
		}
		var stale []apikey.Key
		for _, k := range rackKeys {
			if k.Name == apiKeyName && k.Key != created.Key {
				stale = append(stale, k.Key)
			}
		}
		return w.Delete(ctx, stale...)
	})
	if err != nil {
		return apikey.APIKey{}, "", err
	}
	return created, token, nil
}

// secureState makes the Driver's state readable by the Core's user alone, as the
// Driver requires. A restored backup or a volume mount can loosen its modes.
func (d *Driver) secureState() error {
	path := d.statePath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, xfs.UserRWX); err != nil {
		return err
	}
	if err := os.Chmod(dir, xfs.UserRWX); err != nil {
		return err
	}
	return errors.Skip(os.Chmod(path, xfs.UserRW), fs.ErrNotExist)
}

// readState returns the Driver's persisted state and the connection parameters in it.
// Both are empty when the state does not exist or is not valid JSON, as after a crash
// while the Driver wrote it, since such a state holds no key.
func (d *Driver) readState() (map[string]any, map[string]any, error) {
	b, err := os.ReadFile(d.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, map[string]any{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	state, conn := map[string]any{}, map[string]any{}
	err = json.Unmarshal(b, &state)
	if raw, ok := state[connParamsEntry].(string); ok && err == nil {
		err = json.Unmarshal([]byte(raw), &conn)
	}
	if err != nil {
		d.cfg.L.Warn(
			"replacing the damaged state of the embedded Driver",
			zap.String("path", d.statePath()),
			zap.Error(err),
		)
		return map[string]any{}, map[string]any{}, nil
	}
	return state, conn, nil
}

// writeState replaces the connection parameters in the Driver's persisted state with
// conn and keeps its other entries.
func (d *Driver) writeState(state, conn map[string]any) error {
	raw, err := json.Marshal(conn)
	if err != nil {
		return err
	}
	state[connParamsEntry] = string(raw)
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return xfs.ReplaceFile(d.statePath(), bytes.NewReader(b), xfs.UserRW)
}

func (d *Driver) workDir() string { return filepath.Join(d.cfg.ParentDirname, "driver") }

// statePath returns the Driver's persisted state file. Without KeyDirname, the state
// lives only as long as the working directory.
func (d *Driver) statePath() string {
	if d.cfg.KeyDirname == "" {
		return filepath.Join(d.workDir(), stateFilename)
	}
	return filepath.Join(d.cfg.KeyDirname, keptStateDirname, stateFilename)
}

// Close stops the Driver and waits for it to exit. It cancels the supervisor context,
// which asks the subprocess to stop gracefully and escalates to a kill after
// StopTimeout (see setupCmd), then waits for the supervisor goroutines to exit. Close
// is idempotent — subsequent calls return the result of the first.
func (d *Driver) Close() error {
	d.closeOnce.Do(func() { d.closeErr = d.close() })
	return d.closeErr
}

func (d *Driver) close() error {
	if d.shutdown == nil {
		return nil
	}
	d.disconnect()
	d.cfg.L.Info("stopping embedded Driver")
	return d.shutdown.Close()
}

// setupCmd writes the config file and trust anchors, extracts the binary, and
// constructs the subprocess command bound to ctx. Canceling ctx asks the Driver to stop
// gracefully (a STOP write via cmd.Cancel) and escalates to a kill after StopTimeout
// (cmd.WaitDelay). It returns the command and the paths of any temp files created so
// the caller can defer their cleanup.
func (d *Driver) setupCmd(
	ctx context.Context,
) (_ *exec.Cmd, tempFiles []string, _ error) {
	workDir := d.workDir()
	if err := os.MkdirAll(workDir, xfs.UserRWX); err != nil {
		return nil, tempFiles, err
	}
	var trustAnchorFile string
	if len(d.cfg.TrustAnchorsPEM) > 0 && !*d.cfg.Insecure {
		trustAnchorFile = filepath.Join(workDir, trustAnchorFilename)
		if err := os.WriteFile(
			trustAnchorFile,
			d.cfg.TrustAnchorsPEM,
			xfs.UserRW,
		); err != nil {
			return nil, tempFiles, err
		}
		tempFiles = append(tempFiles, trustAnchorFile)
	}
	b, err := json.Marshal(d.cfg.format(d.integrations))
	if err != nil {
		return nil, tempFiles, err
	}
	cfgFile := filepath.Join(workDir, configFilename)
	if err = os.WriteFile(cfgFile, b, xfs.UserRW); err != nil {
		return nil, tempFiles, err
	}
	tempFiles = append(tempFiles, cfgFile)
	binary, err := d.extractBinary()
	if err != nil {
		return nil, tempFiles, err
	}
	flags := []string{"start", "--standalone", "--disable-sig-stop", "--no-color"}
	if *d.cfg.Debug {
		flags = append(flags, "--debug")
	}
	flags = append(
		flags,
		"--config", cfgFile,
		"--state-file", d.statePath(),
	)
	cmd := exec.CommandContext(ctx, binary, flags...)
	cmd.Env = withoutConnectionEnv(os.Environ())
	if trustAnchorFile != "" {
		cmd.Env = append(cmd.Env, grpcRootsEnv+"="+trustAnchorFile)
	}
	configureSysProcAttr(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, tempFiles, err
	}
	// On ctx cancellation, ask the Driver to stop gracefully via STOP instead of the
	// default SIGKILL; WaitDelay then escalates to a kill if it does not exit in time
	// and guarantees the stdin pipe is closed so cmd.Wait cannot block indefinitely.
	cmd.Cancel = func() error { _, err := io.WriteString(stdin, "STOP\n"); return err }
	cmd.WaitDelay = d.cfg.StopTimeout
	return cmd, tempFiles, nil
}

// withoutConnectionEnv returns the NAME=value entries of env whose name is not in
// connectionEnv. It ignores case, as Windows does.
func withoutConnectionEnv(env []string) []string {
	return lo.Reject(env, func(entry string, _ int) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.ContainsFunc(connectionEnv, func(c string) bool {
			return strings.EqualFold(c, name)
		})
	})
}

// binaryPrefix starts the name of every Driver binary in BinaryDirname. The rest of
// the name is a hash of the binary's content. macOS and Linux show the name in their
// lists of processes.
const binaryPrefix = "synnax-driver-"

// oldBinaryPrefix is the prefix that a Core up to 0.62 uses.
const oldBinaryPrefix = "driver-"

// binaryHashLen is the number of hex characters of the content hash in a binary name.
const binaryHashLen = 16

// extractBinary writes the Driver binary to BinaryDirname under a name derived from its
// content and returns its path. It reuses a binary that an earlier run or another Core
// extracted, so each launch runs the same file. It removes the other Driver binaries in
// BinaryDirname.
func (d *Driver) extractBinary() (string, error) {
	binFS, err := d.cfg.BinaryFS.Sub(d.cfg.BinaryDirname)
	if err != nil {
		return "", err
	}
	data, err := fs.ReadFile(d.cfg.FS, driverName)
	if err != nil {
		return "", err
	}
	begin := time.Now()
	sum := sha256.Sum256(data)
	name := binaryPrefix + hex.EncodeToString(sum[:])[:binaryHashLen] +
		filepath.Ext(driverName)
	reused := true
	if _, err = binFS.Stat(name); errors.Is(err, fs.ErrNotExist) {
		reused = false
		err = writeBinary(binFS, name, data)
	}
	if err != nil {
		return "", err
	}
	path := filepath.Join(d.cfg.BinaryDirname, name)
	d.cfg.L.Info(
		"extracted Driver binary",
		zap.String("path", path),
		zap.Int("size", len(data)),
		zap.Bool("reused", reused),
		zap.Duration("duration", time.Since(begin)),
	)
	d.removeOldBinaries(binFS, name)
	return path, nil
}

// writeBinary writes data to name through a uniquely named temp file, so concurrent
// writers never share a temp file and name never holds a partial binary. A name that
// exists after a failed rename was written by another Core with the same content.
func writeBinary(binFS xfs.FS, name string, data []byte) error {
	tmp := name + "." + rand.Text() + ".tmp"
	f, err := binFS.Open(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Combine(err, f.Close()); err == nil {
		if err = xfs.Replace(binFS, tmp, name); err == nil {
			return nil
		}
		// On Windows, a rename onto a binary that another Core runs fails.
		if _, statErr := binFS.Stat(name); statErr == nil {
			err = nil
		}
	}
	return errors.Combine(err, xfs.Remove(binFS, tmp))
}

// removeOldBinaries removes the Driver binaries in binFS other than keep. It leaves
// temp files alone, since another Core may be writing them.
func (d *Driver) removeOldBinaries(binFS xfs.FS, keep string) {
	infos, err := binFS.List("")
	if err != nil {
		d.cfg.L.Warn("failed to list old Driver binaries", zap.Error(err))
		return
	}
	ext := filepath.Ext(driverName)
	for _, info := range infos {
		name := info.Name()
		hash, found := strings.CutPrefix(name, binaryPrefix)
		if !found {
			hash, found = strings.CutPrefix(name, oldBinaryPrefix)
		}
		if name == keep || !found ||
			!strings.HasSuffix(hash, ext) ||
			len(hash) != binaryHashLen+len(ext) {
			continue
		}
		// A binary that another Core runs cannot be removed on Windows.
		if err = binFS.Remove(name); err != nil {
			d.cfg.L.Warn(
				"failed to remove old Driver binary",
				zap.String("path", filepath.Join(d.cfg.BinaryDirname, name)),
				zap.Error(err),
			)
		}
	}
}
