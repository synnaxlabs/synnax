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
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// clockEndHold holds the first Sync of a file in the directory dir once armed, until
// release closes. dir is atomic, since the DB syncs files in the background.
type clockEndHold struct {
	dir     atomic.Pointer[string]
	armed   atomic.Bool
	held    chan struct{}
	release chan struct{}
	free    sync.Once
}

func (h *clockEndHold) Free() { h.free.Do(func() { close(h.release) }) }

// catch makes the hold catch a Sync of a file of the channel key.
func (h *clockEndHold) catch(key cesium.ChannelKey) {
	dir := strconv.FormatUint(uint64(key), 10)
	h.dir.Store(&dir)
}

// clockEndFS calls its hold on each Sync of a file. Sub wraps the sub FS, since Cesium
// reaches every file through one.
type clockEndFS struct {
	fs.FS
	dir  string
	hold *clockEndHold
}

func (f clockEndFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return clockEndFS{FS: sub, dir: path.Join(f.dir, name), hold: f.hold}, nil
}

func (f clockEndFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return clockEndFile{
		File: file,
		dir:  path.Join(f.dir, path.Dir(name)),
		hold: f.hold,
	}, nil
}

type clockEndFile struct {
	fs.File
	dir  string
	hold *clockEndHold
}

func (f clockEndFile) Sync() error {
	h := f.hold
	if dir := h.dir.Load(); dir != nil &&
		slices.Contains(strings.Split(f.dir, "/"), *dir) &&
		h.armed.CompareAndSwap(true, false) {
		close(h.held)
		<-h.release
	}
	return f.File.Sync()
}

var _ = Describe("Clock end check", func() {
	var (
		db        *testDB
		hold      *clockEndHold
		y, d1, d2 cesium.ChannelKey
		keys      []cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		hold = &clockEndHold{held: make(chan struct{}), release: make(chan struct{})}
		db = mustOpenDBOnFS(ctx, clockEndFS{FS: fs.NewMem(), hold: hold})
		DeferCleanup(hold.Free)
		y = db.createStored(ctx, telem.Int64T)
		d1, d2 = db.createStored(ctx, telem.Int64T), db.createStored(ctx, telem.Int64T)
		hold.catch(y)
		keys = []cesium.ChannelKey{y, d1, d2}
	})
	// openBoth opens the session that writes the clock of y and the clock of d1 and d2,
	// and writes one sample to each channel of it.
	openBoth := func(ctx SpecContext) *storageWriter {
		GinkgoHelper()
		w := db.mustOpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: "both", Name: "both"},
			Channels:       keys,
			TimeGroups:     [][]cesium.ChannelKey{{y}, {d1, d2}},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{200},
		})
		MustSucceed(w.Write(ctx, w.frame(keys, 10)))
		return w
	}
	// data returns the configuration of a session that takes d2 from every other one.
	data := func() storageConfig {
		return storageConfig{
			ControlSubject: control.Subject{Key: "data", Name: "data"},
			Channels:       []cesium.ChannelKey{d2},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{250},
		}
	}

	It("Should refuse to end the domain of a clock while another session controls "+
		"one of its channels", func(ctx SpecContext) {
		both := openBoth(ctx)
		db.mustOpenWriter(ctx, data())
		Expect(
			both.EndDomain(ctx, both.clock(y), both.clock(d1)),
		).To(MatchError(control.ErrUnauthorized))
	})

	It("Should end the domain of each clock of a call when another session takes "+
		"one of their channels while the call syncs the ends",
		func(ctx SpecContext) {
			// The call ends each domain before it syncs, so the take lands after the
			// ends.
			both := openBoth(ctx)
			hold.armed.Store(true)
			var (
				err  error
				done = make(chan struct{})
			)
			go func() {
				defer GinkgoRecover()
				defer close(done)
				err = both.EndDomain(ctx, both.clock(y), both.clock(d1))
			}()
			DeferCleanup(func() {
				hold.Free()
				Eventually(done).Should(BeClosed())
			})
			Eventually(ctx, hold.held).Should(BeClosed())
			opened := make(chan *storageWriter, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(db.OpenWriter(ctx, data()))
			}()
			var d *storageWriter
			Eventually(ctx, opened).Should(Receive(&d))
			DeferCleanup(func() { Expect(d.Close()).To(Succeed()) })
			Consistently(done).ShouldNot(BeClosed(), "the hold did not catch the end")
			hold.Free()
			Eventually(ctx, done).Should(BeClosed())
			Expect(err).ToNot(HaveOccurred())
		})

	It(
		"Should keep the samples that the next holder of a channel writes while the end "+
			"of domain of the last holder is held",
		func(ctx SpecContext) {
			held := []cesium.ChannelKey{d1}
			last := db.mustOpenWriter(ctx, storageConfig{
				ControlSubject: control.Subject{Key: "last", Name: "last"},
				Channels:       held,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{100},
			})
			// The end of domain commits the write first, and the hold catches the sync
			// of
			// that commit.
			MustSucceed(last.Write(ctx, last.frame(held, 10)))
			hold.catch(d1)
			hold.armed.Store(true)
			ended := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(ended)
				Expect(last.EndDomain(ctx, last.clock(d1))).To(
					Or(Succeed(), MatchError(control.ErrUnauthorized)),
				)
			}()
			DeferCleanup(func() {
				hold.Free()
				Eventually(ended).Should(BeClosed())
			})
			Eventually(ctx, hold.held).Should(BeClosed())
			var (
				next    *storageWriter
				nextErr error
				wrote   = make(chan struct{})
			)
			// The next holder takes the channel and writes one sample to it. A
			// handoff that waits for the end opens after the hold frees.
			go func() {
				defer GinkgoRecover()
				defer close(wrote)
				if next, nextErr = db.OpenWriter(ctx, storageConfig{
					ControlSubject: control.Subject{Key: "next", Name: "next"},
					Channels:       held,
					Start:          11 * telem.SecondTS,
					Authorities:    []control.Authority{200},
				}); nextErr != nil {
					return
				}
				_, nextErr = next.Write(ctx, next.frame(held, 11))
			}()
			DeferCleanup(func() {
				Eventually(wrote).Should(BeClosed())
				if next != nil {
					Expect(next.Close()).To(Succeed())
				}
			})
			Consistently(ended).ShouldNot(BeClosed(), "the hold did not catch the end")
			hold.Free()
			Eventually(ctx, ended).Should(BeClosed())
			Eventually(ctx, wrote).Should(BeClosed())
			Expect(nextErr).ToNot(HaveOccurred())
			Expect(next.Commit(ctx)).To(Equal(11*telem.SecondTS + 1))
			Expect(db.stamps(ctx, d1)).To(Equal([]telem.TimeStamp{
				10 * telem.SecondTS, 11 * telem.SecondTS,
			}))
			Expect(db.values(ctx, telem.TimeRangeMax, d1)).To(Equal([]int64{10, 11}))
		},
	)

	It("Should end the domain of a clock when another session takes one of its "+
		"channels while the call syncs the end", func(ctx SpecContext) {
		clock := []cesium.ChannelKey{d1, d2}
		last := db.mustOpenWriter(ctx, storageConfig{
			ControlSubject: control.Subject{Key: "last", Name: "last"},
			Channels:       clock,
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{100},
		})
		MustSucceed(last.Write(ctx, last.frame(clock, 10)))
		// The end of domain commits the write first, and the hold catches the sync of
		// that commit.
		hold.catch(d1)
		hold.armed.Store(true)
		var (
			err  error
			done = make(chan struct{})
		)
		go func() {
			defer GinkgoRecover()
			defer close(done)
			err = last.EndDomain(ctx, last.clock(d1))
		}()
		DeferCleanup(func() {
			hold.Free()
			Eventually(done).Should(BeClosed())
		})
		Eventually(ctx, hold.held).Should(BeClosed())
		opened := make(chan *storageWriter, 1)
		go func() {
			defer GinkgoRecover()
			opened <- MustSucceed(db.OpenWriter(ctx, data()))
		}()
		// The end comes before the sync, so the take lands after it, whether the open
		// lands while the sync is held or waits for it.
		var d *storageWriter
		select {
		case d = <-opened:
		case <-time.After(500 * time.Millisecond):
		}
		Consistently(done).ShouldNot(BeClosed(), "the hold did not catch the end")
		hold.Free()
		Eventually(ctx, done).Should(BeClosed())
		if d == nil {
			Eventually(ctx, opened).Should(Receive(&d))
		}
		DeferCleanup(func() { Expect(d.Close()).To(Succeed()) })
		Expect(err).ToNot(HaveOccurred())
	})
})
