// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/duration"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start/internal/stdin"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	xsignal "github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Options sets what a Core that the command starts does beyond its flags and config
// file. Only code that builds the command can set them.
type Options struct {
	// WeakPasswordHashes makes each new password hash take the least work its
	// algorithm allows, so specs that start many Cores run fast. A weak hash is easy to
	// crack, so a Core never sets it.
	WeakPasswordHashes bool
	// Service returns the service of the operating system that this process is, or nil
	// when it is none. It is nil on a system where the start command is never a
	// service.
	Service func() (*Service, error)
}

func (o Options) coreConfig() CoreConfig {
	return CoreConfig{weakPasswordHashes: new(o.WeakPasswordHashes)}
}

// NewCmd returns the command that starts a Synnax Core.
func NewCmd(opts Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "start",
		Short:   "Starts a Synnax Core",
		Long:    "Starts a Synnax Core using the data directory specified by the --data flag, and listening on the address specified by the --listen flag.",
		Example: "synnax start --listen localhost:9091 --data /mnt/ssd1 --insecure",
		Args:    cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			return viper.BindPFlags(cmd.Flags())
		},
		RunE: func(cmd *cobra.Command, _ []string) error { return start(cmd, opts) },
	}
	AddFlags(cmd)
	return cmd
}

// start is the entrypoint for starting a Synnax Core. It handles stop requests and
// delegates to Core.Run for the actual startup. It logs the error that ends the Core,
// writes it to stderr as one line for a supervising process to read, and returns it.
func start(cmd *cobra.Command, opts Options) error {
	err := run(cmd, opts)
	if err != nil {
		if _, wErr := fmt.Fprintln(cmd.ErrOrStderr(), err); wErr != nil {
			return errors.Combine(err, wErr)
		}
	}
	return err
}

