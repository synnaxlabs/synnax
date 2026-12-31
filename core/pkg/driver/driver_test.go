// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing/fstest"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// syncBuffer is a concurrency-safe log sink for tests that read the captured output
// while the driver's logging goroutines are still writing to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Sync() error { return nil }

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newTestLogger() (*alamos.Logger, *syncBuffer) {
	GinkgoHelper()
	buffer := &syncBuffer{}
	core := zapcore.NewCore(
		zapcore.NewJSONEncoder(zap.NewDevelopmentEncoderConfig()),
		zapcore.AddSync(buffer),
		zapcore.DebugLevel,
	)
	logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core),
	}))
	return logger, buffer
}

var rackKey = rack.NewKey(1, 1)

// notLoaded matches driver.ErrNotLoaded. MatchError uses the standard errors.Is, which
// does not see the mark.
func notLoaded(err error) bool { return errors.Is(err, driver.ErrNotLoaded) }

// coreAddress is the address the mock Driver connects to.
var coreAddress = net.Address{Host: "localhost", Port: new(uint16(9090))}

// binaryDir makes a directory for the binary of a Driver. At the end of the spec it
// deletes the directory, and tries again while Windows still holds the binary.
func binaryDir() string {
	GinkgoHelper()
	dir := MustSucceed(os.MkdirTemp("", "driver"))
	DeferCleanup(func() {
		Eventually(os.RemoveAll).WithArguments(dir).WithTimeout(10 * time.Second).
			Should(Succeed())
	})
	return dir
}

// mockConfig returns a config that starts the mock Driver in new directories.
func mockConfig(logger *alamos.Logger) driver.Config {
	return driver.Config{
		Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		FS:              mockFS,
		Insecure:        new(true),
		Address:         coreAddress,
		ParentDirname:   GinkgoT().TempDir(),
		BinaryDirname:   binaryDir(),
		Keys:            keys,
		DB:              db,
		License:         licenses,
		RackKey:         rackKey,
	}
}

// openUnlicensed opens a license service that does not cover the Core.
func openUnlicensed(ctx context.Context) *license.Service {
	GinkgoHelper()
	return MustOpen(license.OpenService(ctx, license.ServiceConfig{
		DB:      DeferClose(memkv.New()),
		Anchors: signer.Anchors,
	}))
}

// activate gives svc a new license that covers the Core and returns its ID.
func activate(ctx context.Context, svc *license.Service) uuid.UUID {
	GinkgoHelper()
	lic := svctestutil.NewLicense()
	Expect(svc.Activate(ctx, signer.Sign(lic))).To(HaveField("State", license.StateOk))
	return lic.Jti
}

func countStarts(buffer *syncBuffer) func() int {
	return func() int { return strings.Count(buffer.String(), "started successfully") }
}

// countRestartRequests counts the restarts that license changes asked for. A license
// change asks before Activate or Deactivate returns.
func countRestartRequests(buffer *syncBuffer) int {
	return strings.Count(buffer.String(), "license activated, restarting")
}

func openMockDriver(
	ctx context.Context,
	logger *alamos.Logger,
	overrides ...driver.Config,
) *driver.Driver {
	GinkgoHelper()
	cfgs := append([]driver.Config{mockConfig(logger)}, overrides...)
	return MustSucceed(driver.Open(ctx, cfgs...))
}

// racingFS reports a failed rename after it renames, as when another Core writes the
// same binary first and the rename onto it fails.
type racingFS struct{ xfs.FS }

func (r racingFS) Sub(name string) (xfs.FS, error) {
	sub, err := r.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return racingFS{FS: sub}, nil
}

func (r racingFS) Rename(oldPath, newPath string) error {
	if err := r.FS.Rename(oldPath, newPath); err != nil {
		return err
	}
	return fstestutil.ErrFault
}

// hookedFS calls onRead before each read of the Driver binary.
type hookedFS struct {
	fs.FS
	onRead func()
}

func (h hookedFS) ReadFile(name string) ([]byte, error) {
	h.onRead()
	return fs.ReadFile(h.FS, name)
}

var _ = Describe("Integrations", func() {
	It("Should hold each integration that the Driver runs on some platform", func() {
		Expect(driver.Integrations()).To(Equal([]string{
			"arc",
			"can",
			"ethercat",
			"file",
			"http",
			"labjack",
			"logix",
			"modbus",
			"ni",
			"opc",
			"serial",
			"tcp",
			"udp",
			"websocket",
		}))
	})
})

