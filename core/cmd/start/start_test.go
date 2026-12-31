// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	securitycert "github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Core", func() {
	var data string
	BeforeEach(func() { data = configureCore() })

	It("Should not start with an invalid key in the secrets key file", func(
		ctx SpecContext,
	) {
		keyFile := filepath.Join(GinkgoT().TempDir(), "synnax.key")
		Expect(os.WriteFile(keyFile, []byte("short"), xfs.UserRW)).To(Succeed())
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagPassword, "synnax-test-password")
		viper.Set(start.FlagSecretsKeyFile, keyFile)
		core := newCore()
		Expect(core.Run(ctx)).To(MatchError(
			ContainSubstring("invalid secrets key in " + keyFile),
		))
		// A caller that selects on Ready and on Run gets the error from Run.
		Expect(core.Ready()).ToNot(BeClosed())
	})

	It("Should not start with an invalid key in the data folder", func(
		ctx SpecContext,
	) {
		keyFile := filepath.Join(data, "secrets.key")
		Expect(os.WriteFile(keyFile, []byte("short"), xfs.UserRW)).To(Succeed())
		viper.Set(start.FlagMem, false)
		Expect(newCore().Run(ctx)).To(MatchError(
			ContainSubstring("invalid secrets key in " + keyFile),
		))
	})

	Describe("Lost secrets key", func() {
		// startStop starts a Core on the data folder with the secrets key file at
		// keyFile, then stops it.
		startStop := func(
			ctx SpecContext,
			keyFile string,
			cfgs ...start.CoreConfig,
		) {
			GinkgoHelper()
			viper.Set(start.FlagSecretsKeyFile, keyFile)
			core := newCore(cfgs...)
			errs := runCore(ctx, core)
			select {
			case <-core.Ready():
			case err := <-errs:
				Fail(fmt.Sprintf("the Core stopped before it was ready: %v", err))
			case <-time.After(startTimeout):
				Fail("the Core did not become ready")
			}
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		}
		It("Should refuse a new key and name the reset flag", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			startStop(ctx, filepath.Join(GinkgoT().TempDir(), "old.key"))
			viper.Set(
				start.FlagSecretsKeyFile,
				filepath.Join(GinkgoT().TempDir(), "new.key"),
			)
			err := newCore().Run(ctx)
			Expect(err).To(MatchError(secret.ErrKeyMismatch))
			Expect(err).To(MatchError(ContainSubstring("--reset-secrets-key")))
		})
		It("Should start with a new key and the reset flag", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			startStop(ctx, filepath.Join(GinkgoT().TempDir(), "old.key"))
			newKey := filepath.Join(GinkgoT().TempDir(), "new.key")
			viper.Set(start.FlagResetSecretsKey, true)
			// The CLI appends the config of its Options, which leaves the flag unset.
			startStop(ctx, newKey, start.CoreConfig{})
			viper.Set(start.FlagResetSecretsKey, false)
			startStop(ctx, newKey)
		})
	})

	It("Should not start when its secrets folder does not exist", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, true)
		viper.Set(
			start.FlagSecretsDir,
			filepath.Join(GinkgoT().TempDir(), "missing"),
		)
		Expect(newCore().Run(ctx)).To(MatchError(os.ErrNotExist))
	})

	It("Should not be created with an invalid configuration", func() {
		Expect(start.New()).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should not start when its listener does not bind", func(ctx SpecContext) {
		occupier := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
		DeferCleanup(occupier.Close)
		viper.Set(start.FlagMem, true)
		viper.Set(listener.FlagListen, []any{map[string]any{
			"address":  occupier.Addr().String(),
			"loopback": true,
		}})
		inUse := MustBeOK(errors.AsType[*server.PortInUseError](newCore().Run(ctx)))
		Expect(occupier.Addr().String()).To(HaveSuffix(":%d", inUse.Port))
	})

	It("Should not start when its profiler does not bind", func(ctx SpecContext) {
		occupier := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
		DeferCleanup(occupier.Close)
		addr, ok := occupier.Addr().(*net.TCPAddr)
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagProfilerPort, MustBeOK(addr, ok).Port)
		Expect(newCore().Run(ctx)).To(MatchError(
			ContainSubstring("failed to bind the port of the profiler"),
		))
	})

	It("Should commit an update before it serves clients", func(ctx SpecContext) {
		viper.Set(start.FlagMem, false)
		createData(ctx, data)
		core := newCore(start.CoreConfig{Version: "0.64.0"})
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		Expect(filepath.Join(data, "UPDATING")).ToNot(BeAnExistingFile())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		expectData(ctx, data, "0.64.0")
	})

	It("Should serve clients in secure mode with an auto certificate", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagInsecure, false)
		viper.Set(cert.FlagAutoCert, true)
		viper.Set(cert.FlagCertsDir, GinkgoT().TempDir())
		core := newCore()
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})

	Describe("Reporter", func() {
		var (
			dir      string
			reporter *installation.Reporter
		)
		BeforeEach(func() {
			viper.Set(start.FlagMem, true)
			viper.Set(start.FlagPassword, "synnax-test-password")
			dir = filepath.Join(GinkgoT().TempDir(), "state")
			reporter = MustSucceed(
				installation.OpenReporter(installation.ReporterConfig{
					Dir:      dir,
					Version:  "0.63.0",
					Interval: time.Millisecond,
				}),
			)
			DeferCleanup(func() { reporter.Close(nil) })
		})

		It("Should report the addresses of a Core that serves", func(ctx SpecContext) {
			core := newCore(start.CoreConfig{Reporter: reporter})
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
				Should(And(
					HaveField("Phase", installation.PhaseRunning),
					HaveField("Step", installation.StepServe),
					HaveField("Activities", BeEmpty()),
					HaveField("Addresses", ConsistOf(And(
						HaveField("Host", "127.0.0.1"),
						HaveField("Port", Not(BeZero())),
						HaveField("Secure", BeFalse()),
					))),
				))
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
				Should(HaveField("Phase", installation.PhaseStopping))
		}, SpecTimeout(startTimeout+time.Minute))

		DescribeTable("Should ask for its Driver release unless the flag stops it",
			func(ctx SpecContext, stopped bool, want int) {
				var fetches atomic.Int64
				source := httptest.NewServer(http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						fetches.Add(1)
						http.NotFound(w, r)
					},
				))
				DeferCleanup(source.Close)
				DeferCleanup(http.DefaultClient.CloseIdleConnections)
				viper.Set(start.FlagNoDriverDownload, stopped)
				from := release.DefaultConfig
				from.URL = source.URL
				core := newCore(start.CoreConfig{
					Reporter: reporter,
					DriverReleases: driver.ReleasesConfig{
						Version: "0.63.1",
						Source:  from,
					},
				})
				errs := runCore(ctx, core)
				Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
				Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
					Should(HaveField("Phase", installation.PhaseRunning))
				state := MustSucceed(installation.ReadState(dir))
				req := MustSucceed(http.NewRequestWithContext(
					ctx,
					http.MethodGet,
					fmt.Sprintf(
						"http://127.0.0.1:%d/driver/update/synnax-driver-v0.63.1-linux",
						state.Addresses[0].Port,
					),
					nil,
				))
				res := MustSucceed(httptestutil.Send(http.DefaultClient.Do, req))
				Expect(res.StatusCode).To(Equal(http.StatusNotFound))
				Expect(fetches.Load()).To(BeEquivalentTo(want))
				core.Stop()
				Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			},
			Entry("by default", false, 1, SpecTimeout(startTimeout+time.Minute)),
			Entry("with the flag", true, 0, SpecTimeout(startTimeout+time.Minute)),
		)

		It("Should serve the profiler only on the port of its own flag", func(
			ctx SpecContext,
		) {
			profilerPort := FreePort()
			viper.Set(instrumentation.FlagDebug, true)
			viper.Set(start.FlagProfilerPort, profilerPort)
			core := newCore(start.CoreConfig{Reporter: reporter})
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			index := func(port uint16) string {
				GinkgoHelper()
				url := fmt.Sprintf("http://127.0.0.1:%d/debug/pprof/", port)
				req := MustSucceed(
					http.NewRequestWithContext(ctx, http.MethodGet, url, nil),
				)
				return string(MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, req),
				).Body)
			}
			Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
				Should(HaveField("Phase", installation.PhaseRunning))
			state := MustSucceed(installation.ReadState(dir))
			Expect(index(state.Addresses[0].Port)).ToNot(ContainSubstring("goroutine"))
			Expect(index(profilerPort)).To(ContainSubstring("goroutine"))
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		}, SpecTimeout(startTimeout+time.Minute))

		It("Should name the computer in an address that others connect to", func(
			ctx SpecContext,
		) {
			viper.Set(listener.FlagListen, []any{
				map[string]any{"address": "localhost:0"},
				map[string]any{"address": "127.0.0.1:0", "loopback": true},
			})
			core := newCore(start.CoreConfig{Reporter: reporter})
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			name := MustSucceed(os.Hostname())
			Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
				Should(HaveField("Addresses", HaveExactElements(
					And(
						HaveField("Host", "localhost"),
						HaveField("NetworkHost", HaveValue(Equal(name))),
					),
					And(
						HaveField("Host", "127.0.0.1"),
						HaveField("NetworkHost", BeNil()),
					),
				)))
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		}, SpecTimeout(startTimeout+time.Minute))

		Describe("The certificate authority", func() {
			var certs string
			observeWarnings := func() (*observer.ObservedLogs, alamos.Instrumentation) {
				GinkgoHelper()
				core, logs := observer.New(zapcore.WarnLevel)
				logger := MustSucceed(
					alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
				)
				return logs, alamos.New("start", alamos.WithLogger(logger))
			}
			// serve starts and stops a Core with one listener, and returns the last
			// state that it wrote while it served, with the bytes of the file.
			serve := func(
				ctx SpecContext,
				l map[string]any,
				cfgs ...start.CoreConfig,
			) (installation.State, string) {
				GinkgoHelper()
				viper.Set(start.FlagInsecure, false)
				viper.Set(cert.FlagCertsDir, certs)
				viper.Set(listener.FlagListen, []any{l})
				core := newCore(append(
					[]start.CoreConfig{{Reporter: reporter}},
					cfgs...,
				)...)
				errs := runCore(ctx, core)
				select {
				case <-core.Ready():
				case err := <-errs:
					Expect(err).ToNot(HaveOccurred())
					Fail("the Core stopped before it was ready")
				}
				Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
					Should(HaveField("Phase", installation.PhaseRunning))
				state := MustSucceed(installation.ReadState(dir))
				file := MustSucceed(fs.ReadFile(os.DirFS(dir), "core.json"))
				core.Stop()
				Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
				return *state, string(file)
			}
			BeforeEach(func() { certs = GinkgoT().TempDir() })

			It("Should report the CA that signs, and no private key", func(
				ctx SpecContext,
			) {
				state, file := serve(ctx, map[string]any{
					"address":        "localhost:0",
					"loopback":       true,
					"plain-loopback": true,
					"cert":           map[string]any{"source": "auto"},
				})
				Expect(state.Addresses).To(ConsistOf(And(
					HaveField("Secure", BeTrue()),
					HaveField("Loopback", BeTrue()),
					HaveField("PlainLoopback", BeTrue()),
				)))
				Expect(state.Ca).ToNot(BeNil())
				block, rest := pem.Decode([]byte(state.Ca.Certificate))
				Expect(rest).To(BeEmpty())
				onDisk, _ := pem.Decode(
					MustSucceed(fs.ReadFile(os.DirFS(certs), "ca.crt")),
				)
				Expect(block.Bytes).To(Equal(onDisk.Bytes))
				sum := sha256.Sum256(block.Bytes)
				Expect(state.Ca.Fingerprint).To(Equal(hex.EncodeToString(sum[:])))
				ca := MustSucceed(x509.ParseCertificate(block.Bytes))
				Expect(state.Ca.Starts).To(Equal(telem.NewTimeStamp(ca.NotBefore)))
				Expect(state.Ca.Expires).To(Equal(telem.NewTimeStamp(ca.NotAfter)))
				Expect(file).ToNot(ContainSubstring("PRIVATE KEY"))
			}, SpecTimeout(startTimeout+time.Minute))

			DescribeTable("Should serve and warn while the CA is outside its dates",
				func(ctx SpecContext, age time.Duration, warning string) {
					factory := MustSucceed(securitycert.NewFactory(
						securitycert.FactoryConfig{
							CertsDir: certs,
							KeySize:  testutil.SmallKeySize,
							Now: func() time.Time {
								return time.Now().Add(-age)
							},
						},
					))
					Expect(factory.CreateCAPair()).To(Succeed())
					viper.Set(start.FlagNoDriver, false)
					logs, ins := observeWarnings()
					state, _ := serve(
						ctx,
						map[string]any{
							"address":        "localhost:0",
							"plain-loopback": true,
							"cert":           map[string]any{"source": "auto"},
						},
						start.CoreConfig{Instrumentation: ins},
					)
					Expect(state.Ca).ToNot(BeNil())
					Expect(logs.FilterMessageSnippet(warning).Len()).To(Equal(1))
				},
				Entry(
					"because the clock of the computer is behind",
					-365*24*time.Hour,
					"is before the CA certificate was made",
					SpecTimeout(startTimeout+time.Minute),
				),
				Entry(
					"because it ended",
					21*365*24*time.Hour,
					"The CA certificate ended on",
					SpecTimeout(startTimeout+time.Minute),
				),
			)

			It("Should serve and warn when there is no CA file", func(
				ctx SpecContext,
			) {
				factory := MustSucceed(securitycert.NewFactory(
					securitycert.FactoryConfig{
						CertsDir: certs,
						KeySize:  testutil.SmallKeySize,
						Hosts:    []string{"localhost"},
					},
				))
				Expect(factory.CreateCAPair()).To(Succeed())
				Expect(factory.CreateNodePair()).To(Succeed())
				Expect(os.Remove(filepath.Join(certs, "ca.crt"))).To(Succeed())
				logs, ins := observeWarnings()
				state, _ := serve(
					ctx,
					map[string]any{
						"address": "localhost:0",
						"cert":    map[string]any{"source": "file"},
					},
					start.CoreConfig{Instrumentation: ins},
				)
				Expect(state.Ca).To(BeNil())
				Expect(logs.FilterMessageSnippet(
					"failed to read the certificate authority",
				).Len()).To(Equal(1))
			}, SpecTimeout(startTimeout+time.Minute))
		})

		It("Should report a full disk", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			// 100 TB is more than the free space of the disk.
			viper.Set(start.FlagDiskReserve, 100_000_000)
			core := newCore(start.CoreConfig{Reporter: reporter})
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
				Should(And(
					HaveField("Phase", installation.PhaseRunning),
					HaveField("DiskFull", BeTrue()),
					HaveField("Disk", HaveValue(And(
						HaveField("Size", BeNumerically(">", 0)),
						HaveField("Reserve", 100*telem.Terabyte),
					))),
				))
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		}, SpecTimeout(startTimeout+time.Minute))

		It("Should report the step that failed", func(ctx SpecContext) {
			// The Core binds each interface, and macOS lets it share a port that is
			// bound on one interface only.
			held := DeferClose(MustSucceed(net.ListenTCP("tcp", nil)))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			viper.Set(listener.FlagListen, fmt.Sprintf("127.0.0.1:%d", addr.Port))
			err := newCore(start.CoreConfig{Reporter: reporter}).Run(ctx)
			Expect(MustBeOK(errors.AsType[*server.PortInUseError](err)).Port).
				To(BeEquivalentTo(addr.Port))
			reporter.Close(exit.Cause(err))
			state := MustSucceed(installation.ReadState(dir))
			Expect(state.Phase).To(Equal(installation.PhaseFailed))
			Expect(state.Step).To(Equal(installation.StepPort))
			Expect(state.Cause.Variant).
				To(BeAssignableToTypeOf(installation.PortInUseCause{}))
		})
	})

	Describe("Stop", func() {
		It("Should end a Run that starts after it", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			core := newCore()
			core.Stop()
			Expect(core.Run(ctx)).To(Succeed())
			Expect(core.Ready()).ToNot(BeClosed())
			Expect(filepath.Join(data, "VERSION")).ToNot(BeAnExistingFile())
			Expect(filepath.Join(data, "cesium")).ToNot(BeAnExistingFile())
		})

		It("Should end a Core that serves clients, and do nothing after", func(
			ctx SpecContext,
		) {
			viper.Set(start.FlagMem, true)
			viper.Set(start.FlagPassword, "synnax-test-password")
			core := newCore()
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			Expect(errs).ToNot(Receive())
			core.Stop()
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			core.Stop()
			Expect(core.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
	})
})

