// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package start holds the command that starts a Synnax Core. It reads the Core
// configuration from flags, files, and the environment, then opens and runs every layer
// of the Core.
package start

import (
	"context"
	"fmt"
	"io"
	nethttp "net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter/http"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/console"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/profiler"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/idempotency"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/transport"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type CoreConfig struct {
	// Version is the version that the Core updates its data to, and that it checks its
	// license against.
	//
	// [OPTIONAL] - Defaults to version.Get()
	Version string
	// Stderr gets the root password that an in-memory Core generates.
	//
	// [OPTIONAL] - Defaults to os.Stderr
	Stderr io.Writer
	// Reporter gets each step of the start, whether the disk is full, and what a stop
	// interrupts while the Core serves. The caller closes it with the result of Run.
	//
	// [OPTIONAL] - Defaults to nil, which reports nothing.
	Reporter *installation.Reporter
	// Installation is the service that runs this Core, for its administrators.
	//
	// [OPTIONAL] - Defaults to nil, for a Core that does not run as a service.
	Installation *installation.Service
	// DriverReleases sets which Driver release the Core serves and where it comes from.
	// The Core sets its folder.
	//
	// [OPTIONAL] - Defaults to the release of version.Driver(), from GitHub.
	DriverReleases driver.ReleasesConfig
	insecure       *bool
	// fips is nil when no flag, environment variable, or config file sets it.
	fips               *bool
	weakPasswordHashes *bool
	debug              *bool
	// profilerPort is the port of the profiler, or zero for no profiler.
	profilerPort         uint16
	autoCert             *bool
	memBacked            *bool
	noDriver             *bool
	updateBackupDisabled *bool
	readsChecked         *bool
	compressionDisabled  *bool
	// secretsKeyResetAllowed lets the start clear the secrets that a lost key
	// encrypted.
	secretsKeyResetAllowed bool
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	dataPath string
	// serviceConfigPath is the config file of the Core service, or is empty for none.
	serviceConfigPath    string
	secretsKeyFile       string
	secretsDir           string
	licenseKey           string
	keyExchange          security.KeyExchange
	rootCredentials      auth.Credentials
	listeners            listener.Configs
	disabledIntegrations []string
	authMethods          []auth.Method
	oidcProviders        []oidc.Provider
	enabledIntegrations  []string
	certFactoryConfig    cert.FactoryConfig
	taskShutdownTimeout  time.Duration
	taskPollInterval     time.Duration
	taskOpTimeout        time.Duration
	slowConsumerTimeout  time.Duration
	streamPartSize       int
	diskReserve          *telem.Size
	backgroundDiskRate   *telem.Size
	sessionIdleTimeout   time.Duration
	idempotencyTTL       time.Duration
	apiKeyMaxLifetime    time.Duration
	hstsMaxAge           time.Duration
	taskWorkerCount      uint8
	secretsKey           secret.EncryptionKey
}

var _ config.Config[CoreConfig] = CoreConfig{}

func defaultCoreConfig() CoreConfig {
	return CoreConfig{
		Version:            version.Get(),
		Stderr:             os.Stderr,
		certFactoryConfig:  cert.DefaultFactoryConfig(),
		weakPasswordHashes: new(false),
		// a Core installed before these flags existed starts without them
		sessionIdleTimeout: auth.DefaultIdleTimeout,
		idempotencyTTL:     idempotency.DefaultTTL,
		streamPartSize:     defaultStreamPartSize,
		keyExchange:        security.KeyExchangeAny,
		authMethods: []auth.Method{
			auth.MethodPassword,
			auth.MethodAPIKey,
			auth.MethodOIDC,
		},
	}
}

// driverEnabled reports whether the embedded Driver starts with this Core.
func (c CoreConfig) driverEnabled() bool { return c.noDriver != nil && !*c.noDriver }

func (c CoreConfig) Validate() error {
	v := validate.New()
	v.NotNil("stderr", c.Stderr)
	v.NotNil("insecure", c.insecure)
	v.Ternaryf(
		"key_exchange",
		!c.keyExchange.IsValid(),
		"unknown mode %q, must be %s",
		c.keyExchange,
		security.KeyExchangeModes,
	)
	v.Ternary(
		"key_exchange",
		c.insecure != nil && *c.insecure &&
			c.keyExchange.IsValid() && c.keyExchange != security.KeyExchangeAny,
		"must be any with insecure, which turns off TLS",
	)
	v.NotNil("debug", c.debug)
	v.NotNil("auto_cert", c.autoCert)
	v.NotNil("mem_backed", c.memBacked)
	v.Exec(c.listeners.Validate)
	if c.insecure != nil && !*c.insecure && c.driverEnabled() {
		v.Exec(c.listeners.ValidateAdvertiseSource)
	}
	v.NotEmptyString("data_path", c.dataPath)
	v.NonZero("slow_consumer_timeout", c.slowConsumerTimeout)
	v.Positive("stream_part_size", c.streamPartSize)
	v.Positive("session_idle_timeout", c.sessionIdleTimeout)
	v.Positive("idempotency_ttl", c.idempotencyTTL)
	v.GreaterThanEq("api_key_max_lifetime", c.apiKeyMaxLifetime, 0)
	v.Ternary(
		"hsts_max_age",
		c.hstsMaxAge != 0 && c.hstsMaxAge < time.Second,
		"must be zero or at least 1 second",
	)
	v.Ternary(
		"hsts_max_age",
		c.insecure != nil && *c.insecure && c.hstsMaxAge >= time.Second,
		"must be zero with insecure, which turns off TLS",
	)
	v.NotNil("no_driver", c.noDriver)
	v.NotNil("update_backup_disabled", c.updateBackupDisabled)
	v.NotNil("reads_checked", c.readsChecked)
	v.NotNil("compression_disabled", c.compressionDisabled)
	v.Ternary(
		"disk_reserve",
		c.diskReserve != nil && *c.diskReserve < 0,
		"must not be negative",
	)
	v.Ternary(
		"background_disk_rate",
		c.backgroundDiskRate != nil && *c.backgroundDiskRate <= 0,
		"must be positive",
	)
	v.NotEmptySlice("auth_methods", c.authMethods)
	for _, m := range c.authMethods {
		v.Ternaryf("auth_methods", !m.IsValid(), "unknown method %q", m)
	}
	v.Ternary(
		"auth_methods",
		c.driverEnabled() && !lo.Contains(c.authMethods, auth.MethodAPIKey),
		"must include api_key while the embedded Driver is on",
	)
	v.NotEmptyString("username", c.rootCredentials.Username)
	v.NonZero("task_op_timeout", c.taskOpTimeout)
	v.NonZero("task_poll_interval", c.taskPollInterval)
	v.NonZero("task_shutdown_timeout", c.taskShutdownTimeout)
	v.NonZero("task_worker_count", c.taskWorkerCount)
	v.Ternary(
		"enable_integrations",
		len(c.enabledIntegrations) > 0 && len(c.disabledIntegrations) > 0,
		"cannot be used with disable_integrations",
	)
	checkIntegrations(v, "enable_integrations", c.enabledIntegrations)
	checkIntegrations(v, "disable_integrations", c.disabledIntegrations)
	v.Exec(c.certFactoryConfig.Validate)
	return v.Error()
}

// integrationNames lists every rack integration.
func integrationNames() string {
	return strings.Join(lo.Map(
		rack.IntegrationValues(),
		func(i rack.Integration, _ int) string { return string(i) },
	), ", ")
}

// checkIntegrations refuses each value of field that names no rack integration. The
// embedded Driver leaves out an integration that it does not run on this platform.
func checkIntegrations(v *validate.Validator, field string, values []string) {
	for _, i := range values {
		v.Ternaryf(
			field,
			!rack.Integration(i).IsValid(),
			"unknown integration %q, must be one of %s",
			i,
			integrationNames(),
		)
	}
}

func (c CoreConfig) Override(other CoreConfig) CoreConfig {
	return CoreConfig{
		Version:         override.String(c.Version, other.Version),
		Stderr:          override.Nil(c.Stderr, other.Stderr),
		Reporter:        override.Nil(c.Reporter, other.Reporter),
		Installation:    override.Nil(c.Installation, other.Installation),
		Instrumentation: override.Zero(c.Instrumentation, other.Instrumentation),
		insecure:        override.Nil(c.insecure, other.insecure),
		fips:            override.Nil(c.fips, other.fips),
		debug:           override.Nil(c.debug, other.debug),
		profilerPort:    override.Numeric(c.profilerPort, other.profilerPort),
		autoCert:        override.Nil(c.autoCert, other.autoCert),
		licenseKey:      override.String(c.licenseKey, other.licenseKey),
		memBacked:       override.Nil(c.memBacked, other.memBacked),
		listeners:       override.Slice(c.listeners, other.listeners),
		dataPath:        override.String(c.dataPath, other.dataPath),
		serviceConfigPath: override.String(
			c.serviceConfigPath,
			other.serviceConfigPath,
		),
		secretsKey: override.If(
			c.secretsKey,
			other.secretsKey,
			other.secretsKey != secret.EncryptionKey{},
		),
		secretsKeyFile: override.String(c.secretsKeyFile, other.secretsKeyFile),
		secretsKeyResetAllowed: c.secretsKeyResetAllowed ||
			other.secretsKeyResetAllowed,
		secretsDir: override.String(c.secretsDir, other.secretsDir),
		slowConsumerTimeout: override.Numeric(
			c.slowConsumerTimeout,
			other.slowConsumerTimeout,
		),
		streamPartSize:  override.Numeric(c.streamPartSize, other.streamPartSize),
		rootCredentials: override.Zero(c.rootCredentials, other.rootCredentials),
		sessionIdleTimeout: override.Numeric(
			c.sessionIdleTimeout,
			other.sessionIdleTimeout,
		),
		idempotencyTTL: override.Numeric(c.idempotencyTTL, other.idempotencyTTL),
		apiKeyMaxLifetime: override.Numeric(
			c.apiKeyMaxLifetime,
			other.apiKeyMaxLifetime,
		),
		hstsMaxAge:     override.Numeric(c.hstsMaxAge, other.hstsMaxAge),
		noDriver:       override.Nil(c.noDriver, other.noDriver),
		DriverReleases: c.DriverReleases.Override(other.DriverReleases),
		updateBackupDisabled: override.Nil(
			c.updateBackupDisabled,
			other.updateBackupDisabled,
		),
		readsChecked: override.Nil(c.readsChecked, other.readsChecked),
		compressionDisabled: override.Nil(
			c.compressionDisabled,
			other.compressionDisabled,
		),
		diskReserve: override.Nil(c.diskReserve, other.diskReserve),
		backgroundDiskRate: override.Nil(
			c.backgroundDiskRate,
			other.backgroundDiskRate,
		),
		// An explicit empty list is kept so that Validate rejects it.
		authMethods: override.If(
			c.authMethods,
			other.authMethods,
			other.authMethods != nil,
		),
		oidcProviders: override.Slice(c.oidcProviders, other.oidcProviders),
		taskOpTimeout: override.Numeric(c.taskOpTimeout, other.taskOpTimeout),
		taskPollInterval: override.Numeric(
			c.taskPollInterval,
			other.taskPollInterval,
		),
		taskShutdownTimeout: override.Numeric(
			c.taskShutdownTimeout,
			other.taskShutdownTimeout,
		),
		taskWorkerCount: override.Numeric(
			c.taskWorkerCount,
			other.taskWorkerCount,
		),
		certFactoryConfig: c.certFactoryConfig.Override(other.certFactoryConfig),
		enabledIntegrations: override.Slice(
			c.enabledIntegrations,
			other.enabledIntegrations,
		),
		disabledIntegrations: override.Slice(
			c.disabledIntegrations,
			other.disabledIntegrations,
		),
		keyExchange: override.String(c.keyExchange, other.keyExchange),
		weakPasswordHashes: override.Nil(
			c.weakPasswordHashes,
			other.weakPasswordHashes,
		),
	}
}

// SecretsKeyFilename is the file in the data folder that holds the key that encrypts
// stored secrets, when no setting gives the key.
const SecretsKeyFilename = "secrets.key"

// RootPasswordFilename is the file in the data folder that gets the password that a new
// Core makes for the root user.
const RootPasswordFilename = "root-password"

// rootPasswordFile returns the path of the file that gets a generated root password, or
// an empty path for a Core in memory, which writes no file.
func (c CoreConfig) rootPasswordFile() string {
	if *c.memBacked {
		return ""
	}
	return filepath.Join(c.dataPath, RootPasswordFilename)
}

// resolveSecretsKey returns the key that encrypts stored secrets: the key setting, the
// key file setting, a random key for a Core in memory, or the key file in the data
// directory. A missing key file gets a new random key.
func (c CoreConfig) resolveSecretsKey() (secret.EncryptionKey, error) {
	if c.secretsKey != (secret.EncryptionKey{}) {
		return c.secretsKey, nil
	}
	if c.secretsKeyFile != "" {
		return secret.LoadEncryptionKey(c.Instrumentation, c.secretsKeyFile)
	}
	if *c.memBacked {
		return secret.NewEncryptionKey(), nil
	}
	return secret.LoadEncryptionKey(
		c.Instrumentation,
		filepath.Join(c.dataPath, SecretsKeyFilename),
	)
}

// stopTimeout bounds the whole stop of the layer lifetimes at shutdown: the wait for
// each Run to return and for each Close.
const stopTimeout = 20 * time.Second

// errStopped is the cause of the end of a Core that Stop ended.
var errStopped = errors.Wrap(context.Canceled, "the Core stopped")

// Core is a Synnax Core. Run opens its components and runs them. Core is safe for
// concurrent use.
type Core struct {
	cfg   CoreConfig
	guard lifetime.Guard
	ready chan struct{}
	mu    struct {
		sync.Mutex
		stopped bool
		// stop ends the ctx that a running Run opens its components on.
		stop context.CancelCauseFunc
	}
}

// New returns a Core for cfgs over the default CoreConfig. It opens nothing, and
// returns an error when the configuration is not valid.
func New(cfgs ...CoreConfig) (*Core, error) {
	cfg, err := config.New(defaultCoreConfig(), cfgs...)
	if err != nil {
		return nil, err
	}
	return &Core{cfg: cfg, ready: make(chan struct{})}, nil
}

// Ready returns a channel that closes once the Core serves clients. A Core that fails
// or stops before then never closes it, so a caller selects on Ready and on the return
// of Run.
func (c *Core) Ready() <-chan struct{} { return c.ready }

// Stop makes Run close the components of the Core and return. It also ends a start in
// progress, and a Run that has not started returns before it opens any data. Stop does
// not wait for Run. Calls after the first do nothing.
func (c *Core) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mu.stopped = true
	if c.mu.stop != nil {
		c.mu.stop(errStopped)
	}
}

