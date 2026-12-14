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
	"runtime"
	"strconv"
	"strings"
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
	v := validate.New("core.config")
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

// checkIntegrations refuses each value of field that names no rack integration, or an
// integration that the embedded Driver does not run on this platform.
func checkIntegrations(v *validate.Validator, field string, values []string) {
	runs := driver.Integrations(runtime.GOOS)
	for _, i := range values {
		if !rack.Integration(i).IsValid() {
			v.Ternaryf(
				field,
				true,
				"unknown integration %q, must be one of %s",
				i,
				strings.Join(lo.Map(
					rack.IntegrationValues(),
					func(i rack.Integration, _ int) string { return string(i) },
				), ", "),
			)
			continue
		}
		v.Ternaryf(
			field,
			!lo.Contains(runs, i),
			"the embedded Driver does not support the %q integration on %s, "+
				"must be one of %s",
			i,
			runtime.GOOS,
			strings.Join(runs, ", "),
		)
	}
}

func (c CoreConfig) Override(other CoreConfig) CoreConfig {
	return CoreConfig{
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

// BootupCore contains the most important Core startup logic. It does and should not
// read any variables from viper, and instead should be called with  fully configured
// CoreConfigs.
//
// The Core opens under stop and runs until stop ends or a component fails. It then
// closes its components, and stops the storage layer last. The lifetime of the storage
// layer derives from root, so it outlives stop.
func BootupCore(
	root context.Context,
	stop context.Context,
	onServerStarted chan struct{},
	cfgs ...CoreConfig,
) (err error) {
	cfg, err := config.New(defaultCoreConfig(), cfgs...)
	if err != nil {
		return err
	}

	if *cfg.autoCert {
		if err = cmdcert.GenerateAuto(cfg.certFactoryConfig); err != nil {
			return errors.Wrap(err, "failed to generate auto certs")
		}
	}

	vsn := version.Get()

	cfg.L.Zap().Sugar().Infof("\033[34mSynnax version %s starting\033[0m", vsn)
	cfg.L.Info(
		"starting synnax node",
		zap.String("version", vsn),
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
		return stop.Err() == nil
	}
	defer func() {
		err = errors.Combine(err, closer.Close())
		ctx, cancel := context.WithTimeout(root, stopTimeout)
		defer cancel()
		stopErr := lifetimes.Stop(ctx)
		// A failed run is the cause of the errors it leads to, so it comes first.
		err = errors.Combine(stopErr, err)
		// A storage layer that did not close stays as it is, and the next start undoes
		// the update.
		if update != nil &&
			lifetimes.Closed("storage") &&
			(err != nil || stop.Err() != nil) {
			err = update.Undo(stop, errors.Combine(err, stop.Err()))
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
	storageLayer, err := storage.OpenLayer(stop, storage.LayerConfig{
		Instrumentation:      cfg.Child("storage"),
		InMemory:             cfg.memBacked,
		Dirname:              cfg.dataPath,
		Version:              vsn,
		UpdateBackupDisabled: cfg.updateBackupDisabled,
		ErrorHandler:         faults.Handle,
	})
	if err == nil {
		update = storageLayer.Update
		storageLife = lifetimes.Go(
			root,
			"storage",
			storageLayer.Run,
			storageLayer.Close,
		)
	}
	if !ok(err, nil) {
		return err
	}

	distributionLayer, err := distribution.OpenLayer(stop, distribution.LayerConfig{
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

	serviceLayer, err := service.OpenLayer(stop, service.LayerConfig{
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
			Version:  version.Get(),
			Loopback: new(cfg.listeners.Loopback()),
		},
		ValidateChannelNames:   cfg.validateChannelNames,
		SecretsKey:             secretsKey,
		SecretsDir:             cfg.secretsDir,
		EmbeddedDriverDisabled: !cfg.driverEnabled() || !driver.Bundled(),
	})
	var serviceLife context.Context
	if err == nil {
		serviceLife = lifetimes.Go(
			distributionLife,
			"service",
			serviceLayer.Run,
			serviceLayer.Close,
		)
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
	})
	if !ok(err, nil) {
		return err
	}

	var r *http.Router
	// stop ends when shutdown starts, before the server drains in-flight requests.
	if r, err = http.NewRouter(context.WithoutCancel(stop), http.RouterConfig{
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
		stop,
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
		stop,
		driver.Config{
			Enabled:  new(!*cfg.noDriver),
			Insecure: cfg.insecure,
			License:  serviceLayer.License,
			Integrations: parseIntegrations(
				cfg.enabledIntegrations,
				cfg.disabledIntegrations,
			),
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

	if onServerStarted != nil {
		onServerStarted <- struct{}{}
	}
	select {
	case <-stop.Done():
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

func parseIntegrations(enabled, disabled []string) []string {
	if len(enabled) > 0 {
		return lo.Uniq(enabled)
	}
	return lo.Filter(
		driver.Integrations(runtime.GOOS),
		func(integration string, _ int) bool {
			return !lo.Contains(disabled, integration)
		},
	)
}