var _ = Describe("Open", func() {
	Describe("contract", func() {
		It("Should return a non-nil driver on success", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			d := openMockDriver(ctx, logger)
			Expect(d).ToNot(BeNil())
			Expect(d.Close()).To(Succeed())
		})

		It(
			"Should return nil driver and kill the process promptly on timeout",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_DELAY_MS", "30000")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_DELAY_MS")).To(Succeed()) }()
				logger, _ := newTestLogger()
				start := time.Now()
				d, err := driver.Open(ctx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					FS:              mockFS,
					Insecure:        new(true),
					Address:         coreAddress,
					Keys:            keys,
					DB:              db,
					License:         licenses,
					RackKey:         rackKey,
					ParentDirname:   GinkgoT().TempDir(),
					BinaryDirname:   binaryDir(),
					StartTimeout:    100 * time.Millisecond,
					StopTimeout:     500 * time.Millisecond,
				})
				elapsed := time.Since(start)
				Expect(err).To(MatchError(ContainSubstring("timed out")))
				Expect(d).To(BeNil())
				// Open should return within StartTimeout + StopTimeout + some
				// margin. With a 30s mock delay, exceeding 5s here would indicate
				// the kill escalation is broken.
				Expect(elapsed).To(BeNumerically("<", 5*time.Second))
			},
		)

		It(
			"Should not count the extraction of the binary as part of the start",
			func(ctx SpecContext) {
				const startTimeout = 3 * time.Second
				logger, _ := newTestLogger()
				d := openMockDriver(ctx, logger, driver.Config{
					FS: hookedFS{FS: mockFS, onRead: func() {
						time.Sleep(startTimeout + 200*time.Millisecond)
					}},
					StartTimeout: startTimeout,
				})
				Expect(d.Close()).To(Succeed())
			},
		)

		It(
			"Should stop the start when the context is canceled during the extraction",
			func(ctx SpecContext) {
				openCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				logger, buffer := newTestLogger()
				Expect(driver.Open(openCtx, mockConfig(logger), driver.Config{
					// The extraction ends only after Open sees the cancel.
					FS: hookedFS{FS: mockFS, onRead: func() {
						defer GinkgoRecover()
						cancel()
						Eventually(buffer.String, 5*time.Second).Should(
							ContainSubstring("stopping embedded Driver"),
						)
					}},
					StartTimeout: time.Minute,
				})).Error().To(SatisfyAll(
					MatchError(context.Canceled),
					MatchError(ContainSubstring("failed to start embedded Driver")),
				))
			},
		)

		It(
			"Should return before the Driver starts when unlicensed",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_DELAY_MS", "30000")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_DELAY_MS")).To(Succeed()) }()
				logger, _ := newTestLogger()
				start := time.Now()
				d := openMockDriver(ctx, logger, driver.Config{
					License:      openUnlicensed(ctx),
					StartTimeout: 10 * time.Second,
					StopTimeout:  500 * time.Millisecond,
				})
				// An attached open would block for the whole start timeout.
				Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
				Expect(d.Close()).To(Succeed())
			},
		)

		It(
			"Should fail when unlicensed and the Driver cannot load",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_LOADER_ERROR", "1")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_LOADER_ERROR")).To(Succeed()) }()
				logger, _ := newTestLogger()
				start := time.Now()
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					License:      openUnlicensed(ctx),
					StartTimeout: time.Minute,
					StopTimeout:  500 * time.Millisecond,
				})).Error().To(SatisfyAll(
					MatchError(notLoaded, "driver.ErrNotLoaded"),
					MatchError(ContainSubstring(
						"embedded Driver did not start: driver: version `GLIBC_2.39' not found",
					)),
				))
				// The first exit ends the start, with no restart and no wait for the
				// start timeout.
				Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
			},
		)

		It(
			"Should name the error the Driver printed when it crashes on startup",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_FAIL_START", "1")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_FAIL_START")).To(Succeed()) }()
				logger, _ := newTestLogger()
				d, err := driver.Open(ctx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					FS:              mockFS,
					Insecure:        new(true),
					Address:         coreAddress,
					Keys:            keys,
					DB:              db,
					License:         licenses,
					RackKey:         rackKey,
					ParentDirname:   GinkgoT().TempDir(),
					BinaryDirname:   binaryDir(),
					StartTimeout:    500 * time.Millisecond,
					StopTimeout:     500 * time.Millisecond,
				})
				Expect(err).To(MatchError(
					"embedded Driver did not start: startup failure",
				))
				Expect(d).To(BeNil())
			},
		)

		It(
			"Should log a temp file of a run that it cannot remove",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_REMOVE_CONFIG", "1")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_REMOVE_CONFIG")).To(Succeed()) }()
				Expect(os.Setenv("MOCK_FAIL_START", "1")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_FAIL_START")).To(Succeed()) }()
				logger, buffer := newTestLogger()
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					StartTimeout: 500 * time.Millisecond,
					StopTimeout:  500 * time.Millisecond,
				})).Error().To(MatchError(
					"embedded Driver did not start: startup failure",
				))
				Eventually(buffer.String).Should(SatisfyAll(
					ContainSubstring("failed to remove Driver file"),
					ContainSubstring("config.json"),
				))
			},
		)

		It(
			"Should report a timeout for a Driver that logs an error and does not exit",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_LOG_ERROR", "1")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_LOG_ERROR")).To(Succeed()) }()
				Expect(os.Setenv("MOCK_DELAY_MS", "2000")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_DELAY_MS")).To(Succeed()) }()
				logger, _ := newTestLogger()
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					StartTimeout: 500 * time.Millisecond,
					StopTimeout:  100 * time.Millisecond,
				})).Error().To(MatchError(ContainSubstring("timed out")))
			},
		)

		It(
			"Should fail at once when the Driver cannot load",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_LOADER_ERROR", "1")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_LOADER_ERROR")).To(Succeed()) }()
				logger, _ := newTestLogger()
				start := time.Now()
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					StartTimeout: time.Minute,
					StopTimeout:  500 * time.Millisecond,
				})).Error().To(SatisfyAll(
					MatchError(notLoaded, "driver.ErrNotLoaded"),
					MatchError(ContainSubstring(
						"embedded Driver did not start: driver: version `GLIBC_2.39' not found",
					)),
				))
				// The first exit ends the start, with no restart and no wait for the
				// start timeout.
				Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
			},
		)

		It(
			"Should return nil driver on config validation failure",
			func(ctx SpecContext) {
				d, err := driver.Open(ctx, driver.Config{})
				Expect(
					err,
				).To(MatchError(ContainSubstring("insecure: must be non-nil")))
				Expect(d).To(BeNil())
			},
		)

		It("Should refuse a secrets folder that is not an absolute path", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			cfgs := []driver.Config{mockConfig(logger), {SecretsDir: "secrets"}}
			Expect(driver.Open(ctx, cfgs...)).Error().To(MatchError(
				ContainSubstring("secrets_dir: must be an absolute path"),
			))
		})

		It("Should return a non-nil driver when disabled", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			d := MustSucceed(driver.Open(ctx, driver.Config{
				Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
				Enabled:         new(false),
				Insecure:        new(true),
			}))
			Expect(d).ToNot(BeNil())
			Expect(d.Close()).To(Succeed())
		})

		It("Should report a bundled binary when assets holds one", func() {
			name := "driver"
			if runtime.GOOS == "windows" {
				name = "driver.exe"
			}
			_, err := os.Stat(filepath.Join("assets", name))
			Expect(driver.Bundled()).To(Equal(err == nil))
		})

		It("Should need no rack key when the binary is unavailable", func(
			ctx SpecContext,
		) {
			d := MustSucceed(driver.Open(ctx, driver.Config{
				FS:       fstest.MapFS{".gitkeep": &fstest.MapFile{}},
				Enabled:  new(true),
				Insecure: new(true),
			}))
			Expect(d.Close()).To(Succeed())
		})

		It(
			"Should return a non-nil no-op driver when the binary is unavailable",
			func(ctx SpecContext) {
				logger, buffer := newTestLogger()
				d := MustSucceed(driver.Open(ctx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					FS:              fstest.MapFS{".gitkeep": &fstest.MapFile{}},
					Insecure:        new(true),
					Address:         coreAddress,
					Keys:            keys,
					DB:              db,
					License:         licenses,
					RackKey:         rackKey,
					ParentDirname:   GinkgoT().TempDir(),
					BinaryDirname:   binaryDir(),
				}))
				Expect(d.Close()).To(Succeed())
				Expect(buffer.String()).To(ContainSubstring(
					"Core built without embedded Driver",
				))
			},
		)

		It(
			"Should return an error when the restart policy config is invalid",
			func(ctx SpecContext) {
				logger, _ := newTestLogger()
				Expect(driver.Open(ctx, driver.Config{
					Instrumentation:     alamos.New("test", alamos.WithLogger(logger)),
					FS:                  mockFS,
					Insecure:            new(true),
					Address:             coreAddress,
					Keys:                keys,
					DB:                  db,
					License:             licenses,
					RackKey:             rackKey,
					ParentDirname:       GinkgoT().TempDir(),
					BinaryDirname:       binaryDir(),
					RestartBaseInterval: -time.Second,
				})).Error().To(MatchError(ContainSubstring("base_interval")))
			},
		)

		It(
			"Should wrap the startup error when the context is canceled",
			func(ctx SpecContext) {
				canceledCtx, cancel := context.WithCancel(ctx)
				cancel()
				logger, _ := newTestLogger()
				Expect(driver.Open(canceledCtx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					FS:              mockFS,
					Insecure:        new(true),
					Address:         coreAddress,
					Keys:            keys,
					DB:              db,
					License:         licenses,
					RackKey:         rackKey,
					ParentDirname:   GinkgoT().TempDir(),
					BinaryDirname:   binaryDir(),
					StartTimeout:    2 * time.Second,
					StopTimeout:     500 * time.Millisecond,
				})).Error().
					To(MatchError(ContainSubstring("failed to start embedded Driver")))
			},
		)
	})

	Describe("startup failures", func() {
		DescribeTable(
			"Should fail to start when the binary cannot be extracted",
			func(ctx SpecContext, opt fstestutil.FaultyFSOption) {
				logger, _ := newTestLogger()
				binDir := binaryDir()
				binFS := fstestutil.WrapFaultyFS(xfs.Default, opt)
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					BinaryDirname: binDir,
					BinaryFS:      binFS,
				})).Error().To(MatchError(fstestutil.ErrFault))
				Expect(binFS.OpenFiles()).To(BeZero())
				Expect(os.ReadDir(binDir)).To(BeEmpty())
			},
			Entry("stat", fstestutil.WithFailStat()),
			Entry("create", fstestutil.WithFailOpen()),
			Entry("write", fstestutil.WithFailWrite()),
			Entry("rename", fstestutil.WithFailRename()),
		)

		It(
			"Should fail to start when the filesystem refuses to open the binary",
			func(ctx SpecContext) {
				logger, _ := newTestLogger()
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					FS: deniedFS{},
				})).Error().To(MatchError(fs.ErrPermission))
			},
		)

		It(
			"Should fail to start when the binary directory cannot be created",
			func(ctx SpecContext) {
				logger, _ := newTestLogger()
				blocker := filepath.Join(GinkgoT().TempDir(), "blocker")
				Expect(os.WriteFile(blocker, []byte("x"), 0o644)).To(Succeed())
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					BinaryDirname: filepath.Join(blocker, "sub"),
				})).Error().To(MatchError(syscall.ENOTDIR))
			},
		)

		It(
			"Should fail to start when the working directory cannot be created",
			func(ctx SpecContext) {
				logger, _ := newTestLogger()
				blocker := filepath.Join(GinkgoT().TempDir(), "blocker")
				Expect(os.WriteFile(blocker, []byte("x"), 0o644)).To(Succeed())
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					ParentDirname: filepath.Join(blocker, "sub"),
				})).Error().To(MatchError(syscall.ENOTDIR))
			},
		)
	})

	Describe("behavior", func() {
		It("Should pass --debug flag when enabled", func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			d := openMockDriver(ctx, logger, driver.Config{Debug: new(true)})
			Expect(d.Close()).To(Succeed())
			Expect(buffer.String()).To(ContainSubstring("debug mode enabled"))
		})

		It("Should log the time of each launch stage", func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			d := openMockDriver(ctx, logger)
			Expect(d.Close()).To(Succeed())
			Expect(buffer.String()).To(And(
				MatchRegexp(`"extracted Driver binary".*"size":\d+,"reused":false`),
				MatchRegexp(`"started Driver process","pid":\d+,"duration"`),
				ContainSubstring(`"Driver wrote its first output","since_start"`),
			))
		})

		It("Should log the first output when it is a loader message", func(
			ctx SpecContext,
		) {
			Expect(os.Setenv("MOCK_LOADER_ERROR", "1")).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_LOADER_ERROR")).To(Succeed()) }()
			logger, buffer := newTestLogger()
			Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
				License:     openUnlicensed(ctx),
				StopTimeout: 500 * time.Millisecond,
			})).Error().To(MatchError(notLoaded, "driver.ErrNotLoaded"))
			Expect(buffer.String()).To(
				ContainSubstring(`"Driver wrote its first output","since_start"`),
			)
		})

		It("Should point the Driver at the trust anchors it is given", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			envFile := filepath.Join(GinkgoT().TempDir(), "env")
			Expect(os.Setenv("MOCK_ENV_DUMP_FILE", envFile)).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_ENV_DUMP_FILE")).To(Succeed()) }()
			anchors := []byte("-----BEGIN CERTIFICATE-----\nanchors\n")
			d := openMockDriver(ctx, logger, driver.Config{
				Insecure:        new(false),
				ParentDirname:   dir,
				TrustAnchorsPEM: anchors,
			})
			Expect(readDriverConnection(dir)).To(HaveKeyWithValue("insecure", false))
			anchorFile := filepath.Join(dir, "driver", "trust-anchors.pem")
			Expect(
				fs.ReadFile(os.DirFS(dir), "driver/trust-anchors.pem"),
			).To(Equal(anchors))
			Expect(os.ReadFile(filepath.Clean(envFile))).To(ContainSubstring(
				"GRPC_DEFAULT_SSL_ROOTS_FILE_PATH=" + anchorFile,
			))
			Expect(d.Close()).To(Succeed())
		})

		It("Should hide the connection variables of another Driver", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			envFile := filepath.Join(GinkgoT().TempDir(), "env")
			GinkgoT().Setenv("MOCK_ENV_DUMP_FILE", envFile)
			hidden := []string{
				"SYNNAX_DRIVER_HOST",
				"SYNNAX_DRIVER_PORT",
				"SYNNAX_DRIVER_USERNAME",
				"SYNNAX_DRIVER_PASSWORD",
				"SYNNAX_DRIVER_API_KEY",
				"SYNNAX_DRIVER_INSECURE",
				"SYNNAX_DRIVER_SECURE",
				"SYNNAX_DRIVER_CA_CERT",
			}
			for _, name := range hidden {
				GinkgoT().Setenv(name, "other")
			}
			GinkgoT().Setenv("SYNNAX_DRIVER_KEEPALIVE_TIME", "10")
			d := openMockDriver(ctx, logger, driver.Config{})
			env := string(MustSucceed(os.ReadFile(filepath.Clean(envFile))))
			Expect(d.Close()).To(Succeed())
			for _, name := range hidden {
				Expect(env).ToNot(ContainSubstring(name + "="))
			}
			Expect(env).To(ContainSubstring("SYNNAX_DRIVER_KEEPALIVE_TIME=10"))
		})

		It("Should give the Driver the secrets folder of its rack", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			secrets := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{
				ParentDirname: dir,
				SecretsDir:    secrets,
			})
			cfg := readDriverConfig(dir)
			Expect(d.Close()).To(Succeed())
			Expect(cfg).To(HaveKeyWithValue("secrets_dir", secrets))
		})

		It("Should give the Driver each integration of the platform by default", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{ParentDirname: dir})
			cfg := readDriverConfig(dir)
			Expect(d.Close()).To(Succeed())
			Expect(cfg["integrations"]).To(ContainElements("arc", "http", "opc"))
			Expect(cfg["integrations"]).ToNot(ContainElement("kafka"))
		})

		It("Should give the Driver CAN only on the platforms that build it", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{ParentDirname: dir})
			cfg := readDriverConfig(dir)
			Expect(d.Close()).To(Succeed())
			if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
				Expect(cfg["integrations"]).To(ContainElement("can"))
			} else {
				Expect(cfg["integrations"]).ToNot(ContainElement("can"))
			}
		})

		It("Should give the Driver each enabled integration once", func(
			ctx SpecContext,
		) {
			logger, buffer := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{
				ParentDirname:       dir,
				EnabledIntegrations: []string{"http", "kafka", "http"},
			})
			cfg := readDriverConfig(dir)
			Expect(d.Close()).To(Succeed())
			Expect(cfg["integrations"]).To(Equal([]any{"http"}))
			Expect(buffer.String()).To(SatisfyAll(
				ContainSubstring("integration is not available on this platform"),
				ContainSubstring(`"integration":"kafka"`),
			))
		})

		It("Should leave out each disabled integration", func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{
				ParentDirname:        dir,
				DisabledIntegrations: []string{"http", "sift"},
			})
			cfg := readDriverConfig(dir)
			Expect(d.Close()).To(Succeed())
			Expect(cfg["integrations"]).To(ContainElement("arc"))
			Expect(cfg["integrations"]).ToNot(ContainElement("http"))
			Expect(buffer.String()).To(ContainSubstring(`"integration":"sift"`))
		})

		It("Should give the Driver no secrets folder when none is set", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{ParentDirname: dir})
			cfg := readDriverConfig(dir)
			Expect(d.Close()).To(Succeed())
			Expect(cfg).ToNot(HaveKey("secrets_dir"))
		})

		It("Should give the Driver the host and port of an IPv6 address", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{
				ParentDirname: dir,
				Address:       net.Address{Host: "::1", Port: new(uint16(9091))},
			})
			conn := readDriverConnection(dir)
			Expect(d.Close()).To(Succeed())
			Expect(conn).To(HaveKeyWithValue("host", "::1"))
			Expect(conn).To(HaveKeyWithValue("port", BeNumerically("==", 9091)))
		})

		It("Should reject an address with no port", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
				Address: net.Address{Host: "localhost"},
			})).Error().To(MatchError(ContainSubstring("address.port")))
		})

		It("Should give the Driver an API key for its rack", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{ParentDirname: dir})
			conn := readDriverConnection(dir)
			apiKey := readStateKey(filepath.Join(dir, "driver", "state.json"))
			Expect(d.Close()).To(Succeed())
			Expect(conn).ToNot(HaveKey("username"))
			Expect(conn).ToNot(HaveKey("password"))
			Expect(conn).ToNot(HaveKey("api_key"))
			Expect(authenticate(ctx, apiKey).Subject).To(Equal(rackKey.ResourceID()))
		})

		It("Should give the Driver a key that lasts the maximum key lifetime", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{ParentDirname: dir})
			apiKey := readStateKey(filepath.Join(dir, "driver", "state.json"))
			Expect(d.Close()).To(Succeed())
			id := authenticate(ctx, apiKey)
			var k apikey.APIKey
			Expect(keys.NewRetrieve().
				Where(apikey.MatchKeys(id.Credential)).
				Entry(&k).
				Exec(ctx, db)).To(Succeed())
			Expect(k.Expires).To(Equal(
				telem.NewTimeStamp(keyClock.Now()).Add(maxKeyLifetime),
			))
		})

		It("Should reuse its API key across Core processes", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			start := func() string {
				GinkgoHelper()
				Expect(openMockDriver(ctx, logger, driver.Config{
					ParentDirname: GinkgoT().TempDir(),
					BinaryDirname: binaryDir(),
					KeyDirname:    keyDir,
				}).Close()).To(Succeed())
				return readSavedKey(keyDir)
			}
			Expect(start()).To(Equal(start()))
		})

		It("Should create a new API key when the Core refuses the saved one", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			cfg := driver.Config{KeyDirname: keyDir}
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			first := readSavedKey(keyDir)
			id := authenticate(ctx, first)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return keys.NewWriter(tx).Delete(ctx, id.Credential)
			})).To(Succeed())
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			second := readSavedKey(keyDir)
			Expect(second).ToNot(Equal(first))
			Expect(authenticate(ctx, second).Subject).To(Equal(rackKey.ResourceID()))
		})

		It("Should reuse a key that the Driver rotated", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			cfg := driver.Config{KeyDirname: keyDir}
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			var rotated string
			saved := readSavedKey(keyDir)
			id := authenticate(ctx, saved)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				_, rotated, err = keys.NewWriter(tx).Rotate(ctx, id.Credential, saved)
				return err
			})).To(Succeed())
			writeStateKey(keptState(keyDir), rotated)
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			Expect(readSavedKey(keyDir)).To(Equal(rotated))
			Expect(embeddedKeys(ctx)).To(HaveLen(1))
		})

		It("Should replace a damaged state with a new key", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			Expect(os.MkdirAll(filepath.Dir(keptState(keyDir)), 0o700)).To(Succeed())
			Expect(os.WriteFile(keptState(keyDir), []byte(`{"conn_par`), 0o600)).
				To(Succeed())
			Expect(openMockDriver(ctx, logger, driver.Config{KeyDirname: keyDir}).
				Close()).To(Succeed())
			Expect(authenticate(ctx, readSavedKey(keyDir)).Subject).
				To(Equal(rackKey.ResourceID()))
		})

		It("Should not start when it cannot read the state", func(ctx SpecContext) {
			if runtime.GOOS == "windows" {
				Skip("Windows reports another error for a read of a directory")
			}
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			Expect(os.MkdirAll(keptState(keyDir), 0o700)).To(Succeed())
			Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
				KeyDirname: keyDir,
			})).Error().To(MatchError(ContainSubstring("is a directory")))
		})

		It(
			"Should delete the new API key when it cannot save it",
			func(ctx SpecContext) {
				logger, _ := newTestLogger()
				keyDir := GinkgoT().TempDir()
				blockState(keyDir)
				Expect(driver.Open(ctx, mockConfig(logger), driver.Config{
					KeyDirname: keyDir,
				})).Error().To(MatchError(os.ErrExist))
				Expect(embeddedKeys(ctx)).To(BeEmpty())
			},
		)

		It("Should make the state readable by its owner alone", func(ctx SpecContext) {
			if runtime.GOOS == "windows" {
				Skip("Windows does not use Unix permission bits")
			}
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			cfg := driver.Config{KeyDirname: keyDir}
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			Expect(MustSucceed(os.Stat(keptState(keyDir))).Mode().Perm()).
				To(Equal(os.FileMode(0o600)))
			Expect(os.Chmod(keptState(keyDir), 0o640)).To(Succeed())
			Expect(os.Chmod(filepath.Dir(keptState(keyDir)), 0o750)).To(Succeed())
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			Expect(MustSucceed(os.Stat(keptState(keyDir))).Mode().Perm()).
				To(Equal(os.FileMode(0o600)))
			Expect(MustSucceed(os.Stat(filepath.Dir(keptState(keyDir)))).Mode().Perm()).
				To(Equal(os.FileMode(0o700)))
		})

		It("Should delete the embedded Driver keys that no Driver logs in with", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			Expect(os.WriteFile(
				filepath.Join(keyDir, "embedded-driver-key"),
				[]byte("syk_legacy"),
				0o600,
			)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := keys.NewWriter(tx).Create(
					ctx,
					rackKey.ResourceID(),
					"Embedded Driver",
					apikey.Expiry{},
				)
				return err
			})).To(Succeed())
			Expect(openMockDriver(ctx, logger, driver.Config{KeyDirname: keyDir}).
				Close()).To(Succeed())
			saved := authenticate(ctx, readSavedKey(keyDir))
			Expect(embeddedKeys(ctx)).To(ConsistOf(
				HaveField("Key", saved.Credential),
			))
			Expect(filepath.Join(keyDir, "embedded-driver-key")).
				ToNot(BeAnExistingFile())
		})

		It("Should delete the API key it could not save", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			keyDir := GinkgoT().TempDir()
			blockState(keyDir)
			before := embeddedKeys(ctx)
			Expect(driver.Open(ctx, driver.Config{
				Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
				FS:              mockFS,
				Insecure:        new(true),
				Address:         coreAddress,
				ParentDirname:   GinkgoT().TempDir(),
				BinaryDirname:   binaryDir(),
				KeyDirname:      keyDir,
				Keys:            keys,
				DB:              db,
				License:         licenses,
				RackKey:         rackKey,
			})).Error().To(MatchError(os.ErrExist))
			for _, k := range embeddedKeys(ctx) {
				Expect(before).To(ContainElement(k))
			}
		})

		It("Should keep the Driver's state inside its working directory", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			d := openMockDriver(ctx, logger, driver.Config{ParentDirname: dir})
			Expect(filepath.Join(dir, "driver", "state.json")).To(BeAnExistingFile())
			Expect(d.Close()).To(Succeed())
		})

		It("Should reuse the extracted binary across Core processes", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			// Each open gets its own work directory, as each Core process does.
			cfg := driver.Config{BinaryDirname: binaryDir()}
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			first := MustSucceed(os.Stat(extractedBinary(cfg.BinaryDirname)))
			Expect(openMockDriver(ctx, logger, cfg).Close()).To(Succeed())
			second := MustSucceed(os.Stat(extractedBinary(cfg.BinaryDirname)))
			Expect(os.SameFile(first, second)).To(BeTrue())
		})

		It("Should replace the extracted binary when the binary changes", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			binDir := binaryDir()
			Expect(openMockDriver(ctx, logger, driver.Config{BinaryDirname: binDir}).
				Close()).To(Succeed())
			old := extractedBinary(binDir)
			changed := append(
				MustSucceed(fs.ReadFile(mockFS, driverName())),
				[]byte("changed")...,
			)
			Expect(openMockDriver(ctx, logger, driver.Config{
				BinaryDirname: binDir,
				FS:            fstest.MapFS{driverName(): {Data: changed}},
			}).Close()).To(Succeed())
			Expect(old).ToNot(BeAnExistingFile())
			Expect(os.ReadFile(extractedBinary(binDir))).To(Equal(changed))
		})

		DescribeTable(
			"Should remove old binaries and keep other files",
			func(ctx SpecContext, prefix string) {
				logger, _ := newTestLogger()
				// A '[' is pattern syntax to filepath.Glob.
				binDir := filepath.Join(binaryDir(), "cache[")
				Expect(os.Mkdir(binDir, 0o700)).To(Succeed())
				name := prefix + "0000000000000000" + filepath.Ext(driverName())
				stale := filepath.Join(binDir, name)
				Expect(os.WriteFile(stale, []byte("old"), 0o700)).To(Succeed())
				temp := filepath.Join(binDir, name+".123.tmp")
				Expect(os.WriteFile(temp, []byte("partial"), 0o600)).To(Succeed())
				other := filepath.Join(binDir, prefix+"notes"+filepath.Ext(name))
				Expect(os.WriteFile(other, []byte("other"), 0o600)).To(Succeed())
				Expect(
					openMockDriver(ctx, logger, driver.Config{BinaryDirname: binDir}).
						Close(),
				).To(Succeed())
				Expect(stale).ToNot(BeAnExistingFile())
				Expect(temp).To(BeAnExistingFile())
				Expect(other).To(BeAnExistingFile())
				Expect(os.Remove(other)).To(Succeed())
				Expect(extractedBinary(binDir)).To(BeAnExistingFile())
			},
			Entry("with the current name", "synnax-driver-"),
			Entry("with the name from a Core up to 0.62", "driver-"),
		)

		DescribeTable(
			"Should start when old binaries cannot be cleaned up",
			func(ctx SpecContext, opt fstestutil.FaultyFSOption, message string) {
				logger, buffer := newTestLogger()
				binDir := binaryDir()
				stale := filepath.Join(binDir, oldBinaryName())
				Expect(os.WriteFile(stale, []byte("old"), 0o700)).To(Succeed())
				Expect(openMockDriver(ctx, logger, driver.Config{
					BinaryDirname: binDir,
					BinaryFS:      fstestutil.WrapFaultyFS(xfs.Default, opt),
				}).Close()).To(Succeed())
				Expect(stale).To(BeAnExistingFile())
				Expect(buffer.String()).To(ContainSubstring(message))
			},
			Entry(
				"list",
				fstestutil.WithFailList(),
				"failed to list old Driver binaries",
			),
			Entry(
				"remove",
				fstestutil.WithFailRemove(),
				"failed to remove old Driver binary",
			),
		)

		It("Should use a binary that another Core wrote first", func(
			ctx SpecContext,
		) {
			logger, _ := newTestLogger()
			binDir := binaryDir()
			Expect(openMockDriver(ctx, logger, driver.Config{
				BinaryDirname: binDir,
				BinaryFS:      racingFS{FS: xfs.Default},
			}).Close()).To(Succeed())
			Expect(os.ReadDir(binDir)).To(HaveLen(1))
			Expect(extractedBinary(binDir)).To(BeAnExistingFile())
		})

		It("Should write no trust anchors in insecure mode", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			dir := GinkgoT().TempDir()
			envFile := filepath.Join(GinkgoT().TempDir(), "env")
			Expect(os.Setenv("MOCK_ENV_DUMP_FILE", envFile)).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_ENV_DUMP_FILE")).To(Succeed()) }()
			d := openMockDriver(ctx, logger, driver.Config{
				ParentDirname:   dir,
				TrustAnchorsPEM: []byte("-----BEGIN CERTIFICATE-----\nanchors\n"),
			})
			Expect(readDriverConnection(dir)).To(HaveKeyWithValue("insecure", true))
			Expect(filepath.Join(dir, "driver", "trust-anchors.pem")).
				ToNot(BeAnExistingFile())
			Expect(os.ReadFile(filepath.Clean(envFile))).
				ToNot(ContainSubstring("GRPC_DEFAULT_SSL_ROOTS_FILE_PATH"))
			Expect(d.Close()).To(Succeed())
		})
	})
})