// begin marks the Core running, and stores stop for Stop to call. It calls stop when
// Stop came first. When begin returns no error, the caller must end the guard.
func (c *Core) begin(stop context.CancelCauseFunc) error {
	if err := c.guard.Begin(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mu.stop = stop
	if c.mu.stopped {
		stop(errStopped)
	}
	return nil
}

// Run opens the components of the Core, and runs them until Stop, until a component
// fails, or until ctx ends. It then closes them, the storage layer last, and returns
// the first failure. The components stay live on ctx while they stop, for up to 20
// seconds. When ctx ends first, Run does not wait for them.
//
// Run returns nil after Stop, or an error that wraps context.Canceled when the stop
// interrupted the open of a layer or came before the Core committed an update of its
// data. The next start then puts the data back and updates it again. A second Run
// returns an error.
func (c *Core) Run(ctx context.Context) (err error) {
	// The components open on runCtx, so that Stop ends a slow start. Their lifetimes
	// nest in ctx, which outlives Stop.
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err = c.begin(stop); err != nil {
		return err
	}
	defer c.guard.End()
	b := &boot{cfg: c.cfg, lifetimes: lifetime.NewStack()}
	// An ended runCtx tells undo that the update did not fail.
	defer func() { err = b.undo(runCtx, b.close(ctx, err)) }()

	if err = b.prepare(); err != nil || runCtx.Err() != nil {
		return err
	}
	// It comes before the layers, so it can profile their open and their stop.
	if err = b.openProfiler(ctx); err != nil {
		return err
	}
	if err = b.openStorage(runCtx); err != nil {
		return err
	}
	storageLife := b.lifetimes.Go(ctx, "storage", b.storage.Run, b.storage.Close)
	if runCtx.Err() != nil {
		return nil
	}
	if err = b.openDistribution(runCtx); err != nil {
		return err
	}
	distributionLife := b.lifetimes.Go(
		storageLife,
		"distribution",
		b.distribution.Run,
		b.distribution.Close,
	)
	if runCtx.Err() != nil {
		return nil
	}
	if b.secretsKey, err = b.cfg.resolveSecretsKey(); err != nil ||
		runCtx.Err() != nil {
		return err
	}
	if err = b.openService(runCtx); err != nil {
		return err
	}
	serviceLife := b.service.Start(distributionLife, b.lifetimes)
	if runCtx.Err() != nil {
		return nil
	}
	b.startReporters(serviceLife)
	if err = b.commitUpdate(); err != nil {
		return err
	}
	b.warnRefusals(runCtx)
	router, err := b.openAPI()
	if err != nil || runCtx.Err() != nil {
		return err
	}
	routerLife := b.lifetimes.Go(serviceLife, "router", router.Run, nil)
	// The framer drops a command sent before the Driver takes commands, and a change
	// committed before the signals writer opens publishes nothing.
	if !b.service.AwaitReady(runCtx, b.lifetimes) {
		return nil
	}
	if err = b.listen(routerLife); err != nil || runCtx.Err() != nil {
		return err
	}
	return b.serve(runCtx, c.ready)
}

// boot holds what one Run of a Core opens.
type boot struct {
	cfg       CoreConfig
	lifetimes *lifetime.Stack
	// closer closes what holds no lifetime, before the lifetimes stop.
	closer xio.MultiCloser
	// update is the update of the data that this start did not commit yet.
	update       *storage.Update
	security     security.Provider
	ca           *cert.Loader
	faults       *fault.Reporter
	clockLease   *channel.ClockLease
	storage      *storage.Layer
	distribution *distribution.Layer
	service      *service.Layer
	listeners    []server.Listener
	presented    []certificate.Listener
	branches     []server.Branch
	cacheDir     string
	workDir      string
	// addresses are the addresses of the listeners, with the ports that they bound.
	addresses  []net.Address
	advertised net.Address
	secretsKey secret.EncryptionKey
	// stopped is true once Stop ended a Core that served clients.
	stopped bool
}

// close closes what b opened, the storage layer last, and returns err with the errors
// of the stop.
func (b *boot) close(ctx context.Context, err error) error {
	b.cfg.Reporter.Stopping()
	err = errors.Combine(err, b.closer.Close())
	stopCtx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	// The Driver has stopped, so its last samples could still cross a link.
	if b.stopped && !b.hasFailed() {
		b.service.Link.Leave()
	}
	// A failed run is the cause of the errors it leads to, so it comes first.
	return errors.Combine(b.lifetimes.Stop(stopCtx), err)
}

// hasFailed reports whether a lifetime of b failed.
func (b *boot) hasFailed() bool {
	select {
	case <-b.lifetimes.Failed():
		return true
	default:
		return false
	}
}

// undo ends an update that the start did not commit: it puts back the data after a
// failure, and leaves that to the next start after a stop. A storage layer that did not
// close stays as it is, and the next start undoes the update.
func (b *boot) undo(ctx context.Context, err error) error {
	if b.update == nil ||
		!b.lifetimes.Closed("storage") ||
		(err == nil && ctx.Err() == nil) {
		return err
	}
	return b.update.Undo(ctx, errors.Combine(err, ctx.Err()))
}

// prepare resolves what the layers need before they open.
func (b *boot) prepare() (err error) {
	b.cfg.L.Zap().
		Sugar().
		Infof("\033[34mSynnax version %s starting\033[0m", b.cfg.Version)
	b.cfg.L.Info(
		"starting synnax node",
		zap.String("version", b.cfg.Version),
		zap.String("commit", version.Commit()),
		zap.Time("build", version.Time()),
	)

	// The first run on a large data folder takes time, so the lines above come first.
	restrictDataDir(b.cfg)
	if *b.cfg.autoCert || !*b.cfg.insecure {
		if err = cmdcert.CheckDir(b.cfg.certFactoryConfig.LoaderConfig); err != nil {
			return err
		}
	}
	if *b.cfg.autoCert {
		if err = cmdcert.GenerateAuto(b.cfg.certFactoryConfig); err != nil {
			return errors.Wrap(err, "failed to generate auto certs")
		}
	}

	// The data stored on the Core is sensitive, so restrict the permission mask.
	DisablePermissionBits()

	b.security, err = security.NewProvider(security.ProviderConfig{
		LoaderConfig: b.cfg.certFactoryConfig.LoaderConfig,
		Insecure:     b.cfg.insecure,
		KeyExchange:  b.cfg.keyExchange,
	})
	if err != nil {
		return errors.Mark(err, validate.ErrValidation)
	}

	if b.cfg.secretsDir != "" {
		if b.cfg.secretsDir, err = filepath.Abs(b.cfg.secretsDir); err != nil {
			return errors.Wrap(err, "failed to resolve secrets folder")
		}
	}

	if err = b.resolveListeners(); err != nil {
		return err
	}
	if !*b.cfg.insecure {
		if b.ca, err = cert.NewLoader(
			b.cfg.certFactoryConfig.LoaderConfig,
		); err != nil {
			return err
		}
	}

	return b.openWorkDir()
}

func (b *boot) resolveListeners() error {
	listeners, err := b.cfg.listeners.Resolve(
		b.security,
		b.cfg.certFactoryConfig,
		*b.cfg.insecure,
		b.cfg.driverEnabled(),
	)
	if err != nil {
		return err
	}
	b.listeners = make([]server.Listener, len(listeners))
	for i, l := range listeners {
		b.listeners[i] = l.Listener
		if l.Source != nil {
			b.presented = append(
				b.presented,
				certificate.Listener{
					Address: address.Address(net.HostPort(l.Address, 0)),
					Source:  l.Source,
				},
			)
		}
	}
	return nil
}

func (b *boot) openWorkDir() error {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return errors.Wrap(err, "failed to resolve cache directory")
	}
	b.cacheDir = filepath.Join(cacheDir, "synnax", "core")
	workDir, closeWorkDir, err := openWorkDir(b.cacheDir)
	if err != nil {
		return errors.Wrapf(err, "failed to resolve working directory")
	}
	b.workDir = workDir
	b.closer = append(b.closer, closeWorkDir)
	b.cfg.L.Info("using working directory", zap.String("dir", workDir))
	return nil
}

