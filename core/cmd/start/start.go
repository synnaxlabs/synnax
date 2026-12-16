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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter/http"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/console"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/driver"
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
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type CoreConfig struct {
	// Version is the version that the Core updates its data to, and that it checks its
	// license against.
	//
	// [OPTIONAL] - Defaults to version.Get()
	Version              string
	insecure             *bool
	fips                 *bool
	weakPasswordHashes   *bool
	debug                *bool
	autoCert             *bool
	validateChannelNames *bool
	memBacked            *bool
	noDriver             *bool
	updateBackupDisabled *bool
	alamos.Instrumentation
	dataPath             string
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
	sessionIdleTimeout   time.Duration
	idempotencyTTL       time.Duration
	apiKeyMaxLifetime    time.Duration
	taskWorkerCount      uint8
	secretsKey           secret.EncryptionKey
}

var _ config.Config[CoreConfig] = CoreConfig{}

func defaultCoreConfig() CoreConfig {
	return CoreConfig{
		Version:            version.Get(),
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

// DriverTrustAnchors returns the PEM certificates the embedded Driver verifies the
// Core against: the Core CA and the node certificate. It returns nil in insecure mode.
func DriverTrustAnchors(insecure bool, lc cert.LoaderConfig) ([]byte, error) {
	if insecure {
		return nil, nil
	}
	l, err := cert.NewLoader(lc)
	if err != nil {
		return nil, err
	}
	return l.TrustAnchorsPEM()
}

func (c CoreConfig) Validate() error {
	v := validate.New()
	v.NotNil("insecure", c.insecure)
	v.NotNil("fips", c.fips)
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
	v.NotNil("no_driver", c.noDriver)
	v.NotNil("update_backup_disabled", c.updateBackupDisabled)
	v.NotEmptySlice("auth_methods", c.authMethods)
	for _, m := range c.authMethods {
		v.Ternaryf("auth_methods", !m.IsValid(), "unknown method %q", m)
	}
	v.Ternary(
		"auth_methods",
		c.driverEnabled() && !lo.Contains(c.authMethods, auth.MethodAPIKey),
		"must include api_key while the embedded Driver is on",
	)
	v.Exec(c.rootCredentials.Validate)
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
	v.NotNil("validate_channel_names", c.validateChannelNames)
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
		Instrumentation: override.Zero(c.Instrumentation, other.Instrumentation),
		insecure:        override.Nil(c.insecure, other.insecure),
		fips:            override.Nil(c.fips, other.fips),
		debug:           override.Nil(c.debug, other.debug),
		autoCert:        override.Nil(c.autoCert, other.autoCert),
		licenseKey:      override.String(c.licenseKey, other.licenseKey),
		memBacked:       override.Nil(c.memBacked, other.memBacked),
		listeners:       override.Slice(c.listeners, other.listeners),
		dataPath:        override.String(c.dataPath, other.dataPath),
		secretsKey: override.If(
			c.secretsKey,
			other.secretsKey,
			other.secretsKey != secret.EncryptionKey{},
		),
		secretsKeyFile: override.String(c.secretsKeyFile, other.secretsKeyFile),
		secretsDir:     override.String(c.secretsDir, other.secretsDir),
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
		noDriver: override.Nil(c.noDriver, other.noDriver),
		updateBackupDisabled: override.Nil(
			c.updateBackupDisabled,
			other.updateBackupDisabled,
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
		validateChannelNames: override.Nil(
			c.validateChannelNames,
			other.validateChannelNames,
		),
		keyExchange: override.String(c.keyExchange, other.keyExchange),
		weakPasswordHashes: override.Nil(
			c.weakPasswordHashes,
			other.weakPasswordHashes,
		),
	}
}

const secretsKeyFilename = "secrets.key"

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
		filepath.Join(c.dataPath, secretsKeyFilename),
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
// came before the Core committed an update of its data. Run then puts the data back,
// and the next start updates it again. A second Run returns an error.
func (c *Core) Run(ctx context.Context) (err error) {
	// The components open on runCtx, so that Stop ends a slow start. Their lifetimes
	// nest in ctx, which outlives Stop.
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err = c.begin(stop); err != nil {
		return err
	}
	defer c.guard.End()
	cfg := c.cfg

	if *cfg.autoCert {
		if err = cmdcert.GenerateAuto(cfg.certFactoryConfig); err != nil {
			return errors.Wrap(err, "failed to generate auto certs")
		}
	}

	cfg.L.Zap().Sugar().Infof("\033[34mSynnax version %s starting\033[0m", cfg.Version)
	cfg.L.Info(
		"starting synnax node",
		zap.String("version", cfg.Version),
		zap.String("commit", version.Commit()),
		zap.Time("build", version.Time()),
	)

	// The data stored on the Core is sensitive, so restrict the permission mask.
	DisablePermissionBits()

	var (
		closer xio.MultiCloser
		// update is the update of the data that this start did not commit yet.
		update    *storage.Update
		lifetimes = lifetime.NewStack()
	)
	ok := func(err error, c io.Closer) bool {
		if err != nil {
			return false
		}
		if c != nil {
			closer = append(closer, c)
		}
		return runCtx.Err() == nil
	}
	defer func() {
		err = errors.Combine(err, closer.Close())
		stopCtx, cancel := context.WithTimeout(ctx, stopTimeout)
		defer cancel()
		stopErr := lifetimes.Stop(stopCtx)
		// A failed run is the cause of the errors it leads to, so it comes first.
		err = errors.Combine(stopErr, err)
		// A storage layer that did not close stays as it is, and the next start undoes
		// the update.
		if update != nil &&
			lifetimes.Closed("storage") &&
			(err != nil || runCtx.Err() != nil) {
			// An ended runCtx tells Undo that the update did not fail.
			err = update.Undo(runCtx, errors.Combine(err, runCtx.Err()))
		}
	}()

	securityProvider, err := security.NewProvider(security.ProviderConfig{
		LoaderConfig: cfg.certFactoryConfig.LoaderConfig,
		Insecure:     cfg.insecure,
		KeyExchange:  cfg.keyExchange,
	})
	if !ok(err, nil) {
		return errors.Mark(err, validate.ErrValidation)
	}

	if cfg.secretsDir != "" {
		if cfg.secretsDir, err = filepath.Abs(cfg.secretsDir); !ok(err, nil) {
			return errors.Wrap(err, "failed to resolve secrets folder")
		}
	}

	listeners, err := cfg.listeners.Resolve(
		securityProvider,
		cfg.certFactoryConfig,
		*cfg.insecure,
		cfg.driverEnabled(),
	)
	if !ok(err, nil) {
		return err
	}
	serverListeners := make([]server.Listener, len(listeners))
	var presented []certificate.Listener
	for i, l := range listeners {
		serverListeners[i] = l.Listener
		if l.Source != nil {
			presented = append(
				presented,
				certificate.Listener{Address: l.Address, Source: l.Source},
			)
		}
	}
	var ca *cert.Loader
	if !*cfg.insecure {
		if ca, err = cert.NewLoader(cfg.certFactoryConfig.LoaderConfig); !ok(err, nil) {
			return err
		}
	}

	cacheDir, err := os.UserCacheDir()
	if !ok(err, nil) {
		return errors.Wrap(err, "failed to resolve cache directory")
	}
	cacheDir = filepath.Join(cacheDir, "synnax", "core")
	workDir, closeWorkDir, err := openWorkDir(cacheDir)
	if !ok(err, closeWorkDir) {
		return errors.Wrapf(err, "failed to resolve working directory")
	}
	cfg.L.Info("using working directory", zap.String("dir", workDir))

	// The storage and service layers report faults before the status service opens, so
	// the reporter holds them until the service layer binds it.
	faults := fault.New(fault.Config{Instrumentation: cfg.Child("fault")})
	var storageLife context.Context
	storageLayer, err := storage.OpenLayer(runCtx, storage.LayerConfig{
		Instrumentation:      cfg.Child("storage"),
		InMemory:             cfg.memBacked,
		Dirname:              cfg.dataPath,
		Version:              cfg.Version,
		UpdateBackupDisabled: cfg.updateBackupDisabled,
		ErrorHandler:         faults.Handle,
	})
	if err == nil {
		update = storageLayer.Update
		storageLife = lifetimes.Go(
			ctx,
			"storage",
			storageLayer.Run,
			storageLayer.Close,
		)
	}
	if !ok(err, nil) {
		return err
	}

	distributionLayer, err := distribution.OpenLayer(runCtx, distribution.LayerConfig{
		Instrumentation:  cfg.Child("distribution"),
		AdvertiseAddress: cfg.listeners.AdvertiseAddress(),
		Storage:          storageLayer,
	})
	var distributionLife context.Context
	if err == nil {
		distributionLife = lifetimes.Go(
			storageLife,
			"distribution",
			distributionLayer.Run,
			distributionLayer.Close,
		)
	}
	if !ok(err, nil) {
		return err
	}

	secretsKey, err := cfg.resolveSecretsKey()
	if !ok(err, nil) {
		return err
	}

	serviceLayer, err := service.OpenLayer(runCtx, service.LayerConfig{
		Instrumentation:    cfg.Child("service"),
		Distribution:       distributionLayer,
		Security:           securityProvider,
		CA:                 ca,
		Listeners:          presented,
		Storage:            storageLayer,
		ErrorHandler:       faults.Handle,
		RootCredentials:    cfg.rootCredentials,
		FIPS:               cfg.fips,
		WeakPasswordHashes: cfg.weakPasswordHashes,
		SessionIdleTimeout: cfg.sessionIdleTimeout,
		IdempotencyTTL:     cfg.idempotencyTTL,
		APIKeyMaxLifetime:  cfg.apiKeyMaxLifetime,
		AuthMethods:        cfg.authMethods,
		OIDCProviders:      cfg.oidcProviders,
		License: license.ServiceConfig{
			Key:      cfg.licenseKey,
			Version:  cfg.Version,
			Loopback: new(cfg.listeners.Loopback()),
		},
		ValidateChannelNames:   cfg.validateChannelNames,
		SecretsKey:             secretsKey,
		SecretsDir:             cfg.secretsDir,
		EmbeddedDriverDisabled: !cfg.driverEnabled() || !driver.Bundled(),
	})
	var serviceLife context.Context
	if err == nil {
		serviceLife = serviceLayer.Start(distributionLife, lifetimes)
	}
	if !ok(err, nil) {
		return err
	}
	faults.Bind(distributionLayer.DB, serviceLayer.Status)
	// The reporter writes through the service and storage layers, so it stops before
	// they close.
	lifetimes.Go(serviceLife, "fault", faults.Run, nil)

	// No client reaches the data before the commit, so an undo loses no writes.
	if update != nil {
		if err = serviceLayer.License.CheckUpdate(update.From); err != nil {
			return err
		}
		if err = update.Commit(); err != nil {
			return err
		}
		cfg.L.Info(
			"committed the update",
			zap.String("from", update.From),
			zap.String("to", update.To),
		)
		update = nil
	}

	errs := api.NewErrorCodec()
	apiLayer, err := api.NewLayer(api.LayerConfig{
		Instrumentation: cfg.Child("api"),
		Service:         serviceLayer,
		Distribution:    distributionLayer,
		Errors:          errs,
		RootUsername:    cfg.rootCredentials.Username,
	})
	if !ok(err, nil) {
		return err
	}

	var r *http.Router
	// runCtx ends when shutdown starts, before the server drains in-flight requests.
	if r, err = http.NewRouter(context.WithoutCancel(runCtx), http.RouterConfig{
		Instrumentation:     cfg.Instrumentation,
		Errors:              errs,
		StreamWriteDeadline: cfg.slowConsumerTimeout,
		StreamPartSize:      cfg.streamPartSize,
	}); !ok(err, nil) {
		return err
	}
	transportLayer, err := transport.NewLayer(transport.LayerConfig{
		Instrumentation: cfg.Child("transport"),
		API:             apiLayer,
		Router:          r,
	})
	if !ok(err, nil) {
		return err
	}

	var embeddedConsole *console.Console
	if embeddedConsole, err = console.New(
		console.Config{Insecure: cfg.insecure},
	); !ok(err, nil) {
		return err
	}

	// The framer drops a command sent before the Driver takes commands, and a change
	// committed before the signals writer opens publishes nothing.
	if !lifetimes.Await(
		runCtx,
		serviceLayer.Driver.Ready(),
		serviceLayer.Signals.Ready(),
	) {
		return nil
	}
	rootServer, err := server.Serve(
		server.Config{
			Branches: []server.Branch{
				&server.GRPCBranch{Transports: transportLayer.GRPC},
				&server.SecureHTTPBranch{Router: r, Fallback: embeddedConsole},
				server.NewHTTPRedirectBranch(),
			},
			Debug:           cfg.debug,
			Listeners:       serverListeners,
			Instrumentation: cfg.Child("server"),
			Security:        server.SecurityConfig{Insecure: cfg.insecure},
		},
	)
	if !ok(err, rootServer) {
		return err
	}
	advertised := rootServer.Addresses()[cfg.listeners.AdvertiseIndex()]

	// The embedded Driver dials the advertised listener, which does not always serve
	// the node certificate.
	driverTrustAnchors, err := DriverTrustAnchors(
		*cfg.insecure,
		cfg.certFactoryConfig.LoaderConfig,
	)
	if !ok(err, nil) {
		return err
	}

	licenseInfo := serviceLayer.License.Retrieve()
	covered := licenseInfo.State == license.StateOk
	if embeddedDriver, err := driver.Open(
		runCtx,
		driver.Config{
			Enabled:  new(!*cfg.noDriver),
			Insecure: cfg.insecure,
			License:  serviceLayer.License,

			EnabledIntegrations:  cfg.enabledIntegrations,
			DisabledIntegrations: cfg.disabledIntegrations,

			Instrumentation:     cfg.Child("driver"),
			Address:             advertised,
			RackKey:             serviceLayer.Rack.EmbeddedKey,
			Keys:                serviceLayer.APIKey,
			DB:                  distributionLayer.DB,
			KeyDirname:          lo.Ternary(*cfg.memBacked, "", cfg.dataPath),
			SecretsDir:          cfg.secretsDir,
			Debug:               cfg.debug,
			TrustAnchorsPEM:     driverTrustAnchors,
			ParentDirname:       workDir,
			BinaryDirname:       filepath.Join(cacheDir, "driver"),
			TaskWorkerCount:     cfg.taskWorkerCount,
			TaskShutdownTimeout: cfg.taskShutdownTimeout,
			TaskPollInterval:    cfg.taskPollInterval,
			TaskOpTimeout:       cfg.taskOpTimeout,
		},
	); !ok(err, embeddedDriver) {
		return err
	}

	cfg.L.Infof(
		"\033[32mSynnax is running and available at %v \033[0m",
		advertised,
	)
	if !covered {
		scheme := "https"
		if *cfg.insecure {
			scheme = "http"
		}
		console := scheme + "://" + string(advertised)
		if len(licenseInfo.Fingerprint) == 0 {
			cfg.L.Warn(fmt.Sprintf(
				"no active license on this Core, and it reports no network hardware "+
					"to bind one to. Ask Synnax Labs for a floating license, then "+
					"activate it in the Console at %s.",
				console,
			))
		} else {
			hostname, err := os.Hostname()
			if err != nil {
				cfg.L.Warn(
					"failed to read the host name for the activation link",
					zap.Error(err),
				)
			}
			cfg.L.Warn(fmt.Sprintf(
				"no active license on this Core. To activate it, open the Console at "+
					"%s, or open this link on any computer: %s",
				console,
				licenseInfo.Fingerprint.ActivationURL(hostname),
			))
		}
	}

	close(c.ready)
	select {
	case <-runCtx.Done():
	case <-lifetimes.Failed():
	}
	return nil
}

func openWorkDir(cacheDir string) (string, io.Closer, error) {
	dir := filepath.Join(cacheDir, "workdir", strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(dir, fs.UserRWX); err != nil {
		return "", nil, err
	}
	return dir, xio.CloserFunc(func() error { return os.RemoveAll(dir) }), nil
}