var _ = Describe("Cmd", func() {
	AfterEach(viper.Reset)

	It("Should fail when it cannot create the folder of the log file", func() {
		file := filepath.Join(GinkgoT().TempDir(), "logs")
		Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
		cmd := start.NewCmd(start.Options{})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--log-file-path", filepath.Join(file, "synnax.log")})
		Expect(cmd.Execute()).To(MatchError(os.ErrExist))
	})
})

var _ = Describe("Root password", func() {
	var data string
	BeforeEach(func() { data = configureCore() })

	It("Should write a generated password for the empty password that a service "+
		"config file holds", func(ctx SpecContext) {
		config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(
			config,
			[]byte("username: synnax\npassword: \"\"\n"),
			xfs.UserRW,
		)).To(Succeed())
		viper.SetConfigFile(config)
		Expect(viper.ReadInConfig()).To(Succeed())
		viper.Set(start.FlagMem, false)
		dir := filepath.Join(GinkgoT().TempDir(), "state")
		reporter := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:      dir,
			Version:  "0.63.0",
			Data:     data,
			Interval: time.Millisecond,
		}))
		DeferCleanup(func() { reporter.Close(nil) })
		log := &installation.LogBuffer{}
		service := MustSucceed(installation.NewService(installation.ServiceConfig{
			Reporter:   reporter,
			ConfigPath: config,
			LogBuffer:  log,
			Restart:    func() error { return nil },
		}))
		core := newCore(start.CoreConfig{
			Instrumentation: JSONInstrumentation(log),
			Reporter:        reporter,
			Installation:    service,
		})
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		file := filepath.Clean(filepath.Join(data, "root-password"))
		password := MustSucceed(os.ReadFile(file))
		Expect(password).To(HaveLen(26))

		By("Keeping it out of the log and the support file")
		// The Core finds the setup by a login with the password, which costs a hash.
		Eventually(installation.ReadState).WithArguments(dir).WithTimeout(startTimeout).
			Should(HaveField("Setup", HaveValue(HaveField("Username", "synnax"))))
		files := MustSucceed(service.SupportFile())
		Expect(files).To(And(
			HaveLen(4),
			HaveKey("config.yaml"),
			HaveKey("summary.json"),
			HaveKeyWithValue("logs/synnax.log",
				ContainSubstring("generated the root password")),
			HaveKeyWithValue("state/core.json", ContainSubstring(`"setup"`)),
			HaveEach(Not(ContainSubstring(string(password)))),
		))
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})

	It("Should end only the first start with the username and the file", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, false)
		file := filepath.Join(data, "root-password")
		// messages returns the log of a start until the Core serves clients.
		messages := func() []string {
			GinkgoHelper()
			ins, logs := ObservedInstrumentation(zapcore.InfoLevel)
			core := newCore(start.CoreConfig{Instrumentation: ins})
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			messages := lo.Map(
				logs.All(),
				func(e observer.LoggedEntry, _ int) string { return e.Message },
			)
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			return messages
		}
		login := ContainSubstring(
			"Log in as synnax with the password in the file " + file,
		)
		first := messages()
		password := MustSucceed(os.ReadFile(filepath.Clean(file)))
		Expect(first).To(HaveEach(Not(ContainSubstring(string(password)))))
		running := slices.IndexFunc(first, func(m string) bool {
			return strings.Contains(m, "Synnax is running")
		})
		Expect(running).To(BeNumerically(">=", 0))
		Expect(first[:running]).ToNot(ContainElement(login))
		Expect(first[running:]).To(ContainElement(login))
		Expect(messages()).ToNot(ContainElement(login))
	})

	It("Should print a generated password for a Core in memory", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, true)
		var stderr bytes.Buffer
		core := newCore(start.CoreConfig{Stderr: &stderr})
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		Expect(stderr.String()).To(MatchRegexp(
			`^generated root password for synnax: [A-Z2-7]{26}\n.*in memory`,
		))
		Expect(filepath.Join(data, "root-password")).ToNot(BeAnExistingFile())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})
})