// openProfiler opens the profiler with a lifetime in ctx, when the Core has a port for
// it.
func (b *boot) openProfiler(ctx context.Context) error {
	if b.cfg.profilerPort == 0 {
		return nil
	}
	p, err := profiler.Open(ctx, profiler.Config{
		Instrumentation: b.cfg.Child("profiler"),
		Port:            &b.cfg.profilerPort,
	})
	if err != nil {
		return err
	}
	b.lifetimes.Go(ctx, "profiler", p.Run, p.Close)
	return nil
}

func (b *boot) openStorage(ctx context.Context) (err error) {
	b.cfg.Reporter.Step(installation.StepData)
	// The storage and service layers report faults before the status service opens, so
	// the reporter holds them until the service layer binds it.
	b.faults = fault.New(fault.Config{
		Instrumentation: b.cfg.Child("fault"),
		OnDiskFull:      b.cfg.Reporter.DiskFull,
	})
	b.clockLease, err = channel.NewClockLease(channel.ClockLeaseConfig{
		ErrorHandler: b.faults.Handle,
	})
	if err != nil {
		return err
	}
	b.storage, err = storage.OpenLayer(ctx, storage.LayerConfig{
		Instrumentation:      b.cfg.Child("storage"),
		InMemory:             b.cfg.memBacked,
		Dirname:              b.cfg.dataPath,
		Version:              b.cfg.Version,
		UpdateBackupDisabled: b.cfg.updateBackupDisabled,
		ReadsChecked:         b.cfg.readsChecked,
		DiskReserve:          b.cfg.diskReserve,
		CompressionDisabled:  b.cfg.compressionDisabled,
		BackgroundDiskRate:   b.cfg.backgroundDiskRate,
		ErrorHandler:         b.faults.Handle,
		ClearHandler:         b.faults.Clear,
		SpaceHandler: func(telemetry telem.Size, disk storage.DiskSpace) {
			b.cfg.Reporter.Disk(installation.Disk{
				Telemetry: telemetry,
				Free:      disk.Free,
				Size:      disk.Size,
				Reserve:   disk.Reserve,
			})
		},
		ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
			keys, err := b.clockLease.Take(ctx, n)
			return keys.Uint32(), err
		},
	})
	if err != nil {
		return err
	}
	b.update = b.storage.Update
	return nil
}

