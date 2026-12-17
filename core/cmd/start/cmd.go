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
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	xsignal "github.com/synnaxlabs/x/signal"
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

func run(cmd *cobra.Command, opts Options) error {
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	ins := instrumentation.Configure()

	// sigC holds two signals, so a second signal sent right after the first is kept.
	sigC := make(chan os.Signal, 2)
	signal.Notify(sigC, os.Interrupt, syscall.SIGTERM)

	sCtx, cancel := xsignal.WithCancel(
		cmd.Context(),
		xsignal.WithInstrumentation(ins),
	)
	defer cancel()

	// Listen for a custom stop keyword that can be used in place of a Ctrl+C signal.
	// A read from stdin cannot be interrupted, so this goroutine runs until exit.
	stdinC := make(chan struct{}, 1)
	go stdin.Watch(os.Stdin, viper.GetBool(FlagStopOnStdinClose), func() {
		select {
		case stdinC <- struct{}{}:
		default:
		}
	})

	cfg, err := GetCoreConfigFromViper(ins, ServiceConfigPath())
	if err != nil {
		ins.L.Error("invalid configuration", zap.Error(err))
		return err
	}
	core, err := New(cfg, opts.coreConfig())
	if err != nil {
		ins.L.Error("invalid configuration", zap.Error(err))
		return err
	}

	sCtx.Go(core.Run, xsignal.WithKey("start"), xsignal.RecoverWithErrOnPanic())

	forceCtx, forceCancel := xsignal.Isolated(xsignal.WithInstrumentation(ins))
	forceExit := xsignal.NewHardShutdown(forceCtx, forceCancel)

	select {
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
	return nil
}

// readLicenseKey returns the trimmed license key from the key flag, or the trimmed
// contents of the file the path flag names when the key flag is empty.
func readLicenseKey() (string, error) {
	if v := strings.TrimSpace(viper.GetString(FlagLicenseKey)); v != "" {
		return v, nil
	}
	path := viper.GetString(FlagLicenseFile)
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", errors.Wrapf(err, "failed to read the --%s file", FlagLicenseFile)
	}
	return strings.TrimSpace(string(b)), nil
}

// GetCoreConfigFromViper builds a CoreConfig from the current viper configuration over
// the defaults. This is used by the Windows service to start the Core with the config
// loaded from a YAML file. serviceConfigPath is the config file of the Core service,
// normally ServiceConfigPath.
func GetCoreConfigFromViper(
	ins alamos.Instrumentation,
	serviceConfigPath string,
) (CoreConfig, error) {
	factoryCfg := cert.BuildCertFactoryConfig(ins)
	listeners, err := listener.Parse()
	if err != nil {
		return CoreConfig{}, errors.Mark(err, validate.ErrValidation)
	}
	factoryCfg.Hosts = lo.Map(
		listeners,
		func(l listener.Config, _ int) address.Address {
			return l.Address
		},
	)
	licenseKey, err := readLicenseKey()
	if err != nil {
		return CoreConfig{}, errors.Mark(err, validate.ErrValidation)
	}
	var secretsKey secret.EncryptionKey
	if v := viper.GetString(FlagSecretsKey); v != "" {
		if secretsKey, err = secret.ParseEncryptionKey(v); err != nil {
			return CoreConfig{}, errors.Wrapf(err, "invalid --%s", FlagSecretsKey)
		}
	}
	durations := make(map[string]time.Duration)
	for _, flag := range []string{
		FlagSlowConsumerTimeout,
		FlagSessionIdleTimeout,
		FlagIdempotencyTTL,
		FlagKeyMaxLifetime,
		FlagTaskOpTimeout,
		FlagTaskPollInterval,
		FlagTaskShutdownTimeout,
	} {
		d, err := duration.Parse(viper.GetString(flag))
		if err != nil {
			return CoreConfig{}, errors.Wrapf(err, "invalid --%s", flag)
		}
		durations[flag] = d
	}
	taskWorkerCount := viper.GetInt(FlagTaskWorkerCount)
	if taskWorkerCount < 0 || taskWorkerCount > math.MaxUint8 {
		return CoreConfig{}, errors.Wrapf(
			validate.ErrValidation,
			"--%s %d is out of range",
			FlagTaskWorkerCount,
			taskWorkerCount,
		)
	}
	oidcProviders, err := parseOIDCProviders()
	if err != nil {
		return CoreConfig{}, err
	}
	fips, err := fipsFromViper(ins, serviceConfigPath)
	if err != nil {
		return CoreConfig{}, err
	}
	return defaultCoreConfig().Override(CoreConfig{
		Instrumentation:     ins,
		insecure:            new(viper.GetBool(FlagInsecure)),
		fips:                fips,
		debug:               new(viper.GetBool(instrumentation.FlagDebug)),
		autoCert:            new(viper.GetBool(cert.FlagAutoCert)),
		licenseKey:          licenseKey,
		memBacked:           new(viper.GetBool(FlagMem)),
		listeners:           listeners,
		dataPath:            viper.GetString(FlagData),
		secretsKey:          secretsKey,
		secretsKeyFile:      viper.GetString(FlagSecretsKeyFile),
		secretsDir:          viper.GetString(FlagSecretsDir),
		slowConsumerTimeout: durations[FlagSlowConsumerTimeout],
		streamPartSize:      viper.GetInt(FlagStreamPartSize),
		sessionIdleTimeout:  durations[FlagSessionIdleTimeout],
		idempotencyTTL:      durations[FlagIdempotencyTTL],
		apiKeyMaxLifetime:   durations[FlagKeyMaxLifetime],
		rootCredentials: auth.Credentials{
			Username: viper.GetString(FlagUsername),
			Password: viper.GetString(FlagPassword),
		},
		noDriver:             new(viper.GetBool(FlagNoDriver)),
		updateBackupDisabled: new(viper.GetBool(FlagNoUpdateBackup)),
		taskOpTimeout:        durations[FlagTaskOpTimeout],
		taskPollInterval:     durations[FlagTaskPollInterval],
		taskShutdownTimeout:  durations[FlagTaskShutdownTimeout],
		taskWorkerCount:      uint8(taskWorkerCount),
		certFactoryConfig:    factoryCfg,
		enabledIntegrations:  viper.GetStringSlice(FlagEnableIntegrations),
		disabledIntegrations: viper.GetStringSlice(FlagDisableIntegrations),
		validateChannelNames: new(!viper.GetBool(FlagDisableChannelNameValidation)),
		oidcProviders:        oidcProviders,
		authMethods:          authMethodsFromViper(),
		keyExchange:          security.KeyExchange(viper.GetString(flagKeyExchange)),
	}), nil
}

func parseOIDCProviders() ([]oidc.Provider, error) {
	raw := viper.Get(FlagOIDCProviders)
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
		for key, v := range m {
			field := fmt.Sprintf("%s[%d].%s", FlagOIDCProviders, i, key)
			var err error
			switch key {
			case "name":
				p.Name, err = asType[string](field, v)
			case "issuer":
				p.Issuer, err = asType[string](field, v)
			case "client-id":
				p.ClientID, err = asType[string](field, v)
			case "client-secret":
				p.ClientSecret, err = asType[string](field, v)
			case "user-creation-disabled":
				p.UserCreationDisabled, err = asType[bool](field, v)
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
func authMethodsFromViper() []auth.Method {
	if !viper.IsSet(FlagAuthMethods) {
		return nil
	}
	return lo.Map(
		viper.GetStringSlice(FlagAuthMethods),
		func(m string, _ int) auth.Method { return auth.Method(m) },
	)
}
