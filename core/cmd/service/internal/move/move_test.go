// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package move_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/cmd/service/internal/move"
	"github.com/synnaxlabs/synnax/cmd/service/internal/setting"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// core is a Core service whose data is two files in a folder.
type core struct {
	move.Config
	// from holds the data, and to is where it can move.
	from, to string
	calls    []string
	// onStop and onStart run in each stop and start, and onSave runs after each save.
	onStop, onStart, onSave func() error
	// saveErr is the error of a save that changes nothing.
	saveErr error
	// off and offErr tell whether the start is off.
	off    bool
	offErr error
}

const samples = "samples"

func newCore() *core {
	GinkgoHelper()
	dir := MustSucceed(filepath.EvalSymlinks(GinkgoT().TempDir()))
	c := &core{
		from:    filepath.Join(dir, "data"),
		to:      filepath.Join(dir, "disk", "Synnax Core"),
		onStop:  func() error { return nil },
		onStart: func() error { return nil },
		onSave:  func() error { return nil },
	}
	Expect(os.MkdirAll(filepath.Join(c.from, "cesium"), 0o700)).To(Succeed())
	Expect(os.Mkdir(filepath.Dir(c.to), 0o700)).To(Succeed())
	c.write("cesium/1.domain", samples)
	c.write("kv", "names")
	c.Config = move.Config{
		StateDir:   filepath.Join(dir, "service", "state"),
		ConfigPath: filepath.Join(dir, "service", "config.yaml"),
		Save: func(data []byte) error {
			if c.saveErr != nil {
				return c.saveErr
			}
			c.calls = append(c.calls, "save")
			return errors.Join(os.WriteFile(c.ConfigPath, data, 0o600), c.onSave())
		},
		Stop: func() error {
			c.calls = append(c.calls, "stop")
			return c.onStop()
		},
		Off: func() (bool, error) { return c.off, c.offErr },
		Start: func(context.Context) error {
			c.calls = append(c.calls, "start")
			return c.onStart()
		},
	}
	Expect(os.Mkdir(filepath.Dir(c.ConfigPath), 0o700)).To(Succeed())
	c.configure("disk-reserve: 0")
	return c
}

// configure writes the config file with extra lines.
func (c *core) configure(lines string) {
	GinkgoHelper()
	data := MustSucceed(setting.WithData(
		[]byte("# Set by hand\nlisten: localhost:9090\ninsecure: true\n"+lines+"\n"),
		c.from,
	))
	Expect(os.WriteFile(c.ConfigPath, data, 0o600)).To(Succeed())
}

func (c *core) write(name, content string) {
	GinkgoHelper()
	Expect(os.WriteFile(filepath.Join(c.from, name), []byte(content), 0o600)).
		To(Succeed())
}

func (c *core) config() string {
	GinkgoHelper()
	return string(MustSucceed(os.ReadFile(c.ConfigPath)))
}

func (c *core) request() {
	GinkgoHelper()
	Expect(move.Request(c.Config, c.from, c.to)).To(Succeed())
}

func (c *core) last() installation.Move {
	GinkgoHelper()
	m := MustSucceed(installation.ReadMove(c.StateDir))
	Expect(m).ToNot(BeNil())
	return *m
}

// abandon makes the last move one whose process is gone.
func (c *core) abandon(phase installation.MovePhase) {
	GinkgoHelper()
	m := c.last()
	// Cancel can read the file at each moment.
	Expect(xfs.ReplaceFile(
		filepath.Join(c.StateDir, "move.json"),
		bytes.NewReader(MustSucceed(json.Marshal(installation.Move{
			From: m.From, To: m.To, Phase: phase, Process: m.Process, Started: 1,
			Older: m.Older,
		}))),
		0o600,
	)).To(Succeed())
}

func haveContent(content string) types.GomegaMatcher {
	return WithTransform(func(path string) (string, error) {
		data, err := os.ReadFile(filepath.Clean(path))
		return string(data), err
	}, Equal(content))
}

// matchInvalid matches an error with the mark of validate.ErrValidation and with text.
func matchInvalid(text string) types.GomegaMatcher {
	return And(
		MatchError(func(err error) bool {
			return errors.Is(err, validate.ErrValidation)
		}, "is a validation error"),
		MatchError(ContainSubstring(text)),
	)
}