func driverName() string {
	if runtime.GOOS == "windows" {
		return "driver.exe"
	}
	return "driver"
}

// oldBinaryName returns the name of a binary that another Driver version extracted.
func oldBinaryName() string {
	return "synnax-driver-0000000000000000" + filepath.Ext(driverName())
}

// extractedBinary returns the path of the only Driver binary in binDir.
func extractedBinary(binDir string) string {
	GinkgoHelper()
	var binaries []string
	for _, e := range MustSucceed(os.ReadDir(binDir)) {
		if strings.HasPrefix(e.Name(), "synnax-driver-") &&
			!strings.HasSuffix(e.Name(), ".tmp") {
			binaries = append(binaries, filepath.Join(binDir, e.Name()))
		}
	}
	Expect(binaries).To(HaveLen(1))
	return binaries[0]
}

// authenticate returns the identity the API key logs in as.
func authenticate(ctx context.Context, key string) auth.Identity {
	GinkgoHelper()
	return MustSucceed(keys.Authenticate(ctx, auth.Proof{
		Variant: auth.APIKeyProof{APIKeyCredentials: auth.APIKeyCredentials{Key: key}},
	}))
}

// readStateKey returns the API key in the persisted state file at path.
func readStateKey(path string) string {
	GinkgoHelper()
	var state map[string]string
	Expect(json.Unmarshal(MustSucceed(os.ReadFile(filepath.Clean(path))), &state)).
		To(Succeed())
	var conn map[string]any
	Expect(json.Unmarshal([]byte(state["conn_params"]), &conn)).To(Succeed())
	key, ok := conn["api_key"].(string)
	Expect(ok).To(BeTrue())
	return key
}

