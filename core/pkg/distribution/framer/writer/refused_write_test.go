// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// resumeHoldFS holds the first open of an existing segment in the directory of each
// channel of holds once its hold is armed, until release.
type resumeHoldFS struct {
	xfs.FS
	holds map[string]*hold
}

func (f *resumeHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &resumeHoldFS{FS: sub, holds: f.holds}, nil
}

func (f *resumeHoldFS) Open(name string, flag int) (xfs.File, error) {
	if m := segmentFile.FindStringSubmatch(name); m != nil && flag&os.O_CREATE == 0 {
		if h, ok := f.holds[m[1]]; ok {
			h.block()
		}
	}
	return f.FS.Open(name, flag)
}

// waitsToLock reports whether a call of fn waits for the write lock of a clock.
func waitsToLock(fn string) func() bool {
	return func() bool {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		for g := range strings.SplitSeq(string(stacks), "\n\n") {
			if strings.Contains(g, "sync.(*RWMutex).Lock(") &&
				strings.Contains(g, fn) {
				return true
			}
		}
		return false
	}
}

var _ = Describe("A write that a session refuses while it gives up its keys", func() {
	var (
		db                      *testDB
		idx, d1, d2, idx2, d3   cesium.ChannelKey
		atFirst, atFree         *hold
		first, free, all, other channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		idx, d1, d2 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		idx2, d3 = GenerateChannelKey(), GenerateChannelKey()
		newHold := func() *hold {
			return &hold{entered: make(chan struct{}), release: make(chan struct{})}
		}
		atFirst, atFree = newHold(), newHold()
		DeferCleanup(atFirst.free)
		DeferCleanup(atFree.free)
		db = openTestDB(ctx, &resumeHoldFS{FS: xfs.NewMem(), holds: map[string]*hold{
			strconv.Itoa(int(d1)): atFirst,
			strconv.Itoa(int(d2)): atFree,
		}})
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesiumtestutil.Channel{Key: d1, Index: idx, DataType: telem.Int64T},
			cesiumtestutil.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
			cesiumtestutil.Channel{
				Key:      idx2,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesiumtestutil.Channel{Key: d3, Index: idx2, DataType: telem.Int64T},
		)).To(Succeed())
		first = channel.Keys{channel.Key(idx), channel.Key(d1)}
		free = channel.Keys{channel.Key(d2)}
		all = channel.Keys{channel.Key(idx), channel.Key(d1), channel.Key(d2)}
		other = channel.Keys{channel.Key(idx2), channel.Key(d3)}
	})
	open := func(
		ctx SpecContext,
		name string,
		auth control.Authority,
		start telem.TimeStamp,
		keys channel.Keys,
	) (*writer.Writer, error) {
		return db.svc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: name, Name: name},
			Keys:           keys,
			Start:          start * telem.SecondTS,
			Authorities:    []control.Authority{auth},
		})
	}
	// write writes the stamps to each index of keys, and 1 to each data channel.
	write := func(w *writer.Writer, keys channel.Keys, stamps ...telem.TimeStamp) bool {
		GinkgoHelper()
		series := make([]telem.Series, len(keys))
		for i, k := range keys {
			if k == channel.Key(idx) || k == channel.Key(idx2) {
				series[i] = telem.NewSeriesSecondsTSV(stamps...)
				continue
			}
			ones := make([]int64, len(stamps))
			for j := range ones {
				ones[j] = 1
			}
			series[i] = telem.NewSeries(ones)
		}
		return MustSucceed(w.Write(frame.NewMulti(keys, series)))
	}
	// openHeld stores samples, and returns a writer of first at authority 1 and one of
	// all at authority 2 that claims nothing. No writer claims d2, and its segment is
	// open for the next one.
	openHeld := func(ctx SpecContext) (holder, w *writer.Writer) {
		GinkgoHelper()
		before := MustSucceed(open(ctx, "before", 1, 10, all))
		Expect(write(before, all, 10, 11, 12)).To(BeTrue())
		Expect(before.Close()).To(Succeed())
		holder = MustSucceed(open(ctx, "holder", 1, 13, first))
		data := MustSucceed(open(ctx, "data", 1, 13, free))
		w = MustSucceed(open(ctx, "writer", 2, 13, all))
		Expect(data.Close()).To(Succeed())
		return holder, w
	}
	// startWrite starts a write of w, and returns once storage refused the keys of
	// first and the write still holds the clock.
	startWrite := func(w *writer.Writer) <-chan bool {
		GinkgoHelper()
		done := make(chan bool, 1)
		atFree.armed.Store(true)
		go func() {
			defer GinkgoRecover()
			defer close(done)
			done <- write(w, all, 13, 14)
		}()
		Eventually(atFree.entered).Should(BeClosed())
		return done
	}
	expectStored := func(ctx SpecContext) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, d1, d2))
		for _, k := range []cesium.ChannelKey{idx, d1, d2} {
			Expect(fr.Get(k).Len()).To(Equal(int64(5)))
		}
	}

	It("Should store the write when the holder closes after the refusal", func(
		ctx SpecContext,
	) {
		holder, w := openHeld(ctx)
		done := startWrite(w)
		closed := make(chan error, 1)
		go func() { closed <- holder.Close() }()
		Eventually(waitsToLock(".(*session).close(")).Should(BeTrue())
		atFree.free()
		Eventually(done).Should(Receive(BeTrue()))
		Eventually(closed).Should(Receive(Succeed()))
		Expect(w.Close()).To(Succeed())
		expectStored(ctx)
	})

	It(
		"Should store the write when the open of the holder fails after the refusal",
		func(
			ctx SpecContext,
		) {
			stored := MustSucceed(open(ctx, "stored", 1, 10, other))
			Expect(write(stored, other, 10, 20, 30)).To(BeTrue())
			Expect(stored.Close()).To(Succeed())
			holder, w := openHeld(ctx)
			Expect(holder.Close()).To(Succeed())
			atFirst.armed.Store(true)
			failed := make(chan error, 1)
			// The start is after the samples of first, and between those of other.
			go func() {
				_, err := open(ctx, "failed", 1, 15, append(first, other...))
				failed <- err
			}()
			Eventually(atFirst.entered).Should(BeClosed())
			done := startWrite(w)
			atFirst.free()
			Eventually(waitsToLock(".(*Service).openShared(")).Should(BeTrue())
			atFree.free()
			Eventually(done).Should(Receive(BeTrue()))
			Eventually(failed).Should(Receive(MatchError(validate.ErrValidation)))
			Expect(w.Close()).To(Succeed())
			expectStored(ctx)
		},
	)
})