var _ = Describe("Request", func() {
	var c *core
	BeforeEach(func() { c = newCore() })

	It("Should make the folder and record the move", func() {
		c.request()
		Expect(c.to).To(BeADirectory())
		Expect(c.last()).To(And(
			HaveField("From", c.from),
			HaveField("To", c.to),
			HaveField("Phase", installation.MovePhaseWaiting),
		))
		Expect(c.calls).To(BeEmpty())
	})

	It("Should refuse a second move while one waits", func() {
		c.request()
		Expect(move.Request(c.Config, c.from, c.to+" 2")).To(MatchError(
			"a move of the data to " + c.to + " is in progress",
		))
		Expect(c.to).To(BeADirectory())
		Expect(c.to + " 2").ToNot(BeADirectory())
	})

	DescribeTable("Should refuse a folder that cannot hold the data",
		func(path func() string, text string) {
			Expect(move.Request(c.Config, c.from, path())).To(matchInvalid(text))
			Expect(installation.ReadMove(c.StateDir)).To(BeNil())
		},
		Entry("the folder that holds it",
			func() string { return c.from }, "already"),
		Entry("a folder in that",
			func() string { return filepath.Join(c.from, "new") },
			"is in the folder of the data now"),
		Entry("a folder deep in that",
			func() string { return filepath.Join(c.from, "cesium", "new") },
			"is in the folder of the data now"),
		Entry("a folder with files",
			func() string { return filepath.Dir(c.StateDir) }, "is not empty"),
	)

	It("Should leave no folder on a disk with too little space", func() {
		c.configure("disk-reserve: 9000000000000")
		Expect(move.Request(c.Config, c.from, c.to)).
			To(MatchError(ContainSubstring("the disk has too little free space")))
		Expect(c.to).ToNot(BeADirectory())
		Expect(installation.ReadMove(c.StateDir)).To(BeNil())
	})

	It("Should refuse while another change of the Core goes on", func() {
		DeferClose(MustSucceed(installation.Lock(c.StateDir)))
		Expect(move.Request(c.Config, c.from, c.to)).To(MatchError(
			HavePrefix("another change of the Core is in progress"),
		))
	})

	DescribeTable("Should remove the copy of a move that a power cut ended",
		func(phase installation.MovePhase) {
			c.request()
			c.abandon(phase)
			Expect(move.Request(c.Config, c.from, c.to+" 2")).To(Succeed())
			Expect(c.to).ToNot(BeADirectory())
			Expect(c.last().To).To(Equal(c.to + " 2"))
		},
		Entry("before it began", installation.MovePhaseWaiting),
		Entry("while it copied", installation.MovePhaseCopying),
		Entry("while the Core was stopped", installation.MovePhaseSwitching),
	)

	It("Should take the folder of a move that a power cut ended", func() {
		c.request()
		c.abandon(installation.MovePhaseCopying)
		c.request()
		Expect(c.last().Phase).To(Equal(installation.MovePhaseWaiting))
	})

	It("Should keep a folder that a person filled after the move ended", func() {
		c.request()
		c.abandon(installation.MovePhaseCopying)
		Expect(os.RemoveAll(c.to)).To(Succeed())
		Expect(os.Mkdir(c.to, 0o700)).To(Succeed())
		file := filepath.Join(c.to, "notes")
		Expect(os.WriteFile(file, []byte("mine"), 0o600)).To(Succeed())
		Expect(move.Request(c.Config, c.from, c.to+" 2")).To(Succeed())
		Expect(file).To(haveContent("mine"))
	})

	It("Should keep the folder that the Core uses since a power cut", func() {
		c.request()
		c.abandon(installation.MovePhaseSwitching)
		Expect(move.Request(c.Config, c.to, c.to+" 2")).To(Succeed())
		Expect(c.to).To(BeADirectory())
	})

	It("Should keep the folder of a move that is done", func(ctx SpecContext) {
		c.request()
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Expect(move.Request(c.Config, c.from, c.to+" 2")).To(Succeed())
		Expect(filepath.Join(c.to, "kv")).To(haveContent("names"))
	})
})

