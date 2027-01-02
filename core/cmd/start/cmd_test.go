// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/idempotency"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("NewCmd", func() {
	It("Should name the flags that set the data folder and listen address", func() {
		cmd := start.NewCmd(start.Options{})
		Expect(cmd.Use).To(Equal("start"))
		Expect(cmd.Short).To(Equal("Start the Core"))
		Expect(cmd.Long).To(ContainSubstring("--data"))
		Expect(cmd.Long).To(ContainSubstring("--listen"))
		Expect(cmd.Flags().Lookup(start.FlagIdempotencyTTL)).ToNot(BeNil())
	})
})

var _ = Describe("AddFlags", func() {
	It("Should hide the flag that turned channel name validation off", func() {
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		flag := cmd.Flags().Lookup(start.FlagDisableChannelNameValidation)
		Expect(flag).ToNot(BeNil())
		Expect(flag.Hidden).To(BeTrue())
	})

	It("Should say in the insecure help that only TLS is off", func() {
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		flag := cmd.Flags().Lookup(start.FlagInsecure)
		Expect(flag).ToNot(BeNil())
		Expect(flag.Usage).To(HavePrefix("Turn off TLS. Users still log in."))
	})

	It("Should add the idempotency TTL flag with its default", func() {
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		flag := cmd.Flags().Lookup(start.FlagIdempotencyTTL)
		Expect(flag).ToNot(BeNil())
		Expect(flag.DefValue).To(Equal(telem.TimeSpan(idempotency.DefaultTTL).String()))
	})
})

// The Core of these specs runs in this process, so their coverage counts.
var _ = Describe("NewCmd", func() {
	// execute runs the start command with flags and the stdin in until it returns. Only
	// flags configure the Core, since a value of viper.Set would win over them.
	execute := func(ctx context.Context, in io.Reader, flags ...string) error {
		isolateCore()
		defer zap.ReplaceGlobals(zap.L())()
		cmd := start.NewCmd(start.Options{WeakPasswordHashes: true})
		cmd.SetIn(in)
		cmd.SetErr(GinkgoWriter)
		cmd.SetArgs(append([]string{
			"--mem", "--insecure", "--no-driver", "--listen", "127.0.0.1:0",
			"--password", "synnax-test-password", "--data", GinkgoT().TempDir(),
		}, flags...))
		return cmd.ExecuteContext(ctx)
	}

	It("Should stop a running Core with no error on the stop keyword", func(
		ctx SpecContext,
	) {
		in, out := io.Pipe()
		DeferCleanup(out.Close)
		dir := GinkgoT().TempDir()
		readLog := func() (string, error) {
			content, err := fs.ReadFile(os.DirFS(dir), "synnax.log")
			return string(content), err
		}
		ended := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			path := filepath.Join(dir, "synnax.log")
			ended <- execute(ctx, in, "--log-file-path", path)
		}()
		Eventually(readLog).WithContext(ctx).
			Should(ContainSubstring("Synnax is running"))
		Expect(ended).ToNot(Receive())
		MustSucceed(io.WriteString(out, "stop\n"))
		Eventually(ended).WithContext(ctx).Should(Receive(Succeed()))
		Expect(readLog()).To(ContainSubstring("Synnax has shut down"))
	}, SpecTimeout(startTimeout))

	It("Should return the error of a Core that fails", func(ctx SpecContext) {
		taken := MustSucceed(new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0"))
		DeferCleanup(taken.Close)
		Expect(execute(ctx, strings.NewReader(""), "--listen", taken.Addr().String())).
			To(MatchError(ContainSubstring("is in use by")))
	}, SpecTimeout(startTimeout))

	It("Should return the error of a config that is not valid", func(ctx SpecContext) {
		Expect(execute(ctx, strings.NewReader(""), "--stream-part-size", "-1")).To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("stream_part_size")),
		))
	}, SpecTimeout(startTimeout))

	It("Should return the error of a config that cannot be read", func(
		ctx SpecContext,
	) {
		dir := GinkgoT().TempDir()
		Expect(execute(ctx, strings.NewReader(""), "--license-file", dir)).
			To(MatchError(ContainSubstring("failed to read the --license-file file")))
	}, SpecTimeout(startTimeout))
})