// writeStateKey saves key as the API key in the persisted state file at path, as the
// Driver does after it rotates its key.
func writeStateKey(path, key string) {
	GinkgoHelper()
	conn := MustSucceed(json.Marshal(map[string]any{"api_key": key, "port": 9090}))
	state := MustSucceed(json.Marshal(map[string]string{"conn_params": string(conn)}))
	Expect(os.WriteFile(path, state, 0o600)).To(Succeed())
}

// blockState makes each write of the state file that the Driver keeps in keyDir fail,
// with a folder that is not empty in the place of the new file.
func blockState(keyDir string) {
	GinkgoHelper()
	Expect(os.MkdirAll(filepath.Join(keptState(keyDir)+".tmp", "full"), 0o700)).
		To(Succeed())
}

// keptState returns the state file that the Driver keeps in keyDir.
func keptState(keyDir string) string {
	return filepath.Join(keyDir, "embedded-driver", "state.json")
}

// readSavedKey returns the API key that the Driver keeps in keyDir.
func readSavedKey(keyDir string) string {
	GinkgoHelper()
	return readStateKey(keptState(keyDir))
}

// embeddedKeys returns the embedded Driver keys of the test rack.
func embeddedKeys(ctx context.Context) []apikey.APIKey {
	GinkgoHelper()
	var rackKeys []apikey.APIKey
	Expect(keys.NewRetrieve().
		Where(apikey.MatchSubjects(rackKey.ResourceID())).
		Entries(&rackKeys).
		Exec(ctx, db)).To(Succeed())
	return lo.Filter(rackKeys, func(k apikey.APIKey, _ int) bool {
		return k.Name == "Embedded Driver"
	})
}