var _ = Describe("Await", func() {
	var c *core
	BeforeEach(func() {
		c = newCore()
		c.request()
	})

	DescribeTable("Should return once a process does the move",
		func(ctx SpecContext, phase installation.MovePhase) {
			waiting := c.last()
			done := make(chan error, 1)
			go func() { done <- move.Await(ctx, c.Config) }()
			Consistently(done, 150*time.Millisecond).ShouldNot(Receive())
			waiting.Phase = phase
			Expect(installation.WriteMove(c.StateDir, waiting)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(c.to).To(BeADirectory())
		},
		Entry("which copies", installation.MovePhaseCopying),
		Entry("which is done already", installation.MovePhaseDone),
	)

	It("Should return the error of a move that failed", func(ctx SpecContext) {
		failed := c.last()
		failed.Phase, failed.Error = installation.MovePhaseFailed, new("disk gone")
		Expect(installation.WriteMove(c.StateDir, failed)).To(Succeed())
		Expect(move.Await(ctx, c.Config)).To(MatchError("disk gone"))
	})

	It("Should take the request back when it is canceled", func(ctx SpecContext) {
		ctx2, cancel := context.WithCancel(ctx)
		cancel()
		Expect(move.Await(ctx2, c.Config)).To(MatchError(context.Canceled))
		Expect(c.to).ToNot(BeADirectory())
		Expect(installation.ReadMove(c.StateDir)).To(BeNil())
	})

	It("Should fail when the request is gone", func(ctx SpecContext) {
		Expect(installation.RemoveMove(c.StateDir)).To(Succeed())
		Expect(move.Await(ctx, c.Config)).
			To(MatchError("the move of the data did not start"))
	})
})

var _ = Describe("Withdraw", func() {
	It("Should remove the folder and the record of a move that waits", func() {
		c := newCore()
		c.request()
		Expect(move.Withdraw(c.Config)).To(Succeed())
		Expect(c.to).ToNot(BeADirectory())
		Expect(installation.ReadMove(c.StateDir)).To(BeNil())
	})

	It("Should leave a move that a process does", func() {
		c := newCore()
		c.request()
		copying := c.last()
		copying.Phase = installation.MovePhaseCopying
		Expect(installation.WriteMove(c.StateDir, copying)).To(Succeed())
		Expect(move.Withdraw(c.Config)).To(Succeed())
		Expect(c.to).To(BeADirectory())
		Expect(c.last().Phase).To(Equal(installation.MovePhaseCopying))
	})
})

var _ = Describe("Cancel", func() {
	var c *core
	BeforeEach(func() { c = newCore() })
	// cancel asks for the end of the move, and returns once the request is there.
	cancel := func(ctx context.Context) <-chan error {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- move.Cancel(ctx, c.Config) }()
		Eventually(func(g Gomega) {
			g.Expect(filepath.Join(c.StateDir, "move-cancel")).To(BeAnExistingFile())
		}).Should(Succeed())
		return done
	}

	It("Should end the copy and leave the Core as it was", func(ctx SpecContext) {
		before := c.config()
		c.request()
		// A copy that goes on would fail on this file, except on Windows.
		Expect(os.Chmod(filepath.Join(c.from, "kv"), 0)).To(Succeed())
		done := cancel(ctx)
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(c.calls).To(BeEmpty())
		Expect(c.config()).To(Equal(before))
		Expect(c.to).ToNot(BeADirectory())
		Expect(installation.ReadMove(c.StateDir)).To(BeNil())
	})

	It("Should not end the next move", func(ctx SpecContext) {
		c.request()
		done := cancel(ctx)
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		By("Coming just after the end of the move that it means")
		Expect(os.WriteFile(filepath.Join(c.StateDir, "move-cancel"), nil, 0o600)).
			To(Succeed())
		c.request()
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Expect(c.last().Phase).To(Equal(installation.MovePhaseDone))
	})

	It("Should refuse once the Core must stop", func(ctx SpecContext) {
		c.request()
		var during error
		c.onStop = func() error {
			during = move.Cancel(ctx, c.Config)
			return nil
		}
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Expect(during).To(MatchError(
			"too late to cancel: the Core changes to " + c.to + " now",
		))
		Expect(c.last().Phase).To(Equal(installation.MovePhaseDone))
	})

	DescribeTable(
		"Should tell when the move ended in another way",
		func(ctx SpecContext, phase installation.MovePhase, cause *string, want string) {
			c.request()
			done := cancel(ctx)
			ended := c.last()
			ended.Phase, ended.Error = phase, cause
			Expect(installation.WriteMove(c.StateDir, ended)).To(Succeed())
			Eventually(done).Should(Receive(MatchError(HavePrefix(want))))
		},
		Entry("done", installation.MovePhaseDone, nil,
			"too late to cancel: the data moved to "),
		Entry("failed", installation.MovePhaseFailed, new("disk gone"), "disk gone"),
	)

	It("Should tell when the process of the move is gone", func(ctx SpecContext) {
		c.request()
		done := cancel(ctx)
		c.abandon(installation.MovePhaseCopying)
		Eventually(done).
			Should(Receive(MatchError("the process that moved the data is gone")))
	})

	It("Should stop to wait when its context ends", func(ctx SpecContext) {
		c.request()
		ctx2, end := context.WithCancel(ctx)
		done := cancel(ctx2)
		end()
		Eventually(done).Should(Receive(MatchError(context.Canceled)))
	})

	DescribeTable("Should find no move in progress",
		func(ctx SpecContext, prepare func(ctx context.Context)) {
			prepare(ctx)
			Expect(move.Cancel(ctx, c.Config)).To(MatchError(move.ErrNotMoving))
			Expect(filepath.Join(c.StateDir, "move-cancel")).
				ToNot(BeAnExistingFile())
		},
		Entry("with none at all", func(context.Context) {}),
		Entry("after one that is done", func(ctx context.Context) {
			c.request()
			Expect(move.Run(ctx, c.Config)).To(Succeed())
		}),
		Entry("after one that a power cut ended", func(context.Context) {
			c.request()
			c.abandon(installation.MovePhaseCopying)
		}),
	)
})