var _ = Describe("GetCoreConfigFromViper", func() {
	BeforeEach(func() {
		viper.Reset()
		viper.SetDefault(listener.FlagListen, "localhost:9090")
	})

	It("Should build a config from a scalar listen address", func() {
		viper.Set(listener.FlagListen, "localhost:9091")
		viper.Set(start.FlagInsecure, true)
		Expect(
			start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
		).Error().
			ToNot(HaveOccurred())
	})

	It("Should reject a listen list combined with a global cert flag", func() {
		viper.Set(cmdcert.FlagAutoCert, true)
		viper.Set(listener.FlagListen, []any{
			map[string]any{
				"address": "core01:9090",
				"cert":    map[string]any{"source": "auto"},
			},
		})
		Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
			Error().
			To(MatchError(ContainSubstring("cannot be combined with a listen list")))
	})

	It(
		"Should accept a listen list when the node cert flags hold their defaults",
		func() {
			viper.SetDefault(
				cmdcert.FlagNodeCert,
				cert.DefaultLoaderConfig.NodeCertPath,
			)
			viper.SetDefault(cmdcert.FlagNodeKey, cert.DefaultLoaderConfig.NodeKeyPath)
			viper.Set(listener.FlagListen, []any{
				map[string]any{
					"address": "core01:9090",
					"cert":    map[string]any{"source": "auto"},
				},
			})
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				ToNot(HaveOccurred())
		},
	)

	It(
		"Should reject a Tailscale advertised listener when the Driver is on",
		func() {
			viper.Set(listener.FlagListen, []any{
				map[string]any{
					"address": "node01.example-tailnet.ts.net:9090",
					"cert":    map[string]any{"source": "tailscale"},
				},
			})
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(MatchError(
				ContainSubstring("advertised listener cannot use the Tailscale source"),
			))
		},
	)

	Describe("Integrations", func() {
		It("Should reject both integration flags", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagEnableIntegrations, []string{"http"})
			viper.Set(start.FlagDisableIntegrations, []string{"ni"})
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(MatchError(
				ContainSubstring("cannot be used with disable_integrations"),
			))
		})

		DescribeTable("Should reject a value that is no integration",
			func(flag, field string) {
				viper.Set(start.FlagInsecure, true)
				viper.Set(flag, []string{"http", "nope"})
				cfg := MustSucceed(
					start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
				)
				Expect(cfg.Validate()).To(MatchError(ContainSubstring(
					field + `: unknown integration "nope", must be one of arc, can, ` +
						`ethercat, file, http, kafka, labjack, logix, modbus, mqtt, ni, ` +
						`opc, pagerduty, rtsp, serial, sift, tcp, udp, websocket`,
				)))
			},
			Entry("enabled", start.FlagEnableIntegrations, "enable_integrations"),
			Entry("disabled", start.FlagDisableIntegrations, "disable_integrations"),
		)

		DescribeTable(
			"Should accept an integration that the embedded Driver does not run",
			func(flag, field string) {
				viper.Set(start.FlagInsecure, true)
				viper.Set(flag, []string{"kafka", "can", "ni"})
				cfg := MustSucceed(
					start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
				)
				Expect(cfg.Validate()).ToNot(MatchError(ContainSubstring(field)))
			},
			Entry("enabled", start.FlagEnableIntegrations, "enable_integrations"),
			Entry("disabled", start.FlagDisableIntegrations, "disable_integrations"),
		)

		It("Should accept one integration flag", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagEnableIntegrations, []string{"http"})
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).ToNot(MatchError(
				ContainSubstring("cannot be used with disable_integrations"),
			))
		})
	})

	Describe("Key exchange", func() {
		It("Should reject a mode other than any with insecure", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set("key-exchange", "cnsa2")
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(MatchError(
				ContainSubstring("must be any with insecure"),
			))
		})

		It("Should reject an unknown mode", func() {
			viper.Set(start.FlagInsecure, false)
			viper.Set("key-exchange", "quantum")
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(MatchError(ContainSubstring(
				`key_exchange: unknown mode "quantum", must be any, hybrid, or cnsa2`,
			)))
		})

		DescribeTable("Should accept a known mode", func(mode string) {
			viper.Set(start.FlagInsecure, false)
			viper.Set(start.FlagNoDriver, true)
			viper.Set("key-exchange", mode)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).ToNot(MatchError(ContainSubstring("key_exchange")))
		},
			Entry("any", "any"),
			Entry("hybrid", "hybrid"),
			Entry("cnsa2", "cnsa2"),
		)

		DescribeTable("Should accept a mode while the embedded Driver is on",
			func(mode string) {
				viper.Set(start.FlagInsecure, false)
				viper.Set("key-exchange", mode)
				cfg := MustSucceed(
					start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
				)
				Expect(cfg.Validate()).
					ToNot(MatchError(ContainSubstring("key_exchange")))
			},
			Entry("hybrid", "hybrid"),
			Entry("cnsa2", "cnsa2"),
		)

		It("Should use any when the flag is unset", func() {
			viper.Set(start.FlagInsecure, true)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("key_exchange")))
		})
	})

	Describe("Channel name validation", func() {
		const message = "--disable-channel-name-validation is not supported"

		It("Should start with a stored false", func() {
			viper.Set(start.FlagDisableChannelNameValidation, false)
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				ToNot(HaveOccurred())
		})

		It("Should reject a true flag", func() {
			cmd := &cobra.Command{}
			start.AddFlags(cmd)
			Expect(cmd.ParseFlags([]string{"--disable-channel-name-validation"})).
				To(Succeed())
			Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				To(MatchError(ContainSubstring(message)))
		})

		It("Should reject a true environment variable", func() {
			GinkgoT().Setenv("SYNNAX_DISABLE_CHANNEL_NAME_VALIDATION", "true")
			viper.SetEnvPrefix("synnax")
			viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
			viper.AutomaticEnv()
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				To(MatchError(ContainSubstring(message)))
		})

		It("Should reject a true in a config file", func() {
			path := filepath.Join(GinkgoT().TempDir(), "synnax.yaml")
			Expect(os.WriteFile(
				path,
				[]byte("disable-channel-name-validation: true\n"),
				0o600,
			)).To(Succeed())
			viper.SetConfigFile(path)
			Expect(viper.ReadInConfig()).To(Succeed())
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
		})
	})

	Describe("Session idle timeout", func() {
		It("Should fill the default when the flag is unset", func() {
			viper.Set(start.FlagInsecure, true)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("session_idle_timeout")))
		})

		It("Should read a timeout as text", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagSessionIdleTimeout, "1h 30m")
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("session_idle_timeout")))
		})

		It("Should reject a negative timeout", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagSessionIdleTimeout, -time.Second)
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(start.FlagSessionIdleTimeout)),
				))
		})
	})

	Describe("Idempotency TTL", func() {
		It("Should fill the default when the flag is unset", func() {
			viper.Set(start.FlagInsecure, true)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("idempotency_ttl")))
		})

		It("Should read a TTL as text", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagIdempotencyTTL, "2h")
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("idempotency_ttl")))
		})

		It("Should reject a negative TTL", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagIdempotencyTTL, "-1000000000")
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("idempotency_ttl")),
			))
		})
	})

	Describe("Stream part size", func() {
		It("Should fill the default when the flag is unset", func() {
			viper.Set(start.FlagInsecure, true)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("stream_part_size")))
		})

		It("Should reject a negative size", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagStreamPartSize, -1)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				To(MatchError(ContainSubstring("stream_part_size")))
		})
	})

	Describe("Background disk work", func() {
		DescribeTable("Should give the storage layer the settings",
			func(ctx SpecContext, set func(), disabled bool, rate telem.Size) {
				configureCore()
				set()
				core, logs := observer.New(zapcore.DebugLevel)
				c := newCore(start.CoreConfig{
					Instrumentation: alamos.New("start", alamos.WithLogger(MustSucceed(
						alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
					))),
				})
				errs := runCore(ctx, c)
				Eventually(c.Ready()).WithTimeout(startTimeout).Should(BeClosed())
				configs := logs.FilterFieldKey("compression_disabled").All()
				Expect(configs).To(HaveLen(1))
				Expect(configs[0].ContextMap()).To(And(
					HaveKeyWithValue("compression_disabled", disabled),
					HaveKeyWithValue("background_disk_rate", rate.String()),
				))
				c.Stop()
				Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			},
			Entry("by default", func() {}, false, 64*telem.Megabyte),
			Entry("that the flags set", func() {
				viper.Set(start.FlagNoCompression, true)
				viper.Set(start.FlagBackgroundDiskRate, 20)
			}, true, 20*telem.Megabyte),
		)

		DescribeTable("Should reject a rate that is not positive", func(rate int) {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagBackgroundDiskRate, rate)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("background_disk_rate: must be positive")),
			))
		},
			Entry("zero", 0),
			Entry("negative", -1),
		)
	})

	Describe("Disk reserve", func() {
		It(
			"Should leave the reserve to the storage layer when the flag is unset",
			func() {
				viper.Set(start.FlagInsecure, true)
				cfg := MustSucceed(
					start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
				)
				Expect(cfg.Validate()).
					ToNot(MatchError(ContainSubstring("disk_reserve")))
			},
		)

		It("Should reject a negative reserve", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagDiskReserve, -1)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				To(MatchError(ContainSubstring("disk_reserve: must not be negative")))
		})

		It("Should stop saving at the reserve, in megabytes", func(ctx SpecContext) {
			configureCore()
			viper.Set(start.FlagMem, false)
			// 100 TB is more than the free space of the disk, and 100 MB is less.
			viper.Set(start.FlagDiskReserve, 100_000_000)
			core, logs := observer.New(zapcore.ErrorLevel)
			c := newCore(start.CoreConfig{
				Instrumentation: alamos.New("start", alamos.WithLogger(MustSucceed(
					alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
				))),
			})
			errs := runCore(ctx, c)
			Eventually(c.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			c.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			Expect(logs.FilterMessage("survived a storage fault").All()).To(
				ContainElement(HaveField("ContextMap()", HaveKeyWithValue(
					"error", ContainSubstring("the disk is full"),
				))),
			)
		})
	})

	Describe("API key maximum lifetime", func() {
		It("Should accept no limit when the flag is unset", func() {
			viper.Set(start.FlagInsecure, true)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				ToNot(MatchError(ContainSubstring("api_key_max_lifetime")))
		})

		It("Should reject a negative lifetime", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagKeyMaxLifetime, "-1h")
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(MatchError(ContainSubstring("--api-key-max-lifetime")))
		})

		It("Should reject a negative lifetime in nanoseconds", func() {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagKeyMaxLifetime, "-3600000000000")
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).
				To(MatchError(ContainSubstring("api_key_max_lifetime")))
		})
	})

	DescribeTable("Should check the HSTS age",
		func(age string, insecure bool, matcher OmegaMatcher) {
			viper.Set(listener.FlagListen, "localhost:9090")
			viper.Set(start.FlagInsecure, insecure)
			viper.Set(start.FlagHSTSMaxAge, age)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(cfg.Validate()).To(matcher)
		},
		Entry("negative", "-3600000000000", false,
			MatchError(ContainSubstring("hsts_max_age: must be zero or at least"))),
		Entry("under a second", "500ms", false,
			MatchError(ContainSubstring("hsts_max_age: must be zero or at least"))),
		Entry("without TLS", "1h", true,
			MatchError(ContainSubstring("hsts_max_age: must be zero with insecure"))),
		Entry("one second with TLS", "1s", false,
			Not(MatchError(ContainSubstring("hsts_max_age")))),
	)

	DescribeTable("Should reject a task worker count that does not fit a byte",
		func(count int) {
			viper.Set(start.FlagInsecure, true)
			viper.Set(start.FlagTaskWorkerCount, count)
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(start.FlagTaskWorkerCount)),
				))
		},
		Entry("negative", -1),
		Entry("one above the maximum", 256),
		Entry("far above the maximum", 300),
	)

	It("Should accept the largest task worker count that fits a byte", func() {
		viper.Set(start.FlagInsecure, true)
		viper.Set(start.FlagTaskWorkerCount, 255)
		Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
			ToNot(HaveOccurred())
	})

	DescribeTable("Should reject a profiler port that is not a port", func(port int) {
		viper.Set(start.FlagInsecure, true)
		viper.Set(start.FlagProfilerPort, port)
		Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
			To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("--profiler-port")),
			))
	},
		Entry("negative", -1),
		Entry("above the highest port", 65536),
	)

	Describe("Auth methods", func() {
		validateConfig := func() error {
			GinkgoHelper()
			viper.Set(start.FlagInsecure, true)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			return cfg.Validate()
		}

		It("Should accept every method when the flag is unset", func() {
			Expect(validateConfig()).ToNot(MatchError(ContainSubstring("auth_methods")))
		})

		It("Should reject an explicitly empty list", func() {
			viper.Set(start.FlagAuthMethods, []string{})
			Expect(validateConfig()).To(MatchError(ContainSubstring("auth_methods")))
		})

		It("Should reject an unknown method", func() {
			viper.Set(start.FlagAuthMethods, []string{"password", "carrier_pigeon"})
			Expect(validateConfig()).To(MatchError(ContainSubstring("carrier_pigeon")))
		})

		It("Should refuse api_key off while the embedded Driver is on", func() {
			viper.Set(start.FlagAuthMethods, []string{"password"})
			Expect(validateConfig()).To(
				MatchError(ContainSubstring("must include api_key")),
			)
		})

		It("Should allow password off while the embedded Driver is on", func() {
			viper.Set(start.FlagAuthMethods, []string{"api_key"})
			Expect(validateConfig()).ToNot(MatchError(ContainSubstring("auth_methods")))
		})

		It("Should allow api_key off when the embedded Driver is off", func() {
			viper.Set(start.FlagAuthMethods, []string{"password"})
			viper.Set(start.FlagNoDriver, true)
			Expect(validateConfig()).ToNot(MatchError(ContainSubstring("auth_methods")))
		})
	})

	Describe("OIDC providers", func() {
		It("Should map each setting to its provider field", func() {
			viper.Set(start.FlagOIDCProviders, []any{map[string]any{
				"name":                  "idp",
				"issuer":                "https://idp.example.com",
				"client-id":             "synnax",
				"client-secret":         "secret",
				"user-creation-enabled": true,
				"pictures-disabled":     true,
			}})
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			// the provider list is unexported, so the spec reads it from the config's
			// printed form
			Expect(fmt.Sprintf("%+v", cfg)).To(ContainSubstring(fmt.Sprintf(
				"oidcProviders:[%+v]",
				oidc.Provider{
					Name:                "idp",
					Issuer:              "https://idp.example.com",
					ClientID:            "synnax",
					ClientSecret:        "secret",
					UserCreationEnabled: true,
					PicturesDisabled:    true,
				},
			)))
		})

		It("Should hold no providers when the key is unset", func() {
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(fmt.Sprintf("%+v", cfg)).To(ContainSubstring("oidcProviders:[]"))
		})

		DescribeTable(
			"Should reject a string setting of the wrong type",
			func(key string) {
				viper.Set(start.FlagOIDCProviders, []any{map[string]any{key: 1}})
				Expect(
					start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
				).Error().
					To(MatchError(ContainSubstring(fmt.Sprintf(
						"oidc-providers[0].%s must be a string, not int",
						key,
					))))
			},
			Entry("name", "name"),
			Entry("issuer", "issuer"),
			Entry("client ID", "client-id"),
			Entry("client secret", "client-secret"),
		)

		It("Should reject a value that is not a list", func() {
			viper.Set(start.FlagOIDCProviders, "idp")
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("oidc-providers must be a list")),
				))
		})

		It("Should reject an entry that is not an object", func() {
			viper.Set(start.FlagOIDCProviders, []any{"idp"})
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(MatchError(ContainSubstring("oidc-providers[0] must be an object")))
		})

		It("Should reject a setting of the wrong type", func() {
			viper.Set(start.FlagOIDCProviders, []any{map[string]any{
				"name":                  "idp",
				"user-creation-enabled": "true",
			}})
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(MatchError(ContainSubstring(
					"oidc-providers[0].user-creation-enabled must be a bool, not string",
				)))
		})

		It("Should reject an unknown setting", func() {
			viper.Set(start.FlagOIDCProviders, []any{map[string]any{"secret": "x"}})
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).Error().
				To(MatchError(ContainSubstring("oidc-providers[0].secret is not a setting")))
		})
	})

	It("Should allow a Tailscale advertised listener in insecure mode", func() {
		viper.Set(listener.FlagListen, []any{
			map[string]any{
				"address": "node01.example-tailnet.ts.net:9090",
				"cert":    map[string]any{"source": "tailscale"},
			},
		})
		viper.Set(start.FlagInsecure, true)
		cfg := MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
		Expect(cfg.Validate()).ToNot(MatchError(
			ContainSubstring("advertised listener cannot use the Tailscale source"),
		))
	})

	Describe("License key", func() {
		var missing string
		BeforeEach(func() {
			missing = filepath.Join(GinkgoT().TempDir(), "missing.jwt")
			DeferCleanup(func() {
				viper.Set(start.FlagLicenseKey, "")
				viper.Set(start.FlagLicenseFile, "")
			})
		})

		It("Should name the flag when the license file cannot be read", func() {
			viper.Set(start.FlagLicenseFile, missing)
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				To(And(
					MatchError(fs.ErrNotExist),
					MatchError(
						func(err error) bool {
							return errors.Is(err, validate.ErrValidation)
						},
						"validate.ErrValidation",
					),
					MatchError(ContainSubstring(
						"failed to read the --license-file file",
					)),
				))
		})

		It("Should read a license file with a byte order mark", func() {
			file := filepath.Join(GinkgoT().TempDir(), "synnax.lic")
			Expect(os.WriteFile(file, []byte("\ufeffa.b.c\r\n"), 0o600)).To(Succeed())
			viper.Set(start.FlagLicenseFile, file)
			cfg := MustSucceed(
				start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""),
			)
			Expect(fmt.Sprintf("%+v", cfg)).To(ContainSubstring("licenseKey:a.b.c "))
		})

		It("Should not read the license file when the key flag is set", func() {
			viper.Set(start.FlagLicenseKey, "key")
			viper.Set(start.FlagLicenseFile, missing)
			MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
		})

		It("Should fall back to the license file on a blank key flag", func() {
			viper.Set(start.FlagLicenseKey, " \n")
			viper.Set(start.FlagLicenseFile, missing)
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				To(MatchError(fs.ErrNotExist))
		})
	})

	Describe("Secrets key", func() {
		BeforeEach(func() {
			DeferCleanup(func() { viper.Set(start.FlagSecretsKey, "") })
		})

		It("Should accept a base64 key", func() {
			key := secret.NewEncryptionKey()
			viper.Set(start.FlagSecretsKey, base64.StdEncoding.EncodeToString(key[:]))
			MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
		})

		It("Should name the flag when the key is not valid", func() {
			viper.Set(start.FlagSecretsKey, "short")
			Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
				Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"invalid --secrets-key: secrets key is not base64",
					)),
				))
		})
	})
})

var _ = Describe("AddDataFlag", func() {
	It("Should add the data flag with its shorthand and default", func() {
		cmd := &cobra.Command{}
		start.AddDataFlag(cmd)
		flag := cmd.Flags().Lookup(start.FlagData)
		Expect(flag).ToNot(BeNil())
		Expect(flag.Shorthand).To(Equal("d"))
		Expect(flag.DefValue).To(Equal("synnax-data"))
	})
})

var _ = Describe("Start", func() {
	It(
		"Should shut down cleanly on the stop keyword followed by a closed stdin",
		func() {
			session, stdin, _ := startCore("--stop-on-stdin-close")
			MustSucceed(io.WriteString(stdin, "stop\n"))
			Expect(stdin.Close()).To(Succeed())
			Eventually(session, 30*time.Second).Should(gexec.Exit(0))
			Expect(session.Out).To(gbytes.Say("Synnax has shut down"))
		},
	)
})
