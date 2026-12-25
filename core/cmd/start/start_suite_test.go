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
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// coreEnv makes the test binary run as the Core instead of running the specs.
const coreEnv = "SYNNAX_START_TEST_CORE"

// serviceEnv makes the Core that coreEnv starts a service. Its value is the error of
// the check before a restart, or "ok" for none, or "lost" when the system does not say
// whether the Core is a service.
const serviceEnv = "SYNNAX_START_TEST_SERVICE"

func fakeService(value string) (*start.Service, error) {
	if value == "lost" {
		return nil, errors.New("the system does not answer")
	}
	return &start.Service{
		Describe: func() (string, error) { return "a service of the specs", nil },
		CheckRestart: func() error {
			if value == "ok" {
				return nil
			}
			return errors.New(value)
		},
	}, nil
}

// TestMain runs the Core when coreEnv is set, so specs can start a real Core process
// from this binary without building one.
func TestMain(m *testing.M) {
	opts := start.Options{WeakPasswordHashes: true}
	if value := os.Getenv(serviceEnv); value != "" {
		opts.Service = func() (*start.Service, error) { return fakeService(value) }
		msgpack.RegisterUUID()
		os.Exit(exit.Code(cmd.NewCmd(opts).Execute()))
	}
	if os.Getenv(coreEnv) != "" {
		cmd.RunMain(opts)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// launchCore launches a Core with in-memory storage and the given extra flags. It
// returns the Core's session and the writing end of its stdin.
func launchCore(flags ...string) (*gexec.Session, io.WriteCloser) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	cmd := exec.Command(
		MustSucceed(os.Executable()),
		append([]string{
			"start", "--mem", "--insecure", "--no-driver",
			"--password", "test-password",
			"--listen", "127.0.0.1:0", "--data", dir,
		}, flags...)...,
	)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), coreEnv+"=1")
	stdin := MustSucceed(cmd.StdinPipe())
	session := MustSucceed(gexec.Start(cmd, GinkgoWriter, GinkgoWriter))
	DeferCleanup(func() { session.Kill().Wait() })
	return session, stdin
}

var (
	running   = regexp.MustCompile(`Synnax is running and available at (\S+)`)
	colorCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

// startTimeout bounds the start of a Core. A Core on disk waits for a sync on each of
// the few hundred commits of its first start, so on a busy disk a start can take over a
// minute.
const startTimeout = 3 * time.Minute

// startCore launches a Core as launchCore does and returns once the Core is running,
// with the address the Core bound. It fails at once when the Core exits first, and the
// spec output holds the output of the Core. When the Core does not start within
// startTimeout, the failure names the last line that the Core logged and how long ago
// it logged it.
func startCore(flags ...string) (*gexec.Session, io.WriteCloser, string) {
	GinkgoHelper()
	session, stdin := launchCore(flags...)
	var (
		size   int
		lastAt = time.Now()
	)
	Eventually(func(g Gomega) {
		code := session.ExitCode()
		out := session.Out.Contents()
		if len(out) != size {
			size, lastAt = len(out), time.Now()
		}
		started := running.Match(out)
		if !started && code != -1 {
			StopTrying(
				fmt.Sprintf("the Core exited with code %d before it started", code),
			).Now()
		}
		g.Expect(started).To(BeTrue(), func() string {
			return fmt.Sprintf(
				"the Core has not started; its last log line, %s ago: %s",
				time.Since(lastAt).Round(time.Second),
				lastLine(out),
			)
		})
	}).WithTimeout(startTimeout).Should(Succeed())
	Expect(session.Out).To(gbytes.Say(running.String()))
	return session, stdin, running.FindStringSubmatch(string(session.Out.Contents()))[1]
}

// configureCore sets the flags of an insecure Core without the embedded Driver, for
// newCore, and returns its new data folder. The flags reset when the spec ends.
func configureCore() string {
	GinkgoHelper()
	data, cache := GinkgoT().TempDir(), GinkgoT().TempDir()
	GinkgoT().Setenv("HOME", cache)
	GinkgoT().Setenv("XDG_CACHE_HOME", cache)
	GinkgoT().Setenv("LocalAppData", cache)
	viper.Reset()
	DeferCleanup(viper.Reset)
	cmd := &cobra.Command{}
	start.AddFlags(cmd)
	Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
	viper.Set(listener.FlagListen, "127.0.0.1:0")
	viper.Set(start.FlagInsecure, true)
	viper.Set(start.FlagNoDriver, true)
	viper.Set(start.FlagData, data)
	return data
}

// newCore returns a Core in this process with the flags of configureCore, and cfgs over
// them.
func newCore(cfgs ...start.CoreConfig) *start.Core {
	GinkgoHelper()
	logger := MustSucceed(
		alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.NewNop()}),
	)
	ins := alamos.New("start", alamos.WithLogger(logger))
	cfg := MustSucceed(start.GetCoreConfigFromViper(ins, ""))
	return MustSucceed(start.New(append([]start.CoreConfig{cfg}, cfgs...)...))
}

// logTo returns an instrumentation that writes each log entry to w as JSON.
func logTo(w io.Writer) alamos.Instrumentation {
	GinkgoHelper()
	return alamos.New("start", alamos.WithLogger(MustSucceed(
		alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(zapcore.NewCore(
			zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
			zapcore.AddSync(w),
			zap.DebugLevel,
		))}),
	)))
}

// createData creates the data of a Core 0.63.0 in dir, with one key.
func createData(ctx context.Context, dir string) {
	GinkgoHelper()
	layer := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: "0.63.0", LogFileSize: LogFileSize},
	))
	Expect(layer.KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
	Expect(layer.Close(ctx)).To(Succeed())
}

// expectData expects dir to hold the data of createData, committed by a Core of the
// given version and with no update in progress or failed.
func expectData(ctx context.Context, dir, version string) {
	GinkgoHelper()
	Expect(fs.ReadFile(os.DirFS(dir), "VERSION")).To(BeEquivalentTo(version))
	Expect(filepath.Join(dir, "UPDATING")).ToNot(BeAnExistingFile())
	Expect(filepath.Join(dir, "UPDATE_FAILED")).ToNot(BeAnExistingFile())
	layer := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: version, LogFileSize: LogFileSize},
	))
	Expect(layer.Update).To(BeNil())
	value, closer := MustSucceed2(layer.KV.Get([]byte("key")))
	Expect(value).To(Equal([]byte("value")))
	Expect(closer.Close()).To(Succeed())
	Expect(layer.Close(ctx)).To(Succeed())
}

// runCore runs core in a goroutine and returns the channel that gets its error.
func runCore(ctx context.Context, core *start.Core) <-chan error {
	errs := make(chan error, 1)
	go func() { errs <- core.Run(ctx) }()
	return errs
}

// lastLine returns the last line of out that holds text, without its color codes.
func lastLine(out []byte) string {
	text := strings.TrimSpace(colorCode.ReplaceAllString(string(out), ""))
	if text == "" {
		return "(no output)"
	}
	return text[strings.LastIndexByte(text, '\n')+1:]
}

func TestStart(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Start Suite", SuiteConfig())
}