var _ = Describe("Run", func() {
	var c *core
	BeforeEach(func() { c = newCore() })
	// expectMoved checks that the new folder holds the data and that the Core uses it.
	expectMoved := func() {
		GinkgoHelper()
		Expect(filepath.Join(c.to, "cesium", "1.domain")).To(haveContent(samples))
		Expect(filepath.Join(c.to, "kv")).To(haveContent("names"))
		Expect(filepath.Join(c.to, "MOVING")).ToNot(BeAnExistingFile())
		Expect(c.config()).To(And(
			HavePrefix("# Set by hand\n"),
			ContainSubstring("data: "+c.to),
		))
		By("Keeping the old folder")
		Expect(filepath.Join(c.from, "kv")).To(haveContent("names"))
		Expect(c.last()).To(And(
			HaveField("Phase", installation.MovePhaseDone),
			HaveField("Error", BeNil()),
			HaveField("Copied", telem.Size(len(samples)+len("names"))),
			HaveField("Total", telem.Size(len(samples)+len("names"))),
		))
	}
	// expectBack checks that the Core uses the old folder after a move that failed.
	expectBack := func(config, cause string) {
		GinkgoHelper()
		Expect(c.config()).To(Equal(config))
		Expect(c.to).ToNot(BeADirectory())
		Expect(filepath.Join(c.from, "kv")).To(haveContent("names"))
		Expect(c.last()).To(And(
			HaveField("Phase", installation.MovePhaseFailed),
			HaveField("Error", HaveValue(ContainSubstring(cause))),
		))
	}

	It("Should copy the data, then stop the Core and start it with the copy",
		func(ctx SpecContext) {
			c.request()
			Expect(move.Run(ctx, c.Config)).To(Succeed())
			Expect(c.calls).To(Equal([]string{"stop", "save", "start"}))
			expectMoved()
		},
	)

	It("Should copy what the Core writes until it stops", func(ctx SpecContext) {
		c.request()
		c.onStop = func() error {
			c.write("last", "sample")
			return os.Remove(filepath.Join(c.from, "kv"))
		}
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Expect(filepath.Join(c.to, "last")).To(haveContent("sample"))
		Expect(filepath.Join(c.to, "kv")).ToNot(BeAnExistingFile())
	})

	It("Should keep other starts away from the old folder until the Core serves",
		func(ctx SpecContext) {
			c.request()
			copyOld := func() error {
				GinkgoHelper()
				old := MustOpen(storage.OpenCopy(storage.CopyConfig{
					From:        c.from,
					To:          GinkgoT().TempDir(),
					DiskReserve: new(telem.Size),
				}))
				lock, err := old.Finish(ctx)
				if err != nil {
					return err
				}
				return lock.Close()
			}
			var during error
			c.onStart = func() error {
				during = copyOld()
				return nil
			}
			Expect(move.Run(ctx, c.Config)).To(Succeed())
			// This process holds the lock itself, so the error does not match
			// storage.ErrLocked.
			Expect(during).
				To(MatchError(ContainSubstring("Failed to acquire lock")))
			Expect(copyOld()).To(Succeed())
		},
	)

	It("Should not start a Core that an administrator holds", func(ctx SpecContext) {
		c.request()
		c.onStop = func() error {
			c.off = true
			return nil
		}
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Expect(c.calls).To(Equal([]string{"stop", "save"}))
		expectMoved()
	})

	It("Should go back when the Core does not start with the copy",
		func(ctx SpecContext) {
			before := c.config()
			c.request()
			c.onStart = func() error {
				if c.config() == before {
					return nil
				}
				return errors.New("no access")
			}
			Expect(move.Run(ctx, c.Config)).To(MatchError(And(
				ContainSubstring("the Core cannot use the data in "+c.to),
				ContainSubstring("no access"),
			)))
			Expect(c.calls).To(Equal([]string{
				"stop", "save", "start", "stop", "save", "start",
			}))
			expectBack(before, "no access")
		},
	)

	It("Should start the Core again when the config file cannot change",
		func(ctx SpecContext) {
			before := c.config()
			c.request()
			c.saveErr = errors.New("disk full")
			Expect(move.Run(ctx, c.Config)).
				To(MatchError(ContainSubstring("disk full")))
			Expect(c.calls).To(Equal([]string{"stop", "stop", "start"}))
			expectBack(before, "disk full")
		},
	)

	It("Should go back when a save that failed changed the config file",
		func(ctx SpecContext) {
			before := c.config()
			c.request()
			c.onSave = func() error {
				if c.config() == before {
					return nil
				}
				return errors.New("no rights")
			}
			Expect(move.Run(ctx, c.Config)).
				To(MatchError(ContainSubstring("no rights")))
			Expect(c.calls).
				To(Equal([]string{"stop", "save", "stop", "save", "start"}))
			expectBack(before, "no rights")
		},
	)

	It("Should not mark a folder that the config file names", func(ctx SpecContext) {
		// The next move removes a folder with the mark, and a power cut can come here.
		c.request()
		marker := filepath.Join(c.to, "MOVING")
		Expect(marker).To(BeAnExistingFile())
		c.onSave = func() error {
			Expect(marker).ToNot(BeAnExistingFile())
			return nil
		}
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		expectMoved()
	})

	It("Should go back when it cannot tell whether the Core can start",
		func(ctx SpecContext) {
			before := c.config()
			c.request()
			c.offErr = errors.New("no answer")
			Expect(move.Run(ctx, c.Config)).
				To(MatchError(ContainSubstring("no answer")))
			Expect(c.calls).To(Equal([]string{"stop", "save", "stop", "save"}))
			expectBack(before, "no answer")
		},
	)

	It("Should keep the copy when the config file stays on it", func(ctx SpecContext) {
		c.request()
		c.onStart = func() error {
			c.saveErr = errors.New("disk full")
			return errors.New("no access")
		}
		Expect(move.Run(ctx, c.Config)).To(MatchError(And(
			ContainSubstring("no access"),
			ContainSubstring("failed to put "+c.from+" back in "+c.ConfigPath),
		)))
		Expect(c.config()).To(ContainSubstring("data: " + c.to))
		Expect(filepath.Join(c.to, "kv")).To(haveContent("names"))
		Expect(c.last().Phase).To(Equal(installation.MovePhaseFailed))
	})

	It("Should start a Core that did not stop in time", func(ctx SpecContext) {
		before := c.config()
		c.request()
		c.onStop = func() error { return errors.New("hangs") }
		Expect(move.Run(ctx, c.Config)).
			To(MatchError(ContainSubstring("the Core did not stop: hangs")))
		Expect(c.calls).To(Equal([]string{"stop", "start"}))
		expectBack(before, "hangs")
	})

	It("Should change nothing when it is canceled during the copy",
		func(ctx SpecContext) {
			before := c.config()
			c.request()
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			Expect(move.Run(canceled, c.Config)).To(MatchError(context.Canceled))
			Expect(c.calls).To(BeEmpty())
			expectBack(before, "canceled")
		},
	)

	It("Should do nothing when no move waits", func(ctx SpecContext) {
		none := MatchError("no move of the data waits")
		Expect(move.Run(ctx, c.Config)).To(none)
		c.request()
		Expect(move.Run(ctx, c.Config)).To(Succeed())
		Expect(move.Run(ctx, c.Config)).To(none)
		Expect(c.last().Phase).To(Equal(installation.MovePhaseDone))
	})

	It("Should do nothing when the command that asked for the move is gone",
		func(ctx SpecContext) {
			c.request()
			c.abandon(installation.MovePhaseWaiting)
			Expect(move.Run(ctx, c.Config)).
				To(MatchError("no move of the data waits"))
			Expect(c.calls).To(BeEmpty())
		},
	)
})
