// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package older_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var errTest = errors.New("the test failed the call")

// brokenWriter fails each write.
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errTest }

// writeFile writes a file, and makes its folder.
func writeFile(path, content string) {
	GinkgoHelper()
	Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
	Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
}

// makeData makes a folder with the stores of a Core that wrote to it last at written.
func makeData(path string, written time.Time) string {
	GinkgoHelper()
	for _, name := range []string{"kv", "cesium"} {
		file := filepath.Join(path, name, "000001.log")
		writeFile(file, "12345")
		Expect(os.Chtimes(file, written, written)).To(Succeed())
		Expect(os.Chtimes(filepath.Dir(file), written, written)).To(Succeed())
	}
	return path
}

var _ = Describe("Find", func() {
	var (
		// root is a folder outside the home folder.
		root    string
		cfg     older.Config
		out     *bytes.Buffer
		written = time.Date(2026, 11, 4, 10, 30, 0, 0, time.UTC)
	)
	BeforeEach(func() {
		root = GinkgoT().TempDir()
		out = &bytes.Buffer{}
		cfg = older.Config{
			Home:       GinkgoT().TempDir(),
			ConfigPath: filepath.Join(root, "etc", "config.yaml"),
			Processes: func(context.Context) ([]older.Process, error) {
				return nil, nil
			},
			Timeout:       10 * time.Second,
			AccessTimeout: 10 * time.Second,
		}
	})

	find := func(ctx context.Context) []installation.OlderData {
		GinkgoHelper()
		return MustSucceed(older.Find(ctx, out, cfg))
	}
	// setProcesses replaces the processes of the computer.
	setProcesses := func(processes ...older.Process) {
		cfg.Processes = func(context.Context) ([]older.Process, error) {
			return processes, nil
		}
	}
	// havePaths matches the folders with the given paths, in that order.
	havePaths := func(paths ...string) OmegaMatcher {
		return HaveExactElements(lo.Map(paths, func(path string, _ int) any {
			return HaveField("Path", path)
		})...)
	}

	DescribeTable(
		"Should need each required input",
		func(ctx SpecContext, remove func(*older.Config), field string) {
			remove(&cfg)
			Expect(older.Find(ctx, out, cfg)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("home", func(c *older.Config) { c.Home = "" }, "home"),
		Entry(
			"config path",
			func(c *older.Config) { c.ConfigPath = "" },
			"config_path",
		),
		Entry("processes", func(c *older.Config) { c.Processes = nil }, "processes"),
		Entry("timeout", func(c *older.Config) { c.Timeout = 0 }, "timeout"),
		Entry(
			"access timeout",
			func(c *older.Config) { c.AccessTimeout = 0 },
			"access_timeout",
		),
	)

	It(
		"Should return an empty list on a computer with no older Core",
		func(ctx SpecContext) {
			Expect(find(ctx)).To(And(BeEmpty(), Not(BeNil())))
			Expect(out.String()).To(BeEmpty())
		},
	)

	It("Should describe the data of a Core that does not run", func(ctx SpecContext) {
		path := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
		Expect(find(ctx)).To(HaveExactElements(installation.OlderData{
			Path:    path,
			Size:    new(10 * telem.Byte),
			Written: telem.NewTimeStamp(written),
		}))
	})

	DescribeTable("Should count only a folder with both stores of a Core",
		func(ctx SpecContext, change func(path string)) {
			path := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
			change(path)
			Expect(find(ctx)).To(BeEmpty())
			Expect(out.String()).To(BeEmpty())
		},
		Entry("no kv", func(path string) {
			Expect(os.RemoveAll(filepath.Join(path, "kv"))).To(Succeed())
		}),
		Entry("no cesium", func(path string) {
			Expect(os.RemoveAll(filepath.Join(path, "cesium"))).To(Succeed())
		}),
		Entry("a file in place of a store", func(path string) {
			Expect(os.RemoveAll(filepath.Join(path, "kv"))).To(Succeed())
			writeFile(filepath.Join(path, "kv"), "")
		}),
		Entry("a file in place of the folder", func(path string) {
			Expect(os.RemoveAll(path)).To(Succeed())
			writeFile(path, "")
		}),
	)

	Describe("A Core that runs", func() {
		DescribeTable(
			"Should give its folder and its address",
			func(ctx SpecContext, start func(data string) older.Process, listen string) {
				data := makeData(filepath.Join(root, "bench", "synnax-data"), written)
				p := start(data)
				p.ID = 4242
				setProcesses(p)
				Expect(find(ctx)).To(HaveExactElements(installation.OlderData{
					Path:    data,
					Size:    new(10 * telem.Byte),
					Written: telem.NewTimeStamp(written),
					Running: true,
					Process: new(uint32(4242)),
					Listen:  &listen,
				}))
				Expect(out.String()).To(BeEmpty())
			},
			Entry("from its flags", func(data string) older.Process {
				return older.Process{Args: []string{
					"/usr/local/bin/synnax",
					"start",
					"-i",
					"-d",
					data,
					"-l",
					"0.0.0.0:80",
				}}
			}, "0.0.0.0:80"),
			Entry("from the defaults", func(data string) older.Process {
				return older.Process{
					Args: []string{"./synnax", "start", "--insecure"},
					Dir:  filepath.Dir(data),
				}
			}, "localhost:9090"),
			Entry("from its variables", func(data string) older.Process {
				return older.Process{
					Args: []string{"synnax", "start"},
					Env: []string{
						"SYNNAX_DATA=synnax-data", "SYNNAX_LISTEN=core.local:9091",
					},
					Dir: filepath.Dir(data),
				}
			}, "core.local:9091"),
			Entry(
				"from its flags before its variables",
				func(data string) older.Process {
					return older.Process{
						Args: []string{"synnax", "start", "--data=" + data, "-l=:9092"},
						Env:  []string{"SYNNAX_DATA=/other", "SYNNAX_LISTEN=:9091"},
					}
				},
				":9092",
			),
			Entry(
				"with a flag that this Core does not know",
				func(data string) older.Process {
					return older.Process{Args: []string{
						"synnax-v0.40.exe",
						"start",
						"--peers",
						"a:1",
						"--auto",
						"-d",
						data,
					}}
				},
				"localhost:9090",
			),
			Entry("from its config file", func(data string) older.Process {
				writeFile(
					filepath.Join(root, "my.yaml"),
					"data: bench/synnax-data\nlisten:\n  - address: localhost:9090\n"+
						"  - address: 10.0.0.5:9091\n",
				)
				return older.Process{
					Args: []string{"synnax", "--config", "my.yaml", "start"},
					Dir:  root,
				}
			}, "localhost:9090, 10.0.0.5:9091"),
			Entry("from its variables before its config file", func(
				data string,
			) older.Process {
				writeFile(
					filepath.Join(root, "my.yaml"),
					"data: /other\nlisten: :9095\n",
				)
				return older.Process{
					Args: []string{
						"synnax",
						"start",
						"-c",
						filepath.Join(root, "my.yaml"),
					},
					Env: []string{"SYNNAX_DATA=" + data},
				}
			}, ":9095"),
			Entry("from the default config file", func(data string) older.Process {
				writeFile(filepath.Join(root, "etc", "config.yaml"), "listen: :9093\n")
				return older.Process{Args: []string{"synnax", "start", "-d", data}}
			}, ":9093"),
			Entry(
				"with a config file that does not exist",
				func(data string) older.Process {
					return older.Process{Args: []string{
						"synnax",
						"start",
						"-d",
						data,
						"-c",
						filepath.Join(root, "absent.yaml"),
					}}
				},
				"localhost:9090",
			),
		)

		It("Should read the config file in the home folder for an empty --config", func(
			ctx SpecContext,
		) {
			data := makeData(filepath.Join(root, "data"), written)
			writeFile(filepath.Join(cfg.Home, ".synnax"), "listen: :9094\n")
			writeFile(cfg.ConfigPath, "listen: :9093\n")
			setProcesses(older.Process{
				Args: []string{"synnax", "start", "--config=", "-d", data},
			})
			Expect(find(ctx)).To(HaveExactElements(HaveField(
				"Listen", HaveValue(Equal(":9094")),
			)))
		})

		DescribeTable("Should not take another process for a Core",
			func(ctx SpecContext, p older.Process) {
				p.Dir = filepath.Dir(
					makeData(filepath.Join(root, "synnax-data"), written),
				)
				setProcesses(p)
				Expect(find(ctx)).To(BeEmpty())
				Expect(out.String()).To(BeEmpty())
			},
			Entry("no arguments", older.Process{}),
			Entry("another program", older.Process{Args: []string{"npm", "start"}}),
			Entry("another command", older.Process{
				Args: []string{"synnax", "service", "start"},
			}),
			Entry("a question for help", older.Process{
				Args: []string{"synnax", "start", "--help"},
			}),
			Entry("a Core with its data in memory", older.Process{
				Args: []string{"synnax", "start", "--mem"},
			}),
		)

		It("Should not guess the working folder of a Core", func(ctx SpecContext) {
			// Windows gives an empty folder and no error for a process of another user.
			GinkgoT().Chdir(filepath.Dir(
				makeData(filepath.Join(root, "synnax-data"), written),
			))
			setProcesses(older.Process{Args: []string{"synnax", "start"}})
			Expect(find(ctx)).To(BeEmpty())
		})

		It("Should give no address when it cannot read the config file", func(
			ctx SpecContext,
		) {
			data := makeData(filepath.Join(root, "data"), written)
			// The file can name another folder than this default one.
			makeData(filepath.Join(root, "synnax-data"), written)
			path := filepath.Join(root, "bad.yaml")
			writeFile(path, "password: [hunter2\n")
			setProcesses(
				older.Process{
					Args: []string{"synnax", "start", "-c", path, "-d", data},
				},
				older.Process{Args: []string{"synnax", "start", "-c", path}, Dir: root},
				older.Process{Args: []string{"synnax", "start", "-c", "bad.yaml"}},
			)
			Expect(find(ctx)).To(HaveExactElements(And(
				HaveField("Path", data),
				HaveField("Running", true),
				HaveField("Listen", BeNil()),
			)))
			Expect(out.String()).To(And(
				ContainSubstring("failed to read "+path),
				ContainSubstring("the folder of the config file bad.yaml is not known"),
				Not(ContainSubstring("hunter2")),
			))
		})

		It("Should leave out the Core of Synnax Desktop", func(ctx SpecContext) {
			data := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
			path := filepath.Join(root, "desktop.json")
			writeFile(path, `{"data": "`+filepath.ToSlash(data)+
				`", "stop-on-stdin-close": true}`)
			Expect(find(ctx)).To(havePaths(data))
			setProcesses(older.Process{Args: []string{"synnax", "start", "-c", path}})
			Expect(find(ctx)).To(BeEmpty())
		})

		It("Should know a Core that it cannot read by its lock", func(ctx SpecContext) {
			data := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
			lock := filepath.Join(data, "kv", "LOCK")
			writeFile(lock, "")
			Expect(find(ctx)).To(HaveExactElements(HaveField("Running", false)))
			id := startHolder(lock)
			Expect(find(ctx)).To(HaveExactElements(And(
				HaveField("Running", true),
				HaveField("Process", haveHolder(id)),
				HaveField("Listen", BeNil()),
			)))
			Expect(out.String()).To(BeEmpty())
		})
	})

	Describe("A config file", func() {
		DescribeTable("Should name the data of a Core that does not run",
			func(ctx SpecContext, place func() string) {
				data := makeData(filepath.Join(root, "data"), written)
				writeFile(place(), "data: '"+data+"'\nlisten: 0.0.0.0:9090\n")
				Expect(find(ctx)).To(HaveExactElements(And(
					HaveField("Path", data),
					HaveField("Running", false),
					HaveField("Process", BeNil()),
					HaveField("Listen", HaveValue(Equal("0.0.0.0:9090"))),
				)))
			},
			Entry("default", func() string { return cfg.ConfigPath }),
			Entry("home", func() string { return filepath.Join(cfg.Home, ".synnax") }),
			Entry("home, .yaml", func() string {
				return filepath.Join(cfg.Home, ".synnax.yaml")
			}),
			Entry("home, .yml", func() string {
				return filepath.Join(cfg.Home, ".synnax.yml")
			}),
		)

		It("Should not guess the folder of a relative path", func(ctx SpecContext) {
			makeData(filepath.Join(cfg.Home, "data"), written)
			writeFile(cfg.ConfigPath, "data: data\n")
			GinkgoT().Chdir(cfg.Home)
			Expect(find(ctx)).To(BeEmpty())
			Expect(out.String()).To(BeEmpty())
		})

		It("Should pass over a folder named .synnax", func(ctx SpecContext) {
			Expect(os.Mkdir(filepath.Join(cfg.Home, ".synnax"), 0o700)).To(Succeed())
			Expect(find(ctx)).To(BeEmpty())
			Expect(out.String()).To(BeEmpty())
		})

		It("Should not hide the others when it is not valid", func(ctx SpecContext) {
			data := makeData(filepath.Join(root, "data"), written)
			writeFile(cfg.ConfigPath, "data: [\n")
			writeFile(filepath.Join(cfg.Home, ".synnax"), "data: '"+data+"'\n")
			Expect(find(ctx)).To(havePaths(data))
			Expect(
				out.String(),
			).To(ContainSubstring("failed to read " + cfg.ConfigPath))
		})
	})

	It("Should leave out the data of the installed Core", func(ctx SpecContext) {
		data := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
		cfg.Installed = []string{filepath.Join(root, "absent"), "", data}
		Expect(find(ctx)).To(BeEmpty())
	})

	It("Should return a folder once, with what the best source knows", func(
		ctx SpecContext,
	) {
		data := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
		writeFile(cfg.ConfigPath, "data: '"+data+"'\nlisten: :9091\n")
		setProcesses(older.Process{
			ID: 7, Args: []string{"synnax", "start", "-d", data, "-l", ":9092"},
		})
		Expect(find(ctx)).To(HaveExactElements(And(
			HaveField("Path", data),
			HaveField("Process", HaveValue(Equal(uint32(7)))),
			HaveField("Listen", HaveValue(Equal(":9092"))),
		)))
	})

	It("Should put a Core that runs first, then the latest use", func(ctx SpecContext) {
		oldest := makeData(filepath.Join(root, "oldest"), written.Add(-time.Hour))
		old := makeData(filepath.Join(root, "old"), written)
		alsoOld := makeData(filepath.Join(root, "also_old"), written)
		latest := makeData(filepath.Join(root, "latest"), written.Add(time.Hour))
		writeFile(cfg.ConfigPath, "data: '"+old+"'\n")
		writeFile(filepath.Join(cfg.Home, ".synnax"), "data: '"+latest+"'\n")
		writeFile(filepath.Join(cfg.Home, ".synnax.yaml"), "data: '"+alsoOld+"'\n")
		setProcesses(older.Process{Args: []string{"synnax", "start", "-d", oldest}})
		Expect(find(ctx)).To(havePaths(oldest, latest, alsoOld, old))
	})

	Describe("A failure", func() {
		BeforeEach(func() {
			cfg.Processes = func(context.Context) ([]older.Process, error) {
				return nil, errTest
			}
		})

		It("Should be a warning beside a folder", func(ctx SpecContext) {
			data := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
			Expect(find(ctx)).To(havePaths(data))
			Expect(out.String()).To(HavePrefix(
				"Warning: the list can miss a folder: failed to look for a Core that runs: ",
			))
		})

		It("Should be an error with no folder", func(ctx SpecContext) {
			Expect(older.Find(ctx, out, cfg)).Error().To(MatchError(errTest))
			Expect(out.String()).To(BeEmpty())
		})

		It("Should return the error of the output", func(ctx SpecContext) {
			makeData(filepath.Join(cfg.Home, "synnax-data"), written)
			Expect(older.Find(ctx, brokenWriter{}, cfg)).Error().To(MatchError(errTest))
		})
	})

	It("Should go on without a source that hangs", func(ctx SpecContext) {
		data := makeData(filepath.Join(cfg.Home, "synnax-data"), written)
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		cfg.Timeout = time.Second
		cfg.Processes = func(context.Context) ([]older.Process, error) {
			<-release
			return nil, nil
		}
		Expect(find(ctx)).To(havePaths(data))
		Expect(out.String()).To(ContainSubstring(
			"failed to look for a Core that runs: it took longer than 1s",
		))
	})

	It("Should stop when the caller cancels", func(ctx SpecContext) {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(older.Find(canceled, out, cfg)).Error().To(MatchError(context.Canceled))
	})
})

var _ = Describe("System", func() {
	It("Should search the home folder of the user", func() {
		home := GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		GinkgoT().Setenv("USERPROFILE", home)
		Expect(older.System()).To(And(
			HaveField("Home", home),
			HaveField("ConfigPath", "/usr/local/synnax/config.yaml"),
			HaveField("Places", Not(BeZero())),
			HaveField("Processes", Not(BeNil())),
			HaveField("Timeout", BeNumerically(">", 0)),
			HaveField("AccessTimeout", BeNumerically(">", 0)),
		))
	})

	It("Should return the error of a user with no home folder", func() {
		GinkgoT().Setenv("HOME", "")
		GinkgoT().Setenv("USERPROFILE", "")
		Expect(older.System()).Error().To(MatchError(ContainSubstring("not defined")))
	})
})
