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
	"encoding/json/v2"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The data in one folder", func() {
	var (
		// root is a folder outside the home folder, and data is the folder of the Core.
		root, data string
		cfg        older.SendConfig
		// interrupted are the processes that got a stop.
		interrupted []uint32
		out         *bytes.Buffer
		written     = time.Date(2026, 11, 4, 10, 30, 0, 0, time.UTC)
	)
	BeforeEach(func() {
		root = GinkgoT().TempDir()
		data = makeData(filepath.Join(root, "synnax-data"), written)
		writeFile(filepath.Join(data, "kv", "LOCK"), "")
		out, interrupted = &bytes.Buffer{}, nil
		cfg = older.SendConfig{
			Folder: data,
			Interrupt: func(process uint32) error {
				interrupted = append(interrupted, process)
				return older.Interrupt(process)
			},
			StopTimeout: 10 * time.Second,
			Home:        GinkgoT().TempDir(),
			ConfigPath:  filepath.Join(root, "etc", "config.yaml"),
			Processes: func(context.Context) ([]older.Process, error) {
				return nil, nil
			},
			Timeout:       10 * time.Second,
			AccessTimeout: 10 * time.Second,
		}
	})
	// startCore starts a process that works with the data and stops on Ctrl+C, and that
	// has the given flags.
	startCore := func(flags ...string) uint32 {
		GinkgoHelper()
		id := startHolder(filepath.Join(data, "kv", "LOCK"))
		cfg.Processes = func(context.Context) ([]older.Process, error) {
			return []older.Process{{
				ID:   id,
				Args: append([]string{"synnax", "start"}, flags...),
				Dir:  root,
			}}, nil
		}
		return id
	}
	// changeCore changes what the computer says about the process of startCore.
	changeCore := func(change func(*older.Process)) {
		GinkgoHelper()
		processes := MustSucceed(cfg.Processes(context.Background()))
		change(&processes[0])
		cfg.Processes = func(context.Context) ([]older.Process, error) {
			return processes, nil
		}
	}
	// expectRunning expects that the Core of startCore still works with the data.
	expectRunning := func() {
		GinkgoHelper()
		_, err := storage.OpenSource(data)
		Expect(errors.Is(err, storage.ErrLocked)).To(BeTrue())
	}

	Describe("Look", func() {
		It("Should describe the data of a Core that runs", func(ctx SpecContext) {
			startCore("-i", "-l", "0.0.0.0:9091")
			look := MustSucceed(older.Look(ctx, cfg.Config, data))
			Expect(look).To(Equal(installation.OlderData{
				Path: data,
				Size: new(10 * telem.Byte),
				// The lock of the Core is a new file.
				Written: look.Written,
				Running: true,
				Listen:  new("0.0.0.0:9091"),
			}))
		})

		It("Should describe the data of a Core that nobody knows", func(
			ctx SpecContext,
		) {
			Expect(older.Look(ctx, cfg.Config, data)).To(And(
				HaveField("Path", data),
				HaveField("Running", false),
				HaveField("Listen", BeNil()),
			))
		})

		It("Should give no size when a look at each file takes too long", func(
			ctx SpecContext,
		) {
			cfg.Timeout = time.Nanosecond
			Expect(older.Look(ctx, cfg.Config, data)).To(And(
				HaveField("Path", data),
				HaveField("Size", BeNil()),
				HaveField("Written", Not(BeZero())),
			))
		})

		DescribeTable("Should refuse another folder",
			func(ctx SpecContext, change func(), text string) {
				change()
				Expect(older.Look(ctx, cfg.Config, data)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(text)),
				))
			},
			Entry("without data", func() {
				Expect(os.RemoveAll(filepath.Join(data, "cesium"))).To(Succeed())
			}, "does not hold the data of a Core"),
			Entry("that is not there", func() {
				Expect(os.RemoveAll(data)).To(Succeed())
			}, "does not hold the data of a Core"),
			Entry("of the installed Core", func() {
				cfg.Installed = []string{data}
			}, "the installed Core uses"),
			Entry("of Synnax Desktop", func() {
				startCore("--stop-on-stdin-close")
			}, "Quit Synnax Desktop"),
			Entry("with a config that is not valid", func() {
				cfg.Home = ""
			}, "home"),
		)
	})

	Describe("Send", func() {
		// receive extracts the stream, and returns the settings in it.
		receive := func(ctx context.Context) *setting.Portable {
			GinkgoHelper()
			stream := MustSucceed(storage.OpenStream(out))
			to := GinkgoT().TempDir()
			Expect(stream.Extract(ctx, storage.ExtractConfig{To: to})).To(Succeed())
			Expect(fs.ReadFile(os.DirFS(to), "kv/000001.log")).
				To(BeEquivalentTo("12345"))
			if stream.Note() == nil {
				return nil
			}
			var p setting.Portable
			Expect(json.Unmarshal(stream.Note(), &p)).To(Succeed())
			return &p
		}

		It("Should stop the Core and send its data and its settings", func(
			ctx SpecContext,
		) {
			id := startCore("-i", "-l", "0.0.0.0:9091")
			cfg.Stop = true
			Expect(older.Send(ctx, out, cfg)).To(Succeed())
			Expect(interrupted).To(HaveExactElements(id))
			Expect(receive(ctx)).To(HaveValue(And(
				HaveField("Listen", "0.0.0.0:9091"),
				HaveField("Insecure", true),
			)))
		})

		It("Should send the data of a Core that does not run", func(ctx SpecContext) {
			writeFile(cfg.ConfigPath, "data: '"+data+"'\ninsecure: true\n"+
				"listen: 10.0.0.5:9090\n")
			Expect(older.Send(ctx, out, cfg)).To(Succeed())
			Expect(interrupted).To(BeEmpty())
			Expect(receive(ctx)).To(HaveValue(HaveField("Listen", "10.0.0.5:9090")))
		})

		It("Should send no settings that it does not know", func(ctx SpecContext) {
			Expect(older.Send(ctx, out, cfg)).To(Succeed())
			Expect(receive(ctx)).To(BeNil())
		})

		It("Should lock the data until it ends", func(ctx SpecContext) {
			reader, writer := io.Pipe()
			sent := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				sent <- older.Send(ctx, writer, cfg)
			}()
			Expect(io.ReadFull(reader, make([]byte, 1))).To(Equal(1))
			Expect(storage.OpenSource(data)).Error().
				To(MatchError(ContainSubstring("Failed to acquire lock")))
			Expect(reader.CloseWithError(errTest)).To(Succeed())
			var err error
			Eventually(sent).Should(Receive(&err))
			Expect(err).To(MatchError(errTest))
			Expect(errors.Is(err, older.ErrOutput)).To(BeTrue())
			Expect(MustSucceed(storage.OpenSource(data)).Close()).To(Succeed())
		})

		DescribeTable("Should need each required input",
			func(ctx SpecContext, remove func(), field string) {
				remove()
				Expect(older.Send(ctx, out, cfg)).To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("folder", func() { cfg.Folder = "" }, "folder"),
			Entry("interrupt", func() { cfg.Interrupt = nil }, "interrupt"),
			Entry("stop timeout", func() { cfg.StopTimeout = 0 }, "stop_timeout"),
			Entry("the place to look", func() { cfg.Home = "" }, "home"),
		)

		DescribeTable("Should stop no Core",
			func(ctx SpecContext, change func(), text string) {
				startCore("-i")
				cfg.Stop = true
				change()
				Expect(older.Send(ctx, out, cfg)).
					To(MatchError(ContainSubstring(text)))
				Expect(interrupted).To(BeEmpty())
				Expect(out.Bytes()).To(BeEmpty())
				expectRunning()
			},
			Entry("when nobody agreed", func() {
				cfg.Stop = false
			}, "a Core works with this data now"),
			Entry("when there is no room", func() {
				cfg.CheckRoom = func(size telem.Size) error {
					Expect(size).To(Equal(10 * telem.Byte))
					return errTest
				}
			}, errTest.Error()),
			Entry("for data with a link", func() {
				Expect(os.Symlink(root, filepath.Join(data, "link"))).To(Succeed())
			}, "link"),
			Entry("for settings that are not valid", func() {
				changeCore(func(p *older.Process) {
					p.Env = []string{"SYNNAX_TASK_OP_TIMEOUT=soon"}
				})
			}, "cannot use the settings of the older Core: invalid --task-op-timeout"),
			Entry("for a flag that is not valid", func() {
				changeCore(func(p *older.Process) {
					p.Args = append(p.Args, "--task-op-timeout=soon")
				})
			}, "failed to read the flags of a Core that runs"),
			Entry("for a file that is not there", func() {
				changeCore(func(p *older.Process) {
					p.Args = append(p.Args, "--license-file=none")
				})
			}, "cannot use the settings of the older Core"),
			Entry("for settings that it cannot read", func() {
				writeFile(cfg.ConfigPath, "data: [\n")
			}, "the settings of the older Core are not known"),
		)

		It("Should return the error of a stop that fails", func(ctx SpecContext) {
			startCore("-i")
			cfg.Stop = true
			cfg.Interrupt = func(uint32) error { return errTest }
			Expect(older.Send(ctx, out, cfg)).To(MatchError(errTest))
			expectRunning()
		})

		It("Should give up on a Core that does not stop, after one try", func(
			ctx SpecContext,
		) {
			id := startCore("-i")
			cfg.Stop = true
			cfg.StopTimeout = 300 * time.Millisecond
			cfg.Interrupt = func(process uint32) error {
				interrupted = append(interrupted, process)
				return nil
			}
			Expect(older.Send(ctx, out, cfg)).
				To(MatchError(ContainSubstring("did not stop in 300ms")))
			Expect(interrupted).To(HaveExactElements(id))
			Expect(out.Bytes()).To(BeEmpty())
		})

		It("Should end its wait for the Core when its context ends", func(
			specCtx SpecContext,
		) {
			startCore("-i")
			ctx, cancel := context.WithCancelCause(specCtx)
			cfg.Stop = true
			cfg.Interrupt = func(uint32) error {
				cancel(errTest)
				return nil
			}
			Expect(older.Send(ctx, out, cfg)).To(MatchError(errTest))
		})
	})

	Describe("Interrupt", func() {
		It("Should end a Core", func(ctx SpecContext) {
			id := startCore()
			Expect(older.Interrupt(id)).To(Succeed())
			Eventually(func() error {
				source, err := storage.OpenSource(data)
				if err != nil {
					return err
				}
				return source.Close()
			}).WithContext(ctx).Should(Succeed())
		})
	})
})