func (b *boot) openDistribution(ctx context.Context) (err error) {
	advertiseAddress := net.HostPort(b.cfg.listeners.AdvertiseAddress(), 0)
	b.distribution, err = distribution.OpenLayer(ctx, distribution.LayerConfig{
		Instrumentation:  b.cfg.Child("distribution"),
		AdvertiseAddress: address.Address(advertiseAddress),
		Storage:          b.storage,
	})
	return err
}

func (b *boot) openService(ctx context.Context) (err error) {
	b.cfg.Reporter.Step(installation.StepServices)
	b.service, err = service.OpenLayer(ctx, service.LayerConfig{
		Instrumentation:    b.cfg.Child("service"),
		Distribution:       b.distribution,
		Security:           b.security,
		CA:                 b.ca,
		Listeners:          b.presented,
		Storage:            b.storage,
		ErrorHandler:       b.faults.Handle,
		RootCredentials:    b.cfg.rootCredentials,
		RootPasswordFile:   b.cfg.rootPasswordFile(),
		ReportRootPassword: b.reportRootPassword,
		FIPS:               new(lo.FromPtr(b.cfg.fips)),
		WeakPasswordHashes: b.cfg.weakPasswordHashes,
		SessionIdleTimeout: b.cfg.sessionIdleTimeout,
		IdempotencyTTL:     b.cfg.idempotencyTTL,
		APIKeyMaxLifetime:  b.cfg.apiKeyMaxLifetime,
		AuthMethods:        b.cfg.authMethods,
		OIDCProviders:      b.cfg.oidcProviders,
		License: license.ServiceConfig{
			Key:      b.cfg.licenseKey,
			Version:  b.cfg.Version,
			Loopback: new(b.cfg.listeners.Loopback()),
		},
		SecretsKey:             b.secretsKey,
		SecretsKeyResetAllowed: b.cfg.secretsKeyResetAllowed,
		SecretsDir:             b.cfg.secretsDir,
		EmbeddedDriverDisabled: !b.cfg.driverEnabled() || !driver.Bundled(),
	})
	if errors.Is(err, secret.ErrKeyMismatch) {
		err = errors.Wrapf(
			err,
			"if the secrets key is lost, start the Core with --%s",
			FlagResetSecretsKey,
		)
	}
	if err != nil {
		return err
	}
	// The open of the service layer raised the clock counter above each stored key, so
	// no key that the lease gives names stored data. A service takes keys once it
	// starts.
	b.clockLease.Bind(b.distribution.Channel)
	return nil
}

