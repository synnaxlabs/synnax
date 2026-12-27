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
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer takeover on the pointer log", func() {
	type sample struct {
		at   telem.TimeStamp
		size int
	}
	const week = 7 * telem.DayTS
	var (
		fs               xfs.FS
		opens            *segmentOpens
		db               *cesium.DB
		stop             func()
		errs             *errorLog
		idx, fixed, text cesium.ChannelKey
		keys             []cesium.ChannelKey
		written          []sample
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, opens, db, stop = nil, nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	// openOnly opens db on fs and does not run it.
	openOnly := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogFileSize(minLogFileSize),
			errs.handler(),
		))
	}
	open := func(ctx context.Context) {
		GinkgoHelper()
		openOnly(ctx)
		stop = StartRun(db.Run)
	}
	closeDB := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	reopen := func(ctx context.Context) {
		GinkgoHelper()
		closeDB(ctx)
		open(ctx)
	}
	BeforeEach(func(ctx SpecContext) {
		opens, written, errs = &segmentOpens{}, nil, &errorLog{}
		fs = segmentOpenFS{FS: xfs.NewMem(), opens: opens}
		open(ctx)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		idx, fixed, text = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, fixed, text}
	})
	// textOf returns the variable sample at at, size bytes long.
	textOf := func(s sample) string {
		prefix := strconv.Itoa(int(s.at)) + ":"
		return prefix + strings.Repeat("x", s.size-len(prefix))
	}
	openWriter := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    start,
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: fixed, Index: idx, DataType: telem.Int64T},
				testutil.Channel{Key: text, Index: idx, DataType: telem.StringT},
			),
		}))
	}
	// write writes a sample of each key at each of stamps, with variable samples size
	// bytes long, and commits.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		size int,
		stamps ...telem.TimeStamp,
	) {
		GinkgoHelper()
		values := make([]int64, 0, len(stamps))
		texts := make([]string, 0, len(stamps))
		for _, at := range stamps {
			s := sample{at: at, size: size}
			values, texts = append(values, int64(at)), append(texts, textOf(s))
			written = append(written, s)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
			telem.NewSeriesV(texts...),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	// session writes three samples a second apart from start in one writer, then
	// closes.
	session := func(ctx context.Context, start telem.TimeStamp, size int) {
		GinkgoHelper()
		w := openWriter(ctx, start)
		write(ctx, w, size, start, start+telem.SecondTS, start+2*telem.SecondTS)
		Expect(w.Close(ctx)).To(Succeed())
	}
	segments := func(key cesium.ChannelKey) []string {
		GinkgoHelper()
		var names []string
		for _, info := range MustSucceed(fs.List(strconv.Itoa(int(key)))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				names = append(names, info.Name())
			}
		}
		return names
	}
	expectSegments := func(n int) {
		GinkgoHelper()
		for _, key := range keys {
			Expect(segments(key)).To(HaveLen(n), "channel %d", key)
		}
	}
	// expectWritten reads each written sample from index from on alone.
	expectWritten := func(ctx context.Context, from int) {
		GinkgoHelper()
		for _, s := range written[from:] {
			fr := MustSucceed(db.Read(ctx, s.at.Range(s.at+1), fixed, text))
			Expect(fr.Get(fixed).Series).To(HaveLen(1))
			Expect(fr.Get(fixed).Series[0]).To(MatchSeriesDataV(int64(s.at)))
			Expect(fr.Get(text).Series).To(HaveLen(1))
			Expect(fr.Get(text).Series[0]).To(MatchSeriesDataV(textOf(s)))
		}
	}

	// expectStamps expects the clock to hold the stamp of each written sample, in the
	// order of the writes, and no other.
	expectStamps := func(ctx context.Context) {
		GinkgoHelper()
		var stamps []telem.TimeStamp
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).
			Get(idx).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		want := make([]telem.TimeStamp, len(written))
		for i, s := range written {
			want[i] = s.at
		}
		Expect(stamps).To(Equal(want))
	}

	It("Should start a new segment for a session whose first stamp is before the last "+
		"stamp of the open segment, and read both in time order", func(
		ctx SpecContext,
	) {
		session(ctx, 20*telem.SecondTS, 32)
		session(ctx, 10*telem.SecondTS, 32)
		expectSegments(2)
		session(ctx, 30*telem.SecondTS, 32)
		expectSegments(2)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, fixed))
		values := make([]int64, 0, fr.Get(fixed).Len())
		for _, s := range fr.Get(fixed).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		want := make([]int64, 0, 9)
		for _, start := range []telem.TimeStamp{10, 20, 30} {
			for i := range telem.TimeStamp(3) {
				want = append(want, int64((start+i)*telem.SecondTS))
			}
		}
		Expect(values).To(Equal(want))
		expectWritten(ctx, 0)
	})

	It("Should append the sessions of one clock to one segment per key", func(
		ctx SpecContext,
	) {
		for i, start := range []telem.TimeStamp{10, 20, 30} {
			session(ctx, start*telem.SecondTS, 30_000+7*i)
		}
		expectSegments(1)
		expectWritten(ctx, 0)
		Expect(errs.sent()).To(BeEmpty())
	})

	It("Should read back the variable samples of each takeover across a reopen", func(
		ctx SpecContext,
	) {
		for i, start := range []telem.TimeStamp{10, 20, 30, 40} {
			session(ctx, start*telem.SecondTS, 21_000+4_099*i)
		}
		Expect(segments(text)).To(HaveLen(1))
		reopen(ctx)
		expectWritten(ctx, 0)
	})

	// Each variable sample is a 4 byte length and then its bytes.
	const (
		short     = 100
		twoBlocks = 2*segment.BlockSize + 17 - (4 + short) - 4
	)
	DescribeTable(
		"Should seal a segment whose tail fails its check, report the error, "+
			"and start a new segment",
		func(
			ctx SpecContext,
			reopened bool,
			sizes []int,
			key *cesium.ChannelKey,
			flip int64,
			cause string,
		) {
			w := openWriter(ctx, 10*telem.SecondTS)
			for i, size := range sizes {
				write(ctx, w, size, telem.TimeStamp(10+i)*telem.SecondTS)
			}
			Expect(w.Close(ctx)).To(Succeed())
			names := segments(*key)
			Expect(names).To(HaveLen(1))
			dir := MustSucceed(fs.Sub(strconv.Itoa(int(*key))))
			f := MustSucceed(dir.Open(names[0], os.O_RDWR))
			b := make([]byte, 1)
			MustSucceed(f.ReadAt(b, flip))
			b[0] ^= 0xFF
			MustSucceed(f.WriteAt(b, flip))
			Expect(f.Close()).To(Succeed())
			if reopened {
				reopen(ctx)
			}
			session(ctx, 20*telem.SecondTS, short)
			for _, k := range keys {
				if k != *key {
					Expect(segments(k)).To(HaveLen(1))
				}
			}
			Expect(segments(*key)).To(SatisfyAll(
				HaveLen(2),
				ContainElement(names[0]),
			))
			id := MustSucceed(
				strconv.ParseUint(strings.TrimSuffix(names[0], ".seg"), 16, 64),
			)
			Expect(errs.sent()).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(HavePrefix(fmt.Sprintf(
					"sealed segment %d of channel %d, whose tail fails its check: %s",
					id,
					*key,
					cause,
				))),
			)))
			expectWritten(ctx, len(sizes))
		},
		Entry(
			"with no reopen",
			false,
			[]int{short, short, short},
			&fixed,
			int64(23),
			"block at stream offset 0 failed its check, kept records may be wrong: "+
				"corrupt",
		),
		// A clean stop logs no Restart, so the open leaves the tail to the takeover.
		Entry(
			"after a clean reopen",
			true,
			[]int{short, short, short},
			&fixed,
			int64(1),
			"block at stream offset 0 failed its check, kept records may be wrong: "+
				"corrupt",
		),
		// Sample 1 starts in block 0 and spans block 1, so block 1 has no sample start,
		// and the stream ends 17 bytes into block 2. The check of the tail reads the
		// tail and block 1. The resume walks back from block 1 to block 0, the last
		// block with a sample start. The flip is in first_pos of the trailer of block
		// 0, which follows its data, so only the checksum of the trailer finds it.
		Entry(
			"with a damaged trailer in the block that the resume walks back to",
			false,
			[]int{short, twoBlocks},
			&text,
			int64(segment.BlockSize),
			"read of the trailer of segment block 0: ",
		),
	)

	It("Should seal a segment whose tail it cannot read, report the read error as no "+
		"failed check, and start a new segment", func(ctx SpecContext) {
		session(ctx, 10*telem.SecondTS, 100)
		opens.err = xerrors.New("read failed")
		opens.failReads.Store(true)
		session(ctx, 20*telem.SecondTS, 100)
		opens.failReads.Store(false)
		expectSegments(2)
		Expect(errs.sent()).To(HaveLen(3))
		Expect(errs.sent()).To(ContainElement(SatisfyAll(
			MatchError(opens.err),
			Not(beMarked(place.ErrCorrupt)),
			MatchError(ContainSubstring(fmt.Sprintf(
				"of channel %d, whose tail cannot be read",
				fixed,
			))),
		)))
		expectWritten(ctx, 0)
	})

	It("Should seal a segment whose file it cannot open, report the error, and start "+
		"a new segment that the next writer takes over", func(ctx SpecContext) {
		session(ctx, 10*telem.SecondTS, 100)
		before := opens.open.Load()
		opens.err = xerrors.New("open failed")
		opens.resumes.Store(0)
		// The second key of the writer, fixed, resumes second.
		opens.failAt.Store(2)
		session(ctx, 20*telem.SecondTS, 100)
		Expect(errs.sent()).To(ConsistOf(SatisfyAll(
			MatchError(opens.err),
			MatchError(ContainSubstring(fmt.Sprintf(
				"of channel %d, whose file cannot be opened",
				fixed,
			))),
		)))
		Expect(segments(fixed)).To(HaveLen(2))
		Expect(segments(idx)).To(HaveLen(1))
		Expect(segments(text)).To(HaveLen(1))
		Expect(opens.open.Load()).To(Equal(before))
		opens.failAt.Store(0)
		session(ctx, 30*telem.SecondTS, 100)
		Expect(segments(fixed)).To(HaveLen(2))
		Expect(errs.sent()).To(HaveLen(1))
		expectWritten(ctx, 0)
	})

	It("Should log no segment whose file it cannot create, so the next writer neither "+
		"takes it over nor reports it", func(ctx SpecContext) {
		opens.err = xerrors.New("create failed")
		opens.failCreate.Store(true)
		w := openWriter(ctx, 10*telem.SecondTS)
		Expect(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[int64](10),
			telem.NewSeriesV("a"),
		}), nil)).Error().To(MatchError(opens.err))
		Expect(w.Close(ctx)).To(MatchError(opens.err))
		opens.failCreate.Store(false)
		reopen(ctx)
		session(ctx, 20*telem.SecondTS, 100)
		Expect(errs.sent()).To(BeEmpty())
		expectSegments(1)
		expectWritten(ctx, 0)
	})

	It("Should roll a segment at the commit that reaches 7 days from its first stamp",
		func(ctx SpecContext) {
			start := 10 * telem.SecondTS
			w := openWriter(ctx, start)
			counts := make([]int, 0, 4)
			for _, at := range []telem.TimeStamp{
				start,
				start + week - 1,
				start + week,
				start + week + telem.SecondTS,
			} {
				write(ctx, w, 100, at)
				counts = append(counts, len(segments(fixed)))
			}
			Expect(w.Close(ctx)).To(Succeed())
			Expect(counts).To(Equal([]int{1, 1, 1, 2}))
			expectWritten(ctx, 0)
		})

	It("Should roll a segment at the commit that gives it 4,096 pointers", func(
		ctx SpecContext,
	) {
		w := openWriter(ctx, 10*telem.SecondTS)
		counts := make([]int, 0, 3)
		for i := range 4097 {
			write(ctx, w, 16, telem.TimeStamp(10+i)*telem.SecondTS)
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			if i >= 4094 {
				counts = append(counts, len(segments(fixed)))
			}
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(counts).To(Equal([]int{1, 1, 2}))
		expectWritten(ctx, 4094)
	})

	It("Should seal at the open a segment whose first stamp is 7 days before the "+
		"start, and leave its file as it was", func(ctx SpecContext) {
		session(ctx, 10*telem.SecondTS, 100)
		dir := MustSucceed(fs.Sub(strconv.Itoa(int(fixed))))
		name := segments(fixed)[0]
		size := MustSucceed(dir.Stat(name)).Size()
		session(ctx, 10*telem.SecondTS+week, 100)
		expectSegments(2)
		Expect(MustSucceed(dir.Stat(name)).Size()).To(Equal(size))
		expectWritten(ctx, 0)
		expectStamps(ctx)
	})

	It("Should resume a segment with no commit from its start", func(ctx SpecContext) {
		w := openWriter(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries([]telem.TimeStamp{10 * telem.SecondTS}),
			telem.NewSeriesV[int64](1),
			telem.NewSeriesV("x"),
		}), nil))
		Expect(w.Close(ctx)).To(Succeed())
		expectSegments(1)
		names := make([][]string, len(keys))
		for i, key := range keys {
			names[i] = segments(key)
		}
		session(ctx, 20*telem.SecondTS, 100)
		for i, key := range keys {
			Expect(segments(key)).To(Equal(names[i]), "channel %d", key)
		}
		Expect(errs.sent()).To(BeEmpty())
		expectWritten(ctx, 0)
		expectStamps(ctx)
	})

	It("Should open a writer at once during the orphan pass, and hold its first write "+
		"to a taken-over segment until the pass cuts the file", func(ctx SpecContext) {
		session(ctx, 10*telem.SecondTS, 32)
		gate := rootListGateFS{
			FS:      fs,
			armed:   &atomic.Bool{},
			held:    make(chan struct{}),
			once:    &sync.Once{},
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(gate.release) })
		DeferCleanup(release)
		closeDB(ctx)
		fs = gate
		openOnly(ctx)
		gate.armed.Store(true)
		stop = StartRun(db.Run)
		Eventually(gate.held).WithTimeout(10 * time.Second).Should(BeClosed())
		start := 20 * telem.SecondTS
		opened := make(chan *cesium.Writer, 1)
		go func() {
			defer GinkgoRecover()
			opened <- openWriter(ctx, start)
		}()
		var w *cesium.Writer
		Eventually(opened).WithTimeout(10 * time.Second).Should(Receive(&w))
		closed := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			write(ctx, w, 32, start, start+telem.SecondTS, start+2*telem.SecondTS)
			closed <- w.Close(ctx)
		}()
		Consistently(closed).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(closed).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
		expectSegments(1)
		expectWritten(ctx, 0)
		size := func() int64 {
			GinkgoHelper()
			dir := strconv.Itoa(int(fixed))
			return MustSucceed(fs.Stat(dir + "/" + segments(fixed)[0])).Size()
		}
		before := size()
		reopen(ctx)
		Expect(size()).To(Equal(before))
		expectWritten(ctx, 0)
		Expect(errs.sent()).To(BeEmpty())
	})

	It("Should break the writer when the context ends while its first write waits for "+
		"the orphan pass", func(ctx SpecContext) {
		session(ctx, 10*telem.SecondTS, 32)
		gate := rootListGateFS{
			FS:      fs,
			armed:   &atomic.Bool{},
			held:    make(chan struct{}),
			once:    &sync.Once{},
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(gate.release) })
		DeferCleanup(release)
		closeDB(ctx)
		fs = gate
		openOnly(ctx)
		gate.armed.Store(true)
		stop = StartRun(db.Run)
		Eventually(gate.held).WithTimeout(10 * time.Second).Should(BeClosed())
		start := 20 * telem.SecondTS
		w := openWriter(ctx, start)
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		Expect(w.Write(short, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(start),
			telem.NewSeriesV[int64](1),
			telem.NewSeriesV("a"),
		}), nil)).Error().To(MatchError(context.DeadlineExceeded))
		release()
		Expect(w.Close(ctx)).To(MatchError(context.DeadlineExceeded))
	})
})

