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
	"github.com/synnaxlabs/cesium/testutil"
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
				cesium.WithChunkSize(size),
				// Run ends only once the file of the next log is on disk.
				cesium.WithLogFileSize(minLogFileSize),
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
			keys := []cesium.ChannelKey{1, 2}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock: 1, Channels: keys, Start: 10 * telem.SecondTS,
				Types: testutil.Types(withIndex(1, 2, telem.Int64T)...),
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
				GinkgoHelper()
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
			if wantErr != nil && emitErr == nil {
				Expect(it.Error()).To(MatchError(wantErr))
				Expect(it.Close()).To(MatchError(wantErr))
			} else {
				Expect(it.Error()).To(Succeed())
				Expect(it.Close()).To(Succeed())
			}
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
	next           atomic.Pointer[blockedRead]
}

type blockedRead struct {
	name   string
	resume chan struct{}
}

func (r *shutdownReads) hold() *blockedRead {
	b := &blockedRead{resume: make(chan struct{})}
	r.next.Store(b)
	return b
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
	if pause := s.reads.next.Swap(nil); pause != nil {
		pause.name = s.name
		select {
		case <-pause.resume:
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

type shutdownCase struct {
	db    *cesium.DB
	reads *shutdownReads
	stop  func()
}

func openShutdownDB(
	t *testing.T,
	dir string,
	reads *shutdownReads,
	chunkSize int64,
) *cesium.DB {
	t.Helper()
	g := NewWithT(t)
	disk, err := fs.Default.Sub(dir)
	g.Expect(err).NotTo(HaveOccurred())
	db, err := cesium.Open(
		t.Context(),
		"",
		cesium.WithFS(shutdownDisk{disk, reads}),
		cesium.WithChunkSize(chunkSize),
		cesium.WithLogFileSize(minLogFileSize),
	)
	g.Expect(err).NotTo(HaveOccurred())
	return db
}

// wholeRead is a chunk size that holds the samples of writeShutdownPair in one chunk.
const wholeRead = 8

// firstRead returns the folder of the channel that an automatic span of channels 2 and
// 1 reads first.
func firstRead(chunkSize int64) string {
	if chunkSize >= wholeRead {
		return "2/"
	}
	// The end of a cut chunk is the stamp of the next sample.
	return "1/"
}

// synctest needs a testing.T to wait until shutdown blocks on the active read.
func duringShutdown(
	t *testing.T,
	chunkSize int64,
	check func(*testing.T, shutdownCase),
) {
	t.Helper()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		ctx := t.Context()
		reads := &shutdownReads{}
		block := reads.hold()
		db := openShutdownDB(t, dir, reads, chunkSize)
		runCtx, cancel := context.WithCancel(ctx)
		var runErr error
		var stopped bool
		go func() {
			runErr = db.Run(runCtx)
			stopped = true
		}()
		resume := sync.OnceFunc(func() { close(block.resume) })
		defer func() {
			resume()
			cancel()
			synctest.Wait()
			g.Expect(stopped).To(BeTrue())
			g.Expect(runErr).NotTo(HaveOccurred())
			g.Expect(db.Close(ctx)).To(Succeed())
			g.Expect(reads.closed.Load()).To(Equal(reads.opened.Load()))
		}()
		writeShutdownPair(t, db)
		it, err := db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{2, 1}, Bounds: telem.TimeRangeMax,
		})
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(it.SeekFirst(ctx)).To(BeTrue())
		reads.armed.Store(true)
		var moved bool
		go func() { moved = it.Next(ctx, cesium.AutoSpan) }()
		synctest.Wait()
		g.Expect(block.name).To(HavePrefix(firstRead(chunkSize)))
		stop := func() {
			cancel()
			synctest.Wait()
			g.Expect(stopped).To(BeFalse())
		}
		if check == nil {
			stop()
		} else {
			check(t, shutdownCase{db, reads, stop})
		}
		g.Expect(stopped).To(BeFalse())
		resume()
		synctest.Wait()
		g.Expect(moved).To(BeTrue())
		g.Expect(it.Close()).To(Succeed())
		if check == nil {
			g.Expect(reads.opened.Load()).To(Equal(int32(2)))
		}
	})
}

func TestShutdownWaitsForBothChannels(t *testing.T) {
	duringShutdown(t, wholeRead, nil)
}