// reportRootPassword prints the root password that an in-memory Core generates. It
// skips the logger, which also writes the log file.
func (b *boot) reportRootPassword(password string) error {
	_, err := fmt.Fprintf(
		b.cfg.Stderr,
		installation.GeneratedPassword+" for %s: %s\n"+
			"The Core keeps its data in memory, so this password is lost when it "+
			"stops. Use --password to set a fixed password.\n",
		b.cfg.rootCredentials.Username,
		password,
	)
	return err
}

// serve opens the Driver and closes ready, as clients can then connect. It returns
// once ctx ends or a component fails.
func (b *boot) serve(ctx context.Context, ready chan<- struct{}) error {
	if err := b.openDriver(ctx); err != nil || ctx.Err() != nil {
		return err
	}
	b.reportAuthority()
	b.cfg.Reporter.Running(lo.Map(
		b.addresses,
		func(a net.Address, i int) installation.Address {
			return installation.Address{
				Host:          a.Host,
				NetworkHost:   b.networkHost(a.Host, b.listeners[i].Loopback),
				Port:          lo.FromPtr(a.Port),
				Secure:        !*b.cfg.insecure,
				Loopback:      b.listeners[i].Loopback,
				PlainLoopback: b.listeners[i].PlainLoopback,
			}
		},
	))
	b.announce()
	b.announceRootPassword()
	close(ready)
	select {
	case <-ctx.Done():
		b.stopped = errors.Is(context.Cause(ctx), errStopped)
	case <-b.lifetimes.Failed():
	}
	return nil
}