// stopCore stops core, then exits at once if signalsToForce more stop signals
// arrive on sigC before the shutdown completes.
func stopCore(
	ins alamos.Instrumentation,
	core *Core,
	forceCtx xsignal.Context,
	sigC <-chan os.Signal,
	signalsToForce int,
) {
	ins.L.Info(
		"\033[33mSynnax is shutting down. Press Ctrl+C again to exit now.\033[0m",
	)
	core.Stop()
	forceCtx.Go(func(ctx context.Context) error {
		for range signalsToForce {
			select {
			case <-sigC:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		ins.L.Fatal("received a second stop signal, exiting before shutdown completes")
		return nil
	}, xsignal.WithKey("force_exit"))
}

func run(cmd *cobra.Command, opts Options) (err error) {
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var (
		service    *Service
		serviceErr error
		log        installation.LogBuffer
		copies     []io.Writer
	)
	if opts.Service != nil {
		service, serviceErr = opts.Service()
	}
	if service != nil && viper.GetString(instrumentation.FlagLogFilePath) == "" {
		copies = append(copies, &log)
	}
	ins, closeLog, err := instrumentation.Configure(copies...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, closeLog()) }()
	if serviceErr != nil {
		ins.L.Warn("failed to look for the service of the Core", zap.Error(serviceErr))
	}
	cfg, restarts := opts.coreConfig(), NewRestarts()
	if service != nil {
		hosted, err := service.hosted(ins, &log, restarts)
		if err != nil {
			ins.L.Warn("clients cannot see the service of the Core", zap.Error(err))
		} else {
			cfg = cfg.Override(hosted)
		}
	}
	return serve(cmd.Context(), ins, cfg, restarts)
}

// watchStdin returns a channel that gets a value when stdin asks the Core to stop, with
// a keyword in place of Ctrl+C. A read from stdin cannot be interrupted, so its
// goroutine stays until the program exits.
func watchStdin() <-chan struct{} {
	c := make(chan struct{}, 1)
	go stdin.Watch(os.Stdin, viper.GetBool(FlagStopOnStdinClose), func() {
		select {
		case c <- struct{}{}:
		default:
		}
	})
	return c
}

// serve runs a Core with overrides that logs to ins until it fails, a person stops it,
// or restarts gets a request.
func serve(
	ctx context.Context,
	ins alamos.Instrumentation,
	overrides CoreConfig,
	restarts Restarts,
) error {
	// sigC holds two signals, so a second signal sent right after the first is kept.
	sigC := make(chan os.Signal, 2)
	signal.Notify(sigC, os.Interrupt, syscall.SIGTERM)

	sCtx, cancel := xsignal.WithCancel(
		ctx,
		xsignal.WithInstrumentation(ins),
	)
	defer cancel()

	stdinC := watchStdin()

	cfg, err := GetCoreConfigFromViper(ins, defaultServiceConfigPath)
	if err != nil {
		ins.L.Error("invalid configuration", zap.Error(err))
		return err
	}
	core, err := New(cfg, overrides)
	if err != nil {
		ins.L.Error("invalid configuration", zap.Error(err))
		return err
	}

	sCtx.Go(core.Run, xsignal.WithKey("start"), xsignal.RecoverWithErrOnPanic())

	forceCtx, forceCancel := xsignal.Isolated(xsignal.WithInstrumentation(ins))
	forceExit := xsignal.NewHardShutdown(forceCtx, forceCancel)

	restart := false
	select {
	case <-restarts:
		restart = true
		stopCore(ins, core, forceCtx, sigC, 1)
	case <-sigC:
		stopCore(ins, core, forceCtx, sigC, 1)
	case <-stdinC:
		// Stdin requests never count toward a forced exit: the Desktop supervisor
		// sends the stop keyword, then closes stdin.
		stopCore(ins, core, forceCtx, sigC, 2)
	case <-sCtx.Stopped():
	}

	err = sCtx.Wait()
	if fErr := forceExit.Close(); fErr != nil {
		ins.L.Fatal("failed to stop the force exit routine", zap.Error(fErr))
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		ins.L.Zap().Sugar().Errorf(
			"\033[31mSynnax has encountered an error and is shutting down: %v\033[0m",
			err,
		)
		return err
	}
	ins.L.Info("\033[34mSynnax has shut down\033[0m")
	if restart {
		return ErrRestart
	}
	return nil
}

// readLicenseKey returns the trimmed license key from the key flag, or the trimmed
// contents of the file the path flag names when the key flag is empty.
func readLicenseKey(v *viper.Viper) (string, error) {
	if key := strings.TrimSpace(v.GetString(FlagLicenseKey)); key != "" {
		return key, nil
	}
	path := v.GetString(FlagLicenseFile)
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", errors.Wrapf(err, "failed to read the --%s file", FlagLicenseFile)
	}
	return strings.TrimSpace(string(encoding.TrimBOM(b))), nil
}

// GetCoreConfigFromViper builds a CoreConfig from the current viper configuration over
// the defaults. This is used by the Windows service to start the Core with the config
// loaded from a YAML file. serviceConfigPath is the config file of the Core service,
// or an empty string for none.
func GetCoreConfigFromViper(
	ins alamos.Instrumentation,
	serviceConfigPath string,
) (CoreConfig, error) {
	return coreConfig(ins, viper.GetViper(), serviceConfigPath)
}

