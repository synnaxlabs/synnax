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
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointer log read shutdown", func() {
	callerErr := errors.New("emit failed")
	DescribeTable(
		"Should let Run end inside emit",
		func(ctx SpecContext, prev bool, size int64, emitErr, wantErr error) {
			db := MustSucceed(cesium.Open(ctx, GinkgoT().TempDir(),
				cesium.WithPointerLog(), cesium.WithChunkSize(size),
			))
			runCtx, cancel := context.WithCancel(ctx)
			stopped := make(chan struct{})
			var runErr error
			go func() {
				runErr = db.Run(runCtx)
				close(stopped)
			}()
			DeferCleanup(func(ctx SpecContext) {
				cancel()
				Eventually(stopped, 5*time.Second).Should(BeClosed())
				Expect(runErr).NotTo(HaveOccurred())
				Expect(db.Close(ctx)).To(Succeed())
			})
			Expect(db.CreateChannel(ctx,
				cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
			)).To(Succeed())
			keys := []cesium.ChannelKey{1, 2}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock: 1, Channels: keys, Start: 10 * telem.SecondTS,
			}))
			frame := telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				telem.NewSeriesV[int64](101, 202, 303, 404),
			})
			_, skipped := MustSucceed2(w.Write(ctx, frame, nil))
			Expect(skipped).To(BeFalse())
			_, skipped = MustSucceed2(w.Commit(ctx, nil))
			Expect(skipped).To(BeFalse())
			Expect(w.Close(ctx)).To(Succeed())
			it := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{2},
				Bounds:   (10 * telem.SecondTS).SpanRange(4 * telem.Second),
			}))
			seek, read := it.SeekFirst, it.NextChunks
			if prev {
				seek, read = it.SeekLast, it.PrevChunks
			}
			Expect(seek(ctx)).To(BeTrue())
			var values []int64
			emit := func(fr cesium.Frame) error {
				for _, s := range fr.Get(2).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				cancel()
				Eventually(stopped, 5*time.Second).Should(BeClosed())
				Expect(runErr).NotTo(HaveOccurred())
				return emitErr
			}
			if wantErr == nil {
				Expect(MustSucceed(read(ctx, 4*telem.Second, emit))).To(BeTrue())
			} else {
				Expect(read(ctx, 4*telem.Second, emit)).Error().To(MatchError(wantErr))
			}
			Expect(values).To(Equal([]int64{101, 202, 303, 404}[:size]))
			Expect(it.Error()).To(Succeed())
			Expect(it.Close()).To(Succeed())
		},
		Entry("before another chunk", false, int64(2), nil, cesium.ErrDBClosed),
		Entry("before another reverse chunk", true, int64(2), nil, cesium.ErrDBClosed),
		Entry("on the last chunk", false, int64(4), nil, nil),
		Entry("on the last reverse chunk", true, int64(4), nil, nil),
		Entry(
			"on an error before another chunk",
			false,
			int64(2),
			callerErr,
			callerErr,
		),
		Entry("on an error in the last chunk", true, int64(4), callerErr, callerErr),
	)
})

type shutdownDisk struct {
	fs.FS
	reads *shutdownReads
}

type shutdownReads struct {
	armed          atomic.Bool
	opened, closed atomic.Int32
	started        atomic.Bool
	blocked        string
	resume         chan struct{}
}

func (d shutdownDisk) Sub(path string) (fs.FS, error) {
	if path == "" {
		return d, nil
	}
	sub, err := d.FS.Sub(path)
	if err != nil {
		return nil, err
	}
	return shutdownDisk{sub, d.reads}, nil
}

func (d shutdownDisk) Open(name string, flags int) (fs.File, error) {
	f, err := d.FS.Open(name, flags)
	if err != nil || !d.reads.armed.Load() || !strings.HasSuffix(name, ".seg") {
		return f, err
	}
	d.reads.opened.Add(1)
	return &shutdownSegment{f, d.reads, name}, nil
}

type shutdownSegment struct {
	fs.File
	reads *shutdownReads
	name  string
}

func (s *shutdownSegment) ReadAt(b []byte, off int64) (int, error) {
	if s.reads.started.CompareAndSwap(false, true) {
		s.reads.blocked = s.name
		select {
		case <-s.reads.resume:
		case <-time.After(5 * time.Second):
			return 0, context.DeadlineExceeded
		}
	}
	return s.File.ReadAt(b, off)
}

func (s *shutdownSegment) Close() error {
	if err := s.File.Close(); err != nil {
		return err
	}
	s.reads.closed.Add(1)
	return nil
}

// synctest needs a testing.T to wait until shutdown blocks on the active read.
func TestShutdownWaitsForBothChannels(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		ctx := t.Context()
		disk, err := fs.Default.Sub(dir)
		g.Expect(err).NotTo(HaveOccurred())
		reads := &shutdownReads{resume: make(chan struct{})}
		db, err := cesium.Open(
			ctx,
			"",
			cesium.WithPointerLog(),
			cesium.WithFS(shutdownDisk{disk, reads}),
		)
		g.Expect(err).NotTo(HaveOccurred())
		runCtx, cancel := context.WithCancel(ctx)
		var runErr error
		var stopped bool
		go func() {
			runErr = db.Run(runCtx)
			stopped = true
		}()
		resume := sync.OnceFunc(func() { close(reads.resume) })
		defer func() {
			resume()
			cancel()
			synctest.Wait()
			g.Expect(stopped).To(BeTrue())
			g.Expect(runErr).NotTo(HaveOccurred())
			g.Expect(db.Close(ctx)).To(Succeed())
			g.Expect(reads.closed.Load()).To(Equal(reads.opened.Load()))
		}()
		stamps, values := writeShutdownPair(t, db)
		it, err := db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{2, 1}, Bounds: telem.TimeRangeMax,
		})
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(it.SeekFirst(ctx)).To(BeTrue())
		reads.armed.Store(true)
		var moved bool
		go func() { moved = it.Next(ctx, cesium.AutoSpan) }()
		synctest.Wait()
		g.Expect(reads.blocked).To(HavePrefix("2/"))
		cancel()
		synctest.Wait()
		g.Expect(stopped).To(BeFalse())
		resume()
		synctest.Wait()
		g.Expect(moved).To(BeTrue())
		g.Expect(it.Value().Get(2).Series[0].Data).To(Equal(values.Data))
		g.Expect(it.Value().Get(1).Series[0].Data).To(Equal(stamps.Data))
		g.Expect(it.Close()).To(Succeed())
		g.Expect(reads.opened.Load()).To(Equal(int32(2)))
	})
}

func writeShutdownPair(t *testing.T, db *cesium.DB) (telem.Series, telem.Series) {
	t.Helper()
	g := NewWithT(t)
	ctx := t.Context()
	g.Expect(db.CreateChannel(ctx,
		cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
	)).To(Succeed())
	keys := []cesium.ChannelKey{1, 2}
	w, err := db.OpenWriter(
		ctx,
		cesium.WriterConfig{Clock: 1, Channels: keys, Start: 10 * telem.SecondTS},
	)
	g.Expect(err).NotTo(HaveOccurred())
	stamps := telem.NewSeriesSecondsTSV(10, 11, 12, 13)
	values := telem.NewSeriesV[int64](101, 202, 303, 404)
	_, skipped, err := w.Write(
		ctx,
		telem.MultiFrame(keys, []telem.Series{stamps, values}),
		nil,
	)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(skipped).To(BeFalse())
	_, skipped, err = w.Commit(ctx, nil)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(skipped).To(BeFalse())
	g.Expect(w.Close(ctx)).To(Succeed())

	return stamps, values
}