// networkHost returns the name of this computer when other computers can connect to a
// listener whose host does not name it, and nil otherwise.
func (b *boot) networkHost(host string, loopback bool) *string {
	if loopback || server.Reachable(host) {
		return nil
	}
	name, err := os.Hostname()
	if err != nil {
		b.cfg.L.Warn(
			"failed to read the name of this computer, so the management tool and "+
				"the Console cannot show it in the address of the Core",
			zap.Error(err),
		)
		return nil
	}
	return &name
}

// reportAuthority reports the CA that signs the certificates of the Core, and logs what
// is wrong with its dates. The Core serves without it, so an error only logs a warning.
func (b *boot) reportAuthority() {
	if b.ca == nil {
		return
	}
	cas, err := b.ca.LoadCAs()
	if err != nil {
		b.cfg.L.Warn(
			"failed to read the certificate authority, so the management tool "+
				"cannot show its code",
			zap.Error(err),
		)
		return
	}
	if len(cas) == 0 {
		return
	}
	authority := installation.NewAuthority(cas[0])
	b.cfg.Reporter.Authority(authority)
	if warning := authority.Warning(time.Now()); warning != "" {
		b.cfg.L.Warn(warning)
	}
}

// startReporters starts the tasks that report on the Core and keep its clock lease,
// each with a lifetime in ctx. They write through the service and storage layers, so
// they stop before those layers close.
func (b *boot) startReporters(ctx context.Context) {
	b.faults.Bind(b.distribution.DB, b.service.Status)
	b.lifetimes.Go(ctx, "fault", b.faults.Run, nil)
	b.lifetimes.Go(ctx, "clock lease", b.clockLease.Run, nil)
	if b.cfg.Reporter == nil {
		return
	}
	b.lifetimes.Go(ctx, "activity", func(ctx context.Context) error {
		return b.service.Activity.Watch(ctx, b.cfg.Reporter.Activities)
	}, nil)
	b.lifetimes.Go(ctx, "setup", func(ctx context.Context) error {
		return b.service.Setup.Watch(ctx, b.cfg.Reporter.Setup)
	}, nil)
}