// readDriverConfig returns the config file the Driver was started with. It must be
// called while the Driver is running, since the file is removed once the process
// exits.
func readDriverConfig(parentDirname string) map[string]any {
	GinkgoHelper()
	b := MustSucceed(fs.ReadFile(os.DirFS(parentDirname), "driver/config.json"))
	var cfg map[string]any
	Expect(json.Unmarshal(b, &cfg)).To(Succeed())
	return cfg
}

// readDriverConnection returns the connection block of the config file the Driver was
// started with, under the same rule as readDriverConfig.
func readDriverConnection(parentDirname string) map[string]any {
	GinkgoHelper()
	conn, ok := readDriverConfig(parentDirname)["connection"].(map[string]any)
	Expect(ok).To(BeTrue())
	return conn
}

var _ = Describe("license", func() {
	It(
		"Should restart the Driver once when a license activates",
		func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			svc := openUnlicensed(ctx)
			d := openMockDriver(ctx, logger, driver.Config{License: svc})
			Eventually(countStarts(buffer)).Should(Equal(1))
			activate(ctx, svc)
			Eventually(countStarts(buffer)).Should(Equal(2))
			activate(ctx, svc)
			Expect(countRestartRequests(buffer)).To(Equal(1))
			Consistently(countStarts(buffer), 100*time.Millisecond).Should(Equal(2))
			Expect(buffer.String()).ToNot(ContainSubstring("exited unexpectedly"))
			Expect(d.Close()).To(Succeed())
		},
	)

	It(
		"Should give a relaunched Driver a new key when its key stopped working",
		func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			dir := GinkgoT().TempDir()
			statePath := filepath.Join(dir, "driver", "state.json")
			svc := openUnlicensed(ctx)
			d := openMockDriver(ctx, logger, driver.Config{
				License:       svc,
				ParentDirname: dir,
			})
			Eventually(countStarts(buffer)).Should(Equal(1))
			first := readStateKey(statePath)
			credential := authenticate(ctx, first).Credential
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return keys.NewWriter(tx).Delete(ctx, credential)
			})).To(Succeed())
			activate(ctx, svc)
			Eventually(countStarts(buffer)).Should(Equal(2))
			second := readStateKey(statePath)
			Expect(second).ToNot(Equal(first))
			Expect(authenticate(ctx, second).Subject).To(Equal(rackKey.ResourceID()))
			Expect(d.Close()).To(Succeed())
		},
	)

	It(
		"Should not restart the Driver when the Core starts licensed",
		func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			svc := openUnlicensed(ctx)
			activate(ctx, svc)
			d := openMockDriver(ctx, logger, driver.Config{License: svc})
			activate(ctx, svc)
			Eventually(countStarts(buffer)).Should(Equal(1))
			Expect(countRestartRequests(buffer)).To(BeZero())
			Consistently(countStarts(buffer), 100*time.Millisecond).Should(Equal(1))
			Expect(d.Close()).To(Succeed())
		},
	)

	It(
		"Should restart the Driver again when a lost license activates",
		func(ctx SpecContext) {
			logger, buffer := newTestLogger()
			svc := openUnlicensed(ctx)
			jti := activate(ctx, svc)
			d := openMockDriver(ctx, logger, driver.Config{License: svc})
			Eventually(countStarts(buffer)).Should(Equal(1))
			Expect(svc.Deactivate(ctx, jti)).
				ToNot(HaveField("State", license.StateOk))
			Expect(countRestartRequests(buffer)).To(BeZero())
			Consistently(countStarts(buffer), 100*time.Millisecond).Should(Equal(1))
			activate(ctx, svc)
			Eventually(countStarts(buffer)).Should(Equal(2))
			Expect(d.Close()).To(Succeed())
		},
	)

	It("Should stop cleanly when closed during a restart", func(ctx SpecContext) {
		logger, buffer := newTestLogger()
		svc := openUnlicensed(ctx)
		d := openMockDriver(ctx, logger, driver.Config{
			License:     svc,
			StopTimeout: 500 * time.Millisecond,
		})
		activate(ctx, svc)
		Expect(d.Close()).To(Succeed())
		Expect(buffer.String()).ToNot(ContainSubstring("exited unexpectedly"))
	})
})