func coreConfig(
	ins alamos.Instrumentation,
	v *viper.Viper,
	serviceConfigPath string,
) (CoreConfig, error) {
	factoryCfg := cert.BuildCertFactoryConfig(v, ins)
	listeners, err := listener.Parse(v)
	if err != nil {
		return CoreConfig{}, errors.Mark(err, validate.ErrValidation)
	}
	factoryCfg.Hosts = lo.Map(
		listeners,
		func(l listener.Config, _ int) string { return l.Address.Host },
	)
	licenseKey, err := readLicenseKey(v)
	if err != nil {
		return CoreConfig{}, errors.Mark(err, validate.ErrValidation)
	}
	secretsKey, err := secretsKeyFromViper(v)
	if err != nil {
		return CoreConfig{}, err
	}
	cfg := configFromFlags(ins, v)
	if err = setDurations(&cfg, v); err != nil {
		return CoreConfig{}, err
	}
	if cfg.taskWorkerCount, err = taskWorkerCountFromViper(v); err != nil {
		return CoreConfig{}, err
	}
	if cfg.oidcProviders, err = parseOIDCProviders(v); err != nil {
		return CoreConfig{}, err
	}
	if v.GetBool(FlagDisableChannelNameValidation) {
		return CoreConfig{}, errDisableChannelNameValidation
	}
	if cfg.fips, err = fipsFromViper(ins, v, serviceConfigPath); err != nil {
		return CoreConfig{}, err
	}
	cfg.serviceConfigPath = serviceConfigPath
	cfg.licenseKey = licenseKey
	cfg.listeners = listeners
	cfg.certFactoryConfig = factoryCfg
	cfg.secretsKey = secretsKey
	// The default depends on the size of the disk, so only a set flag counts.
	if v.IsSet(FlagDiskReserve) {
		cfg.diskReserve = new(
			telem.Size(v.GetInt64(FlagDiskReserve)) * telem.Megabyte,
		)
	}
	// The config file of a service has no line for the default.
	if v.IsSet(FlagBackgroundDiskRate) {
		cfg.backgroundDiskRate = new(
			telem.Size(v.GetInt64(FlagBackgroundDiskRate)) * telem.Megabyte,
		)
	}
	return defaultCoreConfig().Override(cfg), nil
}

// Check returns the error of a Core that starts with the settings in v, as far as it
// comes before the Core opens its data, its license, and its ports. The certificates
// are in certs, and Check makes those there that the Core makes. A setting that is not
// in v has the default of its flag.
func Check(v *viper.Viper, certs fs.FS) error {
	var cmd cobra.Command
	AddFlags(&cmd)
	if err := v.BindPFlags(cmd.Flags()); err != nil {
		return err
	}
	cfg, err := coreConfig(alamos.Instrumentation{}, v, "")
	if err != nil {
		return err
	}
	cfg.certFactoryConfig.FS = certs
	core, err := New(cfg)
	if err != nil {
		return err
	}
	_, _, err = core.cfg.openSecurity()
	return err
}

// errDisableChannelNameValidation is returned when the hidden flag, its environment
// variable, or a config file turns the checks of channel names off.
var errDisableChannelNameValidation = errors.Wrapf(
	validate.ErrValidation,
	"--%s is not supported. A channel name can hold spaces, dashes, and other "+
		"special characters without it. Remove the flag, the "+
		"SYNNAX_DISABLE_CHANNEL_NAME_VALIDATION environment variable, or the entry in "+
		"the config file",
	FlagDisableChannelNameValidation,
)

// configFromFlags returns a CoreConfig with each setting that viper holds as a plain
// value, which needs no parsing.
func configFromFlags(ins alamos.Instrumentation, v *viper.Viper) CoreConfig {
	return CoreConfig{
		Instrumentation: ins,
		insecure:        new(v.GetBool(FlagInsecure)),
		debug:           new(v.GetBool(instrumentation.FlagDebug)),
		autoCert:        new(v.GetBool(cert.FlagAutoCert)),
		memBacked:       new(v.GetBool(FlagMem)),
		dataPath:        v.GetString(FlagData),
		secretsKeyFile:  v.GetString(FlagSecretsKeyFile),
		secretsDir:      v.GetString(FlagSecretsDir),
		streamPartSize:  v.GetInt(FlagStreamPartSize),
		rootCredentials: auth.Credentials{
			Username: v.GetString(FlagUsername),
			Password: v.GetString(FlagPassword),
		},
		noDriver:               new(v.GetBool(FlagNoDriver)),
		updateBackupDisabled:   new(v.GetBool(FlagNoUpdateBackup)),
		secretsKeyResetAllowed: v.GetBool(FlagResetSecretsKey),
		readsChecked:           new(v.GetBool(FlagCheckReads)),
		compressionDisabled:    new(v.GetBool(FlagNoCompression)),
		enabledIntegrations:    v.GetStringSlice(FlagEnableIntegrations),
		disabledIntegrations:   v.GetStringSlice(FlagDisableIntegrations),
		authMethods:            authMethodsFromViper(v),
		keyExchange:            security.KeyExchange(v.GetString(flagKeyExchange)),
	}
}