// warnRefusals logs what the next release refuses. With FIPS mode from --fips or the
// operating system, that includes what FIPS mode refuses. It logs each error, so the
// Core starts in every case.
func (b *boot) warnRefusals(ctx context.Context) {
	fips := security.ResolveFIPSMode(
		b.cfg.Instrumentation,
		b.cfg.fips,
		security.SystemFIPS,
	)
	refusals, err := b.service.Refusals(ctx, b.distribution.DB, fips)
	for _, r := range refusals {
		msg := "the next release will refuse this " + r.Kind
		if fips {
			msg += " in FIPS mode"
		}
		b.cfg.L.Warn(
			msg,
			zap.String("name", r.Name),
			zap.String("reason", r.Reason),
		)
	}
	if err != nil {
		b.cfg.L.Error(
			"failed to check what the next release will refuse",
			zap.Error(err),
		)
	}
}

// commitUpdate commits the update of the data, if this start made one. No client
// reaches the data before the commit, so an undo loses no writes.
func (b *boot) commitUpdate() error {
	if b.update == nil {
		return nil
	}
	if err := b.service.License.CheckUpdate(b.update.From); err != nil {
		return err
	}
	if err := b.update.Commit(); err != nil {
		return err
	}
	b.cfg.L.Info(
		"committed the update",
		zap.String("from", b.update.From),
		zap.String("to", b.update.To),
	)
	b.update = nil
	return nil
}

// openAPI opens the API and its transports, sets the branches of the server, and
// returns the router of the HTTP branch.
func (b *boot) openAPI() (*http.Router, error) {
	errs := api.NewErrorCodec()
	apiLayer, err := api.NewLayer(api.LayerConfig{
		Instrumentation: b.cfg.Child("api"),
		Service:         b.service,
		Distribution:    b.distribution,
		Errors:          errs,
		RootUsername:    b.cfg.rootCredentials.Username,
		Installation:    b.cfg.Installation,
	})
	if err != nil {
		return nil, err
	}

	r, err := http.NewRouter(http.RouterConfig{
		Instrumentation:     b.cfg.Instrumentation,
		Errors:              errs,
		StreamWriteDeadline: b.cfg.slowConsumerTimeout,
		StreamPartSize:      b.cfg.streamPartSize,
	})
	if err != nil {
		return nil, err
	}
	transportLayer, err := transport.NewLayer(transport.LayerConfig{
		Instrumentation: b.cfg.Child("transport"),
		API:             apiLayer,
		Router:          r,
	})
	if err != nil {
		return nil, err
	}

	embeddedConsole, err := console.New()
	if err != nil {
		return nil, err
	}
	releases, err := driver.OpenReleases(b.cfg.DriverReleases, driver.ReleasesConfig{
		Instrumentation: b.cfg.Child("driver.releases"),
		Dirname: filepath.Join(
			lo.Ternary(*b.cfg.memBacked, b.workDir, b.cfg.dataPath),
			driver.ReleasesDirname,
		),
	})
	if err != nil {
		return nil, err
	}
	// The releases close before the server, which waits for the requests in progress.
	b.closer = append(b.closer, releases)
	files := nethttp.NewServeMux()
	files.Handle("GET "+driver.ReleasesPath, releases)
	files.Handle("/", embeddedConsole)
	b.branches = []server.Branch{
		&server.GRPCBranch{Transports: transportLayer.GRPC},
		&server.SecureHTTPBranch{
			Router:     r,
			Fallback:   files,
			HSTSMaxAge: b.cfg.hstsMaxAge,
		},
		server.NewHTTPRedirectBranch(),
	}
	return r, nil
}