var _ = Describe("restart", func() {
	It(
		"Should restart and recover after transient startup crashes",
		func(ctx SpecContext) {
			crashFile := filepath.Join(GinkgoT().TempDir(), "crashes")
			Expect(os.WriteFile(crashFile, []byte("2"), 0o644)).To(Succeed())
			Expect(os.Setenv("MOCK_CRASH_COUNT_FILE", crashFile)).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_CRASH_COUNT_FILE")).To(Succeed()) }()
			logger, buffer := newTestLogger()
			d := openMockDriver(ctx, logger, driver.Config{
				StartTimeout:        5 * time.Second,
				RestartBaseInterval: time.Millisecond,
				RestartMaxRetries:   10,
			})
			Expect(d).ToNot(BeNil())
			Expect(d.Close()).To(Succeed())
			Expect(strings.Count(buffer.String(), "exited unexpectedly")).
				To(BeNumerically(">=", 2))
		},
	)

	It("Should give up after exceeding the restart limit", func(ctx SpecContext) {
		crashFile := filepath.Join(GinkgoT().TempDir(), "crashes")
		Expect(os.WriteFile(crashFile, []byte("10"), 0o644)).To(Succeed())
		Expect(os.Setenv("MOCK_CRASH_COUNT_FILE", crashFile)).To(Succeed())
		defer func() { Expect(os.Unsetenv("MOCK_CRASH_COUNT_FILE")).To(Succeed()) }()
		logger, buffer := newTestLogger()
		d, err := driver.Open(ctx, driver.Config{
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
			FS:              mockFS,
			Insecure:        new(true),
			Address:         coreAddress,
			Keys:            keys,
			DB:              db,
			License:         licenses,
			RackKey:         rackKey,
			ParentDirname:   GinkgoT().TempDir(),
			BinaryDirname:   binaryDir(),
			// The Driver never starts, so Open returns as soon as the policy gives up.
			// StartTimeout only has to outlast three subprocess launches on a loaded
			// machine; it is never actually waited out.
			StartTimeout:        time.Minute,
			StopTimeout:         500 * time.Millisecond,
			RestartBaseInterval: time.Millisecond,
			RestartMaxRetries:   2,
		})
		Expect(err).To(MatchError(ContainSubstring(
			"exceeded restart limit: simulated startup crash",
		)))
		Expect(d).To(BeNil())
		Expect(buffer.String()).To(ContainSubstring("exceeded restart limit"))
	})

	It(
		"Should restart a Driver that loaded and then cannot load again",
		func(ctx SpecContext) {
			loaderErrFile := filepath.Join(GinkgoT().TempDir(), "loader_error")
			Expect(os.Setenv("MOCK_LOADER_ERROR_FILE", loaderErrFile)).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_LOADER_ERROR_FILE")).To(Succeed()) }()
			Expect(os.Setenv("MOCK_EXIT_AFTER_MS", "100")).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_EXIT_AFTER_MS")).To(Succeed()) }()
			logger, buffer := newTestLogger()
			d := openMockDriver(ctx, logger, driver.Config{
				StartTimeout:        5 * time.Second,
				RestartBaseInterval: time.Millisecond,
				RestartMaxRetries:   2,
			})
			Expect(os.WriteFile(loaderErrFile, nil, 0o644)).To(Succeed())
			Eventually(buffer.String, 5*time.Second).Should(ContainSubstring(
				"exceeded restart limit: driver: version `GLIBC_2.39' not found",
			))
			Expect(buffer.String()).ToNot(ContainSubstring("did not start"))
			Expect(d.Close()).To(MatchError(ContainSubstring("exceeded restart limit")))
		},
	)

	DescribeTable(
		"Should restart a Driver that crashes before its first log line",
		func(ctx SpecContext, licensed bool) {
			Expect(os.Setenv("MOCK_CRASH_BANNER", "1")).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_CRASH_BANNER")).To(Succeed()) }()
			logger, _ := newTestLogger()
			cfg := mockConfig(logger)
			if !licensed {
				cfg.License = openUnlicensed(ctx)
			}
			Expect(driver.Open(ctx, cfg, driver.Config{
				StartTimeout:        time.Minute,
				StopTimeout:         500 * time.Millisecond,
				RestartBaseInterval: time.Millisecond,
				RestartMaxRetries:   2,
			})).Error().To(SatisfyAll(
				Not(MatchError(notLoaded, "driver.ErrNotLoaded")),
				MatchError(ContainSubstring(
					"exceeded restart limit: *** driver crashed: SIGSEGV",
				)),
			))
		},
		Entry("licensed", true),
		Entry("unlicensed", false),
	)

	It("Should launch the same binary after a restart", func(ctx SpecContext) {
		Expect(os.Setenv("MOCK_EXIT_AFTER_MS", "100")).To(Succeed())
		defer func() { Expect(os.Unsetenv("MOCK_EXIT_AFTER_MS")).To(Succeed()) }()
		logger, buffer := newTestLogger()
		binDir := binaryDir()
		d := openMockDriver(ctx, logger, driver.Config{
			BinaryDirname:       binDir,
			StartTimeout:        5 * time.Second,
			RestartBaseInterval: time.Millisecond,
		})
		first := MustSucceed(os.Stat(extractedBinary(binDir)))
		Eventually(func() int {
			return strings.Count(buffer.String(), "started successfully")
		}, 5*time.Second).Should(BeNumerically(">=", 2))
		Expect(d.Close()).To(Succeed())
		Expect(os.SameFile(first, MustSucceed(os.Stat(extractedBinary(binDir))))).
			To(BeTrue())
	})

	It("Should not restart after a graceful stop", func(ctx SpecContext) {
		logger, buffer := newTestLogger()
		d := openMockDriver(ctx, logger)
		Expect(d.Close()).To(Succeed())
		Expect(buffer.String()).ToNot(ContainSubstring("exited unexpectedly"))
	})

	It(
		"Should not panic when a restarted driver re-signals startup",
		func(ctx SpecContext) {
			Expect(os.Setenv("MOCK_EXIT_AFTER_MS", "100")).To(Succeed())
			defer func() { Expect(os.Unsetenv("MOCK_EXIT_AFTER_MS")).To(Succeed()) }()
			logger, buffer := newTestLogger()
			d := openMockDriver(ctx, logger, driver.Config{
				StartTimeout:        5 * time.Second,
				RestartBaseInterval: time.Millisecond,
			})
			Expect(d).ToNot(BeNil())
			// Each run starts then crashes, so the supervisor restarts and the
			// restarted run re-emits "started successfully". The shared startup channel
			// must not be closed twice: on the bug this panics in the pipe goroutine
			// before the second startup line is logged, so the count never reaches two.
			Eventually(func() int {
				return strings.Count(buffer.String(), "started successfully")
			}, 5*time.Second).Should(BeNumerically(">=", 2))
			Expect(d.Close()).To(Succeed())
			Expect(buffer.String()).ToNot(ContainSubstring("close of closed channel"))
		},
	)
})

