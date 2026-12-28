// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"os"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errDirRefused = errors.New("the removal of the directory was refused")

// holdStepsFS calls list before each List and remove before each Remove, with the path
// from the root, and returns the error of remove.
type holdStepsFS struct {
	xfs.FS
	dir    string
	list   func(name string)
	remove func(name string) error
}

func (f holdStepsFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

func (f holdStepsFS) List(name string) ([]os.FileInfo, error) {
	f.list(path.Join(f.dir, name))
	return f.FS.List(name)
}

func (f holdStepsFS) Remove(name string) error {
	if err := f.remove(path.Join(f.dir, name)); err != nil {
		return err
	}
	return f.FS.Remove(name)
}

// holdStep stops the first call of pass until release closes, and closes entered then.
type holdStep struct {
	used             atomic.Bool
	entered, release chan struct{}
}

func newHoldStep() *holdStep {
	return &holdStep{entered: make(chan struct{}), release: make(chan struct{})}
}

func (s *holdStep) pass() {
	if s.used.CompareAndSwap(false, true) {
		close(s.entered)
		<-s.release
	}
}

var _ = Describe("Check: a repeat Delete before Run ends a failed removal", func() {
	DescribeTable("Should try the removal of the directory again when it comes", func(
		ctx SpecContext,
		holds int,
	) {
		var (
			mem            = xfs.NewMem()
			left, key      = GenerateChannelKey(), GenerateChannelKey()
			leftDir, dir   = strconv.Itoa(int(left)), strconv.Itoa(int(key))
			failed         = make(chan error, 8)
			drop, unlink   = newHoldStep(), newHoldStep()
			lists          = make([]*holdStep, holds)
			listed         atomic.Int32
			hold           atomic.Bool
			failLeft, fail atomic.Bool
		)
		for i := range lists {
			lists[i] = newHoldStep()
		}
		db := DeferCloseContext(openDBOnFS(
			ctx,
			holdStepsFS{
				FS: mem,
				list: func(name string) {
					if !hold.Load() || name != leftDir {
						return
					}
					if n := int(listed.Add(1)); n <= len(lists) {
						lists[n-1].pass()
					}
				},
				remove: func(name string) error {
					switch {
					case name == leftDir && failLeft.CompareAndSwap(false, true),
						name == dir && fail.CompareAndSwap(false, true):
						return errDirRefused
					case name == dir+"/channel":
						drop.pass()
					case strings.HasPrefix(name, dir+"/"):
						unlink.pass()
					}
					return nil
				},
			},
			cesium.WithErrorHandler(func(err error) { failed <- err }),
		))
		DeferCleanup(StartRun(db.Run))
		for _, k := range []cesium.ChannelKey{left, key} {
			Expect(write(
				ctx,
				db,
				10*telem.SecondTS,
				telem.UnaryFrame(k, telem.NewSeriesSecondsTSV(10)),
				testutil.Channel{Key: k, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
		}
		Expect(db.Delete([]cesium.ChannelKey{left})).To(Succeed())
		Eventually(failed).Should(Receive(MatchError(errDirRefused)))
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{left})).
			To(SatisfyAny(Succeed(), MatchError(errDirRefused)))

		// While Keys lists the directory that the first removal left, it holds the
		// lock that Run needs to end the removal of key.
		keysDone, again := make(chan error, len(lists)), make(chan error, 1)
		listKeys := func(s *holdStep) {
			go func() {
				_, err := db.Keys()
				keysDone <- err
			}()
			// A Keys that waits for the lock enters its step later.
			select {
			case <-s.entered:
			case <-time.After(50 * time.Millisecond):
			}
		}
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(drop.entered).Should(BeClosed())
		hold.Store(true)
		listKeys(lists[0])
		Eventually(lists[0].entered).Should(BeClosed())
		// The repeat Delete waits for the lock first, and Run after it.
		go func() { again <- db.Delete([]cesium.ChannelKey{key}) }()
		Consistently(again, 50*time.Millisecond).ShouldNot(Receive())
		close(drop.release)
		Eventually(unlink.entered).Should(BeClosed())
		Consistently(failed, 50*time.Millisecond).ShouldNot(Receive())
		// Delete takes the lock twice. Each later Keys gets it between two writers, so
		// the last one holds Run back once the Delete is done.
		for i, s := range lists[1:] {
			listKeys(s)
			close(lists[i].release)
			Eventually(s.entered).Should(BeClosed())
			time.Sleep(50 * time.Millisecond)
		}
		close(unlink.release)
		Eventually(failed).Should(Receive(MatchError(errDirRefused)))
		close(lists[len(lists)-1].release)
		for range lists {
			Eventually(keysDone).Should(Receive(Succeed()))
		}
		Eventually(again).Should(Receive(Succeed()))
		Eventually(mem.Exists).WithArguments(dir).Should(BeFalse())
		Eventually(db.Keys).Should(ConsistOf(HaveField("Key", left)))
	},
		Entry("after the removal fails", 1, SpecTimeout(time.Minute)),
		Entry("before the removal fails", 3, SpecTimeout(time.Minute)),
	)
})