// listen opens the server and runs it on a child of ctx. The server is newer than the
// router, so it stops and drains before the streams of the router end.
func (b *boot) listen(ctx context.Context) error {
	b.cfg.Reporter.Step(installation.StepPort)
	connections := b.service.Link.Listener()
	rootServer, err := server.Open(ctx, server.Config{
		Branches:        b.branches,
		Listeners:       b.listeners,
		Connections:     connections,
		Instrumentation: b.cfg.Child("server"),
		Security:        server.SecurityConfig{Insecure: b.cfg.insecure},
	})
	if err != nil {
		return errors.Combine(err, connections.Close())
	}
	b.lifetimes.Go(ctx, "server", rootServer.Run, rootServer.Close)
	b.addresses = rootServer.Addresses()
	b.advertised = b.addresses[b.cfg.listeners.AdvertiseIndex()]
	return nil
}

func (b *boot) openDriver(ctx context.Context) error {
	b.cfg.Reporter.Step(installation.StepDriver)
	connection, err := b.cfg.listeners.DriverConnection(
		b.advertised,
		*b.cfg.insecure,
		b.cfg.certFactoryConfig.LoaderConfig,
	)
	if err != nil {
		return err
	}

	embeddedDriver, err := driver.Open(
		ctx,
		driver.Config{
			Enabled:  new(!*b.cfg.noDriver),
			Insecure: &connection.Insecure,
			License:  b.service.License,

			EnabledIntegrations:  b.cfg.enabledIntegrations,
			DisabledIntegrations: b.cfg.disabledIntegrations,

			Instrumentation:     b.cfg.Child("driver"),
			Address:             connection.Address,
			RackKey:             b.service.Rack.EmbeddedKey,
			Keys:                b.service.APIKey,
			DB:                  b.distribution.DB,
			KeyDirname:          lo.Ternary(*b.cfg.memBacked, "", b.cfg.dataPath),
			SecretsDir:          b.cfg.secretsDir,
			Debug:               b.cfg.debug,
			TrustAnchorsPEM:     connection.TrustAnchorsPEM,
			ParentDirname:       b.workDir,
			BinaryDirname:       filepath.Join(b.cacheDir, "driver"),
			TaskWorkerCount:     b.cfg.taskWorkerCount,
			TaskShutdownTimeout: b.cfg.taskShutdownTimeout,
			TaskPollInterval:    b.cfg.taskPollInterval,
			TaskOpTimeout:       b.cfg.taskOpTimeout,
		},
	)
	if err != nil {
		return err
	}
	b.closer = append(b.closer, embeddedDriver)
	return nil
}

// announce logs the address of the Core, and how to activate a license on a Core that
// has none.
func (b *boot) announce() {
	b.cfg.L.Infof(
		"\033[32mSynnax is running and available at %v \033[0m",
		net.HostPort(b.advertised, 0),
	)
	info := b.service.License.Retrieve()
	if info.State == license.StateOk {
		return
	}
	scheme := "https"
	if *b.cfg.insecure {
		scheme = "http"
	}
	console := scheme + "://" + net.HostPort(b.advertised, 0)
	if len(info.Fingerprint) == 0 {
		b.cfg.L.Warn(fmt.Sprintf(
			"no active license on this Core, and it reports no network hardware "+
				"to bind one to. Ask Synnax Labs for a floating license, then "+
				"activate it in the Console at %s.",
			console,
		))
		return
	}
	hostname, err := os.Hostname()
	if err != nil {
		b.cfg.L.Warn(
			"failed to read the host name for the activation link",
			zap.Error(err),
		)
	}
	b.cfg.L.Warn(fmt.Sprintf(
		"no active license on this Core. To activate it, open the Console at "+
			"%s, or open this link on any computer: %s",
		console,
		info.Fingerprint.ActivationURL(hostname),
	))
}

// announceRootPassword logs who can log in, and which file holds the password, when
// this start generated the root password. It comes last, so a new user sees it.
func (b *boot) announceRootPassword() {
	file := b.cfg.rootPasswordFile()
	if !b.service.RootPasswordGenerated || file == "" {
		return
	}
	b.cfg.L.Infof(
		"\033[32mLog in as %s with the password in the file %s. Change the password "+
			"after the first login, then delete the file.\033[0m",
		b.cfg.rootCredentials.Username,
		file,
	)
}

func openWorkDir(cacheDir string) (string, io.Closer, error) {
	dir := filepath.Join(cacheDir, "workdir", strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(dir, fs.UserRWX); err != nil {
		return "", nil, err
	}
	return dir, xio.CloserFunc(func() error { return os.RemoveAll(dir) }), nil
}