// secretsKeyFromViper returns the parsed secrets key flag, or a zero key when it is
// empty.
func secretsKeyFromViper(v *viper.Viper) (secret.EncryptionKey, error) {
	text := v.GetString(FlagSecretsKey)
	if text == "" {
		return secret.EncryptionKey{}, nil
	}
	key, err := secret.ParseEncryptionKey(text)
	if err != nil {
		return key, errors.Wrapf(err, "invalid --%s", FlagSecretsKey)
	}
	return key, nil
}

// setDurations sets each duration of cfg to the value of its flag.
func setDurations(cfg *CoreConfig, v *viper.Viper) error {
	for _, d := range []struct {
		flag string
		dst  *time.Duration
	}{
		{FlagSlowConsumerTimeout, &cfg.slowConsumerTimeout},
		{FlagSessionIdleTimeout, &cfg.sessionIdleTimeout},
		{FlagIdempotencyTTL, &cfg.idempotencyTTL},
		{FlagKeyMaxLifetime, &cfg.apiKeyMaxLifetime},
		{FlagTaskOpTimeout, &cfg.taskOpTimeout},
		{FlagTaskPollInterval, &cfg.taskPollInterval},
		{FlagTaskShutdownTimeout, &cfg.taskShutdownTimeout},
	} {
		value, err := duration.Parse(v.GetString(d.flag))
		if err != nil {
			return errors.Wrapf(err, "invalid --%s", d.flag)
		}
		*d.dst = value
	}
	return nil
}

// taskWorkerCountFromViper returns the task worker count flag, which must fit in a
// uint8.
func taskWorkerCountFromViper(v *viper.Viper) (uint8, error) {
	taskWorkerCount := v.GetInt(FlagTaskWorkerCount)
	if taskWorkerCount < 0 || taskWorkerCount > math.MaxUint8 {
		return 0, errors.Wrapf(
			validate.ErrValidation,
			"--%s %d is out of range",
			FlagTaskWorkerCount,
			taskWorkerCount,
		)
	}
	return uint8(taskWorkerCount), nil
}

func parseOIDCProviders(v *viper.Viper) ([]oidc.Provider, error) {
	raw := v.Get(FlagOIDCProviders)
	if raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"%s must be a list",
			FlagOIDCProviders,
		)
	}
	providers := make([]oidc.Provider, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"%s[%d] must be an object",
				FlagOIDCProviders,
				i,
			)
		}
		var p oidc.Provider
		for key, value := range m {
			field := fmt.Sprintf("%s[%d].%s", FlagOIDCProviders, i, key)
			var err error
			switch key {
			case "name":
				p.Name, err = asType[string](field, value)
			case "issuer":
				p.Issuer, err = asType[string](field, value)
			case "client-id":
				p.ClientID, err = asType[string](field, value)
			case "client-secret":
				p.ClientSecret, err = asType[string](field, value)
			case "user-creation-disabled":
				p.UserCreationDisabled, err = asType[bool](field, value)
			case "pictures-disabled":
				p.PicturesDisabled, err = asType[bool](field, value)
			default:
				err = errors.Wrapf(validate.ErrValidation, "%s is not a setting", field)
			}
			if err != nil {
				return nil, err
			}
		}
		providers[i] = p
	}
	return providers, nil
}

func asType[T any](field string, v any) (T, error) {
	t, ok := v.(T)
	if !ok {
		var zero T
		return zero, errors.Wrapf(
			validate.ErrValidation,
			"%s must be a %T, not %T",
			field,
			zero,
			v,
		)
	}
	return t, nil
}

// authMethodsFromViper returns nil when the setting is unset, so the default applies,
// and keeps an explicit empty list so that validation rejects it.
func authMethodsFromViper(v *viper.Viper) []auth.Method {
	if !v.IsSet(FlagAuthMethods) {
		return nil
	}
	return lo.Map(
		v.GetStringSlice(FlagAuthMethods),
		func(m string, _ int) auth.Method { return auth.Method(m) },
	)
}