var _ = Describe("Close", func() {
	Describe("contract", func() {
		It("Should shut down cleanly after successful Open", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			d := openMockDriver(ctx, logger)
			Expect(d.Close()).To(Succeed())
		})

		It("Should be idempotent on an enabled driver", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			d := openMockDriver(ctx, logger)
			Expect(d.Close()).To(Succeed())
			Expect(d.Close()).To(Succeed())
		})

		It(
			"Should handle a driver crash after successful startup",
			func(ctx SpecContext) {
				Expect(os.Setenv("MOCK_EXIT_AFTER_MS", "100")).To(Succeed())
				defer func() { Expect(os.Unsetenv("MOCK_EXIT_AFTER_MS")).To(Succeed()) }()
				logger, _ := newTestLogger()
				d := openMockDriver(ctx, logger)
				time.Sleep(200 * time.Millisecond)
				Expect(d.Close()).To(Succeed())
			},
		)

		It("Should be idempotent on a disabled driver", func(ctx SpecContext) {
			logger, _ := newTestLogger()
			d := MustSucceed(driver.Open(ctx, driver.Config{
				Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
				Enabled:         new(false),
				Insecure:        new(true),
			}))
			Expect(d.Close()).To(Succeed())
			Expect(d.Close()).To(Succeed())
		})
	})
})

// deniedFS refuses to open any file.
type deniedFS struct{}

func (deniedFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }
