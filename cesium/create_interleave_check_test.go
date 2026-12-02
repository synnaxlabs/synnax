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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// opHold holds the first file operation that match accepts after arm, until release.
type opHold struct {
	match   func(op, name string) bool
	held    chan struct{}
	free    chan struct{}
	release func()
	armed   atomic.Bool
}

func newOpHold(match func(op, name string) bool) *opHold {
	h := &opHold{match: match, held: make(chan struct{}), free: make(chan struct{})}
	h.release = sync.OnceFunc(func() { close(h.free) })
	return h
}

func (h *opHold) wait(op, name string) {
	if !h.match(op, name) || !h.armed.CompareAndSwap(true, false) {
		return
	}
	close(h.held)
	<-h.free
}

// opHoldFS calls each of its holds before each Sync and WriteAt of a file, in each
// directory.
type opHoldFS struct {
	xfs.FS
	holds []*opHold
	dir   string
}

func (f opHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return opHoldFS{FS: sub, holds: f.holds, dir: path.Join(f.dir, name)}, nil
}

func (f opHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return opHoldFile{File: file, holds: f.holds, name: path.Join(f.dir, name)}, nil
}

type opHoldFile struct {
	xfs.File
	holds []*opHold
	name  string
}

func (f opHoldFile) wait(op string) {
	for _, h := range f.holds {
		h.wait(op, f.name)
	}
}

func (f opHoldFile) Sync() error {
	f.wait("sync")
	return f.File.Sync()
}

func (f opHoldFile) WriteAt(p []byte, off int64) (int, error) {
	f.wait("write")
	return f.File.WriteAt(p, off)
}

var _ = Describe("Create interleavings", func() {
	const index, data cesium.ChannelKey = 1, 2
	// createSync matches the sync of a meta file that a create writes, which it makes
	// with no lock held, after it reserves its keys and before it opens its channels.
	createSync := func(op, name string) bool {
		return op == "sync" && strings.HasSuffix(name, ".tmp")
	}
	// holdWhile releases each hold when the spec ends. Cleanups run last first, so a
	// spec calls it after it opens db, and a hold releases before db closes, since
	// Close waits for a held create.
	holdWhile := func(holds ...*opHold) {
		for _, h := range holds {
			DeferCleanup(h.release)
		}
	}

	It("Should refuse a delete of the index of a channel that a held create adds, "+
		"and open after", func(ctx SpecContext) {
		create := newOpHold(createSync)
		fs := xfs.NewMem()
		db := openDBOnFS(ctx, opHoldFS{FS: fs, holds: []*opHold{create}})
		stop := GoRun(ctx, db.Run)
		closeDB := sync.OnceValue(func() error {
			return errors.Join(stop(), db.Close())
		})
		DeferCleanup(func() { Expect(closeDB()).To(Succeed()) })
		holdWhile(create)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      index,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		create.armed.Store(true)
		created := make(chan error, 1)
		go func() {
			created <- db.CreateChannel(ctx, cesium.Channel{
				Key:      data,
				Index:    index,
				DataType: telem.Int64T,
			})
		}()
		Eventually(create.held).Should(BeClosed())
		var (
			deleted   atomic.Bool
			deleteErr atomic.Pointer[error]
		)
		go func() {
			err := db.DeleteChannels([]cesium.ChannelKey{index})
			deleteErr.Store(&err)
			deleted.Store(true)
		}()
		Consistently(func() bool {
			return deleted.Load() && *deleteErr.Load() == nil
		}).WithTimeout(300*time.Millisecond).Should(
			BeFalse(),
			"the delete of the index ended while a create of its dependent was held",
		)
		create.release()
		Eventually(created).Should(Receive(BeNil()))
		Eventually(deleted.Load).Should(BeTrue())
		Expect(*deleteErr.Load()).To(MatchError(ContainSubstring("indexes data")))
		Expect(closeDB()).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs)
		MustSucceed(db.RetrieveChannels(ctx, index, data))
	})

	It("Should hold a write in the range of a time range delete of the index of a "+
		"channel that a held create adds, until the delete ends", func(ctx SpecContext) {
		create := newOpHold(createSync)
		indexWrite := newOpHold(func(op, name string) bool {
			return op == "write" && name == path.Join("1", "index.domain")
		})
		db := mustOpenDBOnFS(ctx, opHoldFS{
			FS:    xfs.NewMem(),
			holds: []*opHold{create, indexWrite},
		})
		holdWhile(create, indexWrite)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      index,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(db.Write(ctx, telem.SecondTS, telem.UnaryFrame(
			index,
			telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9),
		))).To(Succeed())
		create.armed.Store(true)
		created := make(chan error, 1)
		go func() {
			created <- db.CreateChannel(ctx, cesium.Channel{
				Key:      data,
				Index:    index,
				DataType: telem.Int64T,
			})
		}()
		Eventually(create.held).Should(BeClosed())
		indexWrite.armed.Store(true)
		deleted := make(chan error, 1)
		go func() {
			deleted <- db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{index},
				(2 * telem.SecondTS).Range(5*telem.SecondTS),
			)
		}()
		Eventually(indexWrite.held).Should(BeClosed())
		create.release()
		Eventually(created).Should(Receive(BeNil()))
		type opened struct {
			w   *cesium.Writer
			err error
		}
		opens := make(chan opened, 1)
		go func() {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:       []cesium.ChannelKey{data},
				Start:          3 * telem.SecondTS,
				ControlSubject: testSubject,
			})
			opens <- opened{w: w, err: err}
		}()
		Consistently(opens).WithTimeout(300*time.Millisecond).ShouldNot(
			Receive(),
			"a writer opened in the range of a running time range delete",
		)
		indexWrite.release()
		Eventually(deleted).Should(Receive(BeNil()))
		var o opened
		Eventually(opens).Should(Receive(&o))
		Expect(o.err).ToNot(HaveOccurred())
		Expect(o.w.Close()).To(Succeed())
	})
})
