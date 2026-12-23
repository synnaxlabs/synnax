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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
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

// waitsToLock reports whether a call of fn waits for the write lock of a group.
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
		atFirst, atFree         *hold
		first, free, all, other channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		newHold := func() *hold {
			return &hold{entered: make(chan struct{}), release: make(chan struct{})}
		}
		atFirst, atFree = newHold(), newHold()
		DeferCleanup(atFirst.free)
		DeferCleanup(atFree.free)
		holds := make(map[string]*hold)
		db = openTestDB(ctx, &resumeHoldFS{FS: xfs.NewMem(), holds: holds})
		d1, d2 := db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
		holds[strconv.Itoa(int(d1))] = atFirst
		holds[strconv.Itoa(int(d2))] = atFree
		first = channel.Keys{channel.Key(d1)}
		free = channel.Keys{channel.Key(d2)}
		all = channel.Keys{channel.Key(d1), channel.Key(d2)}
		other = channel.Keys{channel.Key(db.createStored(ctx, telem.Int64T))}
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
	write := func(w *writer.Writer, keys channel.Keys, seconds ...telem.TimeStamp) bool {
		GinkgoHelper()
		return MustSucceed(w.Write(clockedFrame(w, keys, seconds...)))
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
	// first and the write still holds the lock of the group.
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
		for _, k := range all {
			Expect(db.values(ctx, telem.TimeRangeMax, uint32(k))).
				To(Equal([]int64{10, 11, 12, 13, 14}))
			Expect(db.stamps(ctx, uint32(k))).To(HaveLen(5))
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
