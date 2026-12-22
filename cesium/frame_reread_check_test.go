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
	"encoding/binary"
	"math/rand/v2"
	"os"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the second read of a frame at open", func() {
	open := func(ctx context.Context, fs xfs.FS) (*cesium.DB, error) {
		return cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(telem.Size(8*log.DeleteReserve)),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
	}
	// filled returns a database with n samples of index channel 1, each written and
	// committed by its own open and clean close, so the log holds a frame for each
	// commit and a mark after it. It returns a matcher of the samples, which a read
	// returns as one series for each.
	filled := func(ctx context.Context, n int) (xfs.FS, types.GomegaMatcher) {
		GinkgoHelper()
		fs := xfs.NewMem()
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			db := MustSucceed(open(ctx, fs))
			stop := StartRun(db.Run)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{1}, Start: stamps[i], Clock: 1,
				Types: testutil.Types(testutil.Channel{
					Key: 1, IsIndex: true, DataType: telem.TimestampT,
				}),
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{1},
				[]telem.Series{telem.NewSeriesV(stamps[i])},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}
		want := make([]any, n)
		for i, stamp := range stamps {
			want[i] = MatchSeriesData(telem.NewSeriesV(stamp))
		}
		return fs, HaveExactElements(want...)
	}
	type span struct{ start, end int64 }
	// frames returns the frames of log 1 in fs, in order. Each starts where the frame
	// before it ends, or at the next block when no frame starts there.
	frames := func(fs xfs.FS) []span {
		GinkgoHelper()
		b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
		var spans []span
		for at := int64(log.FramesStart); ; {
			size, ok := log.FrameSize(b[at:])
			if !ok {
				at = (at + log.BlockSize - 1) &^ (log.BlockSize - 1)
				if at > int64(len(b)) {
					break
				}
				if size, ok = log.FrameSize(b[at:]); !ok {
					break
				}
			}
			spans = append(spans, span{start: at, end: at + int64(size)})
			at += int64(size)
		}
		return spans
	}
	// copied returns a copy of fs that counts the opens of log 1 in opens, and damages
	// the byte at of log 1 in the first read that covers it when at is not negative.
	copied := func(fs xfs.FS, at int64, opens *atomic.Int64) rereadCheckFS {
		GinkgoHelper()
		image := xfs.NewMem()
		Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
		return rereadCheckFS{FS: image, at: at, done: &atomic.Bool{}, opens: opens}
	}
	// opened opens fs, and returns every series of channel 1.
	opened := func(ctx context.Context, fs xfs.FS) []telem.Series {
		GinkgoHelper()
		db := MustSucceed(open(ctx, fs))
		stop := StartRun(db.Run)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, 1))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		return fr.Get(1).Series
	}

	DescribeTable(
		"Should apply every frame when the first read of one fails its check",
		func(ctx SpecContext, at int64, followed bool) {
			fs, samples := filled(ctx, 6)
			spans := frames(fs)
			// A gap at i is padding between frame i and the frame that starts at the
			// next block.
			gap := func(i int) bool {
				return i >= 0 && i+1 < len(spans) && spans[i+1].start != spans[i].end
			}
			var follows, before, after int
			for i, s := range spans {
				if s.start+at >= s.end {
					continue
				}
				if i+1 < len(spans) && !gap(i) {
					follows++
				}
				if gap(i) {
					before++
				}
				if gap(i - 1) {
					after++
				}
				image := copied(fs, s.start+at, &atomic.Int64{})
				Expect(opened(ctx, image)).To(
					samples,
					"frame at %d",
					s.start,
				)
				Expect(image.done.Load()).To(
					BeTrue(),
					"frame at %d",
					s.start,
				)
			}
			// The damage must reach a frame before padding, a frame after padding, and,
			// when followed holds, a frame that the next frame follows at its end. In a
			// log of commits one at a time, only a mark, which has no entries, is
			// followed at its end, as the log writes a mark each time it is idle.
			if followed {
				Expect(follows).To(BeNumerically(">", 0))
			}
			Expect(before).To(BeNumerically(">", 0))
			Expect(after).To(BeNumerically(">", 0))
		},
		Entry("in the header", int64(1), true),
		Entry("in the entries", int64(log.FrameHeaderSize), false),
	)

	It("Should refuse a bad frame that the next block follows", func(ctx SpecContext) {
		fs, _ := filled(ctx, 6)
		spans := frames(fs)
		bad := -1
		for i, s := range spans[:len(spans)-1] {
			if spans[i+1].start != s.end && s.end-s.start > log.FrameHeaderSize {
				bad = i
				break
			}
		}
		Expect(bad).ToNot(Equal(-1))
		at := spans[bad].start + log.FrameHeaderSize
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, at))
		b[0] ^= 0xFF
		MustSucceed(f.WriteAt(b, at))
		Expect(f.Close()).To(Succeed())
		Expect(open(ctx, fs)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(
				ContainSubstring("holds a valid frame at %d", spans[bad+1].start),
			),
		))
	})

	It("Should open a log whose tail holds a frame header with a size past the end "+
		"of the file", func(ctx SpecContext) {
		fs, samples := filled(ctx, 3)
		spans := frames(fs)
		b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
		tail := spans[len(spans)-1].end
		Expect(tail + log.FrameHeaderSize).To(BeNumerically("<=", len(b)))
		header := make([]byte, log.FrameHeaderSize)
		copy(header, b[spans[0].start:spans[0].start+4])
		binary.LittleEndian.PutUint32(header[8:], log.MaxFrame-log.FrameHeaderSize)
		f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
		MustSucceed(f.WriteAt(header, tail))
		Expect(f.Close()).To(Succeed())
		Expect(MustBeOk(log.FrameSize(header))).To(BeNumerically(">", len(b)))
		Expect(opened(ctx, fs)).To(samples)
	})

	It(
		"Should open a log of many frames with as many opens of it as a log of few",
		func(
			ctx SpecContext,
		) {
			count := func(n int) int64 {
				GinkgoHelper()
				fs, samples := filled(ctx, n)
				Expect(len(frames(fs))).To(BeNumerically(">", n))
				var opens atomic.Int64
				image := copied(fs, -1, &opens)
				db := MustSucceed(open(ctx, image))
				at := opens.Load()
				stop := StartRun(db.Run)
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				Expect(opened(ctx, image)).To(samples)
				return at
			}
			Expect(count(24)).To(Equal(count(4)))
		},
	)
})

// rereadCheckFS counts the opens of log 1, and damages the byte at of log 1 in the
// first read that covers it when at is not negative.
type rereadCheckFS struct {
	xfs.FS
	at    int64
	done  *atomic.Bool
	opens *atomic.Int64
}

func (f rereadCheckFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil || name != "" {
		return sub, err
	}
	f.FS = sub
	return f, nil
}

func (f rereadCheckFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != log.Name(1) {
		return file, err
	}
	f.opens.Add(1)
	return rereadCheckFile{File: file, fs: f}, nil
}

type rereadCheckFile struct {
	xfs.File
	fs rereadCheckFS
}

func (f rereadCheckFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	at := f.fs.at
	if at >= off && at < off+int64(n) && f.fs.done.CompareAndSwap(false, true) {
		p[at-off] ^= 0xFF
	}
	return n, err
}