func TestShutdownRefusesReads(t *testing.T) {
	for _, op := range []string{
		"SeekFirst", "SeekLE", "Next", "Prev", "NextChunks", "PrevChunks", "SetBounds",
	} {
		t.Run(op, func(t *testing.T) {
			duringShutdown(t, wholeRead, func(t *testing.T, c shutdownCase) {
				t.Helper()
				g := NewWithT(t)
				ctx := t.Context()
				it, err := c.db.OpenIterator(cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{2}, Bounds: telem.TimeRangeMax,
				})
				g.Expect(err).NotTo(HaveOccurred())
				if strings.HasPrefix(op, "Prev") {
					g.Expect(it.SeekLast(ctx)).To(BeTrue())
				} else {
					g.Expect(it.SeekFirst(ctx)).To(BeTrue())
				}
				c.stop()
				switch op {
				case "SeekFirst":
					g.Expect(it.SeekFirst(ctx)).To(BeFalse())
				case "SeekLE":
					g.Expect(it.SeekLE(ctx, 12*telem.SecondTS)).To(BeFalse())
				case "Next", "SetBounds":
					g.Expect(it.Next(ctx, cesium.AutoSpan)).To(BeFalse())
				case "Prev":
					g.Expect(it.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
				case "NextChunks", "PrevChunks":
					read := it.NextChunks
					if op == "PrevChunks" {
						read = it.PrevChunks
					}
					emits := 0
					ok, err := read(ctx, 4*telem.Second, func(cesium.Frame) error {
						emits++
						return nil
					})
					g.Expect(ok).To(BeFalse())
					g.Expect(err).To(MatchError(cesium.ErrDBClosed))
					g.Expect(emits).To(BeZero())
				}
				g.Expect(it.Error()).To(MatchError(cesium.ErrDBClosed))
				if op == "SetBounds" {
					it.SetBounds((10 * telem.SecondTS).SpanRange(4 * telem.Second))
					g.Expect(it.Error()).To(Succeed())
					g.Expect(it.Close()).To(Succeed())
				} else {
					g.Expect(it.Close()).To(MatchError(cesium.ErrDBClosed))
				}
			})
		})
	}
}

func TestShutdownFinishesAllChunks(t *testing.T) {
	for _, op := range []string{"Next", "Prev", "AutoSpan"} {
		t.Run(op, func(t *testing.T) {
			chunkSize := int64(2)
			if op == "AutoSpan" {
				chunkSize = wholeRead
			}
			duringShutdown(t, chunkSize, func(t *testing.T, c shutdownCase) {
				t.Helper()
				g := NewWithT(t)
				ctx := t.Context()
				it, err := c.db.OpenIterator(cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{2, 1},
					Bounds:   (10 * telem.SecondTS).SpanRange(4 * telem.Second),
				})
				g.Expect(err).NotTo(HaveOccurred())
				seek, read := it.SeekFirst, it.Next
				if op == "Prev" {
					seek, read = it.SeekLast, it.Prev
				}
				g.Expect(seek(ctx)).To(BeTrue())
				block := c.reads.hold()
				resume := sync.OnceFunc(func() { close(block.resume) })
				defer resume()
				var moved bool
				span := 4 * telem.Second
				if op == "AutoSpan" {
					span = cesium.AutoSpan
				}
				go func() { moved = read(ctx, span) }()
				synctest.Wait()
				g.Expect(block.name).To(HaveSuffix(".seg"))
				c.stop()
				resume()
				synctest.Wait()
				g.Expect(moved).To(BeTrue())
				g.Expect(it.Error()).To(Succeed())
				data, stamps := it.Value().Get(2).Series, it.Value().Get(1).Series
				if op == "AutoSpan" {
					values := telem.NewSeriesV[int64](101, 202, 303, 404)
					times := telem.NewSeriesSecondsTSV(10, 11, 12, 13)
					g.Expect(data[0].Data).To(Equal(values.Data))
					g.Expect(stamps[0].Data).To(Equal(times.Data))
					g.Expect(it.Close()).To(Succeed())
					return
				}
				g.Expect(data).To(HaveLen(4))
				g.Expect(stamps).To(HaveLen(4))
				for j, value := range []int64{101, 202, 303, 404} {
					g.Expect(data[j].Data).To(Equal(telem.NewSeriesV(value).Data))
					stamp := telem.NewSeriesSecondsTSV(telem.TimeStamp(10 + j))
					g.Expect(stamps[j].Data).To(Equal(stamp.Data))
				}
				g.Expect(it.Close()).To(Succeed())
			})
		})
	}
}

func writeShutdownPair(t *testing.T, db *cesium.DB) {
	t.Helper()
	g := NewWithT(t)
	ctx := t.Context()
	keys := []cesium.ChannelKey{1, 2}
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Clock:    1,
		Channels: keys,
		Start:    10 * telem.SecondTS,
		Types:    testutil.Types(withIndex(1, 2, telem.Int64T)...),
	})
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
}
