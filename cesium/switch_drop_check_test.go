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
	"path"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// holdDirSyncFS holds each sync of the directory dir of the file system that it wraps
// with h.
type holdDirSyncFS struct {
	xfs.FS
	dir string
	h   *syncHold
}

func (f holdDirSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || path.Clean(name) != "." {
		return sub, err
	}
	return holdDirSyncFS{FS: sub, dir: f.dir, h: f.h}, nil
}

func (f holdDirSyncFS) SyncDir(name string) error {
	if path.Clean(name) == f.dir {
		f.h.wait()
	}
	return f.FS.SyncDir(name)
}

// stateStepHold is an executor that holds each step of the owner of the state from its
// arm until its release, and runs every other function at once.
type stateStepHold struct {
	armed   atomic.Bool
	once    sync.Once
	held    chan struct{}
	release chan struct{}
}

func (h *stateStepHold) exec(f func()) {
	name := runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
	if !h.armed.Load() || !strings.HasSuffix(name, "internal/state.(*State).run-fm") {
		go f()
		return
	}
	h.once.Do(func() { close(h.held) })
	go func() {
		<-h.release
		f()
	}()
}

var _ = Describe("Check: a Drop logged ahead of the Seals of a switch", func() {
	It("Should open again after a delete whose Drop goes to the new log before the "+
		"state takes the switch", func(ctx SpecContext) {
		var (
			idx, data = cesium.ChannelKey(1), cesium.ChannelKey(2)
			mem       = xfs.NewMem()
			frames    = &holdFS{FS: mem}
			dirSync   = &syncHold{
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			steps = &stateStepHold{
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			mu    sync.Mutex
			// reported holds each error that the error handler of the first DB got.
			reported []error
		)
		open := func(fs xfs.FS, opts ...cesium.Option) (*cesium.DB, func() error) {
			GinkgoHelper()
			db := MustSucceed(cesium.Open(ctx, "", append([]cesium.Option{
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithClock(clock),
			}, opts...)...))
			stop := GoRun(ctx, db.Run)
			shut := sync.OnceValue(func() error {
				return errors.Join(stop(), db.Close(ctx))
			})
			DeferCleanup(func() { Expect(shut()).To(Succeed()) })
			awaitSwitchArmed(clock)
			return db, shut
		}
		db, shut := open(
			holdDirSyncFS{FS: frames, dir: channelKeyToPath(data), h: dirSync},
			cesium.WithExecutor(steps.exec),
			cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				reported = append(reported, err)
			}),
		)
		releaseDir := sync.OnceFunc(func() { close(dirSync.release) })
		releaseSteps := sync.OnceFunc(func() { close(steps.release) })
		DeferCleanup(func() {
			releaseDir()
			releaseSteps()
			frames.unhold()
		})
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Start:    telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())

		// The removal of data asks the state for the claims, then waits in the sync of
		// the directory, before it logs the Drop.
		dirSync.armed.Store(true)
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(dirSync.held).Should(BeClosed())

		// The log switches to log 2 while the state waits to take the switch.
		var drop log.Entry
		drop.Add(&log.Drop{Key: data})
		frames.hold(drop.Bytes())
		steps.armed.Store(true)
		clock.Advance(25 * time.Hour)
		Eventually(steps.held).Should(BeClosed())
		Eventually(func() (bool, error) { return mem.Exists(log.Name(3)) }).
			Should(BeTrue())

		// The log takes the Drop into log 2, and only then the state takes the switch.
		releaseDir()
		Eventually(frames.waiting).Should(Receive())
		releaseSteps()
		frames.unhold()
		Eventually(func() (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			exists, err := mem.Exists(channelKeyToPath(data))
			return len(reported) > 0 || !exists, err
		}).Should(BeTrue())

		Expect(shut()).To(Succeed())
		mu.Lock()
		Expect(reported).To(BeEmpty())
		mu.Unlock()
		db, _ = open(mem)
		Expect(db.Keys()).To(ConsistOf(HaveField("Key", idx)))
		var stamps []telem.TimeStamp
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
		for s := range frame.Series() {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(Equal([]telem.TimeStamp{
			telem.SecondTS,
			2 * telem.SecondTS,
			3 * telem.SecondTS,
		}))
	})
})