// segmentOpens counts the open segment files of a segmentOpenFS, and the opens of
// existing segment files, the open numbered failAt of which fails with err.
type segmentOpens struct {
	open, resumes, failAt atomic.Int64
	// failCreate makes every create of a segment file fail with err, and failReads
	// every read of a segment file.
	failCreate, failReads atomic.Bool
	err                   error
}

type segmentOpenFS struct {
	xfs.FS
	opens *segmentOpens
}

func (f segmentOpenFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return segmentOpenFS{FS: sub, opens: f.opens}, nil
}

func (f segmentOpenFS) Open(name string, flag int) (xfs.File, error) {
	if !strings.HasSuffix(name, ".seg") {
		return f.FS.Open(name, flag)
	}
	if flag&os.O_CREATE != 0 && f.opens.failCreate.Load() {
		return nil, f.opens.err
	}
	if flag&os.O_CREATE == 0 && f.opens.resumes.Add(1) == f.opens.failAt.Load() {
		return nil, f.opens.err
	}
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	f.opens.open.Add(1)
	return segmentOpenFile{File: file, opens: f.opens}, nil
}

type segmentOpenFile struct {
	xfs.File
	opens *segmentOpens
}

func (f segmentOpenFile) Close() error {
	f.opens.open.Add(-1)
	return f.File.Close()
}

func (f segmentOpenFile) ReadAt(p []byte, off int64) (int, error) {
	if f.opens.failReads.Load() {
		return 0, f.opens.err
	}
	return f.File.ReadAt(p, off)
}
