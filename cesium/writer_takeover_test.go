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
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer take over on the pointer log", func() {
	type sample struct {
		at   telem.TimeStamp
		size int
	}
	var (
		fs    xfs.FS
		opens *segmentOpens
		db    *cesium.DB
		// faults holds each error that the DB sent to its error handler since the last
		// open, under mu.
		mu               sync.Mutex
		faults           []error
		stop             func()
		idx, fixed, text cesium.ChannelKey
		keys             []cesium.ChannelKey
		written          []sample
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		mu.Lock()
		faults = nil
		mu.Unlock()
		db = MustOpen(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				faults = append(faults, err)
				mu.Unlock()
			}),
		))
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		opens, written = &segmentOpens{}, nil
		fs = segmentOpenFS{FS: xfs.NewMem(), opens: opens}
		open(ctx)
		idx, fixed, text = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, fixed, text}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key: fixed, Index: idx, DataType: telem.Int64T,
			},
			cesium.Channel{
				Key: text, Index: idx, DataType: telem.StringT,
			},
		)).To(Succeed())
	})
	// sent returns the errors that the DB sent to its error handler since the last
	// open.
	sent := func() []error {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(faults)
	}
	// textOf returns the variable sample at at, size bytes long.
	textOf := func(s sample) string {
		prefix := strconv.Itoa(int(s.at)) + ":"
		return prefix + strings.Repeat("x", s.size-len(prefix))
	}
	// session writes three samples a second apart from start in one writer, with
	// variable samples size bytes long, then commits and closes.
	session := func(ctx context.Context, start telem.TimeStamp, size int) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    start,
		}))
		stamps := make([]telem.TimeStamp, 0, 3)
		values := make([]int64, 0, 3)
		texts := make([]string, 0, 3)
		for i := range 3 {
			s := sample{at: start + telem.TimeStamp(i)*telem.SecondTS, size: size}
			stamps, values = append(stamps, s.at), append(values, int64(s.at))
			texts, written = append(texts, textOf(s)), append(written, s)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
			telem.NewSeriesV(texts...),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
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

	It("Should append the sessions of one clock to one segment per key", func(
		ctx SpecContext,
	) {
		for i, start := range []telem.TimeStamp{10, 20, 30} {
			session(ctx, start*telem.SecondTS, 30_000+7*i)
		}
		for _, key := range keys {
			Expect(segments(key)).To(HaveLen(1))
		}
		expectWritten(ctx, 0)
		Expect(sent()).To(BeEmpty())
	})

	It("Should read back the variable samples of each take over across a reopen",
		func(ctx SpecContext) {
			for i, start := range []telem.TimeStamp{10, 20, 30, 40} {
				session(ctx, start*telem.SecondTS, 21_000+4_099*i)
			}
			Expect(segments(text)).To(HaveLen(1))
			stop()
			Expect(db.Close()).To(Succeed())
			open(ctx)
			expectWritten(ctx, 0)
		})

	It("Should drop the samples a damaged tail can reach from every key of its clock, "+
		"seal the segment, and start a new one", func(ctx SpecContext) {
		session(ctx, 10*telem.SecondTS, 100)
		names := segments(fixed)
		Expect(names).To(HaveLen(1))
		dir := MustSucceed(fs.Sub(strconv.Itoa(int(fixed))))
		f := MustSucceed(dir.Open(names[0], os.O_RDWR))
		last := MustSucceed(f.Stat()).Size() - 1
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, last))
		b[0] ^= 0xFF
		MustSucceed(f.WriteAt(b, last))
		Expect(f.Close()).To(Succeed())
		session(ctx, 20*telem.SecondTS, 100)
		// The drop leaves the sealed segment no sample, so its file goes.
		Eventually(func() []string { return segments(fixed) }).
			Should(SatisfyAll(HaveLen(1), Not(ContainElement(names[0]))))
		Expect(segments(idx)).To(HaveLen(1))
		Expect(segments(text)).To(HaveLen(1))
		session1 := (10 * telem.SecondTS).Range(13 * telem.SecondTS)
		first := MustSucceed(db.Read(ctx, session1, keys...))
		for _, key := range keys {
			Expect(first.Get(key).Series).To(BeEmpty())
		}
		expectWritten(ctx, 3)
		var damaged, dropped int
		for _, err := range sent() {
			msg := err.Error()
			Expect(msg).To(ContainSubstring("corrupt"))
			if strings.Contains(msg, "may be damaged") {
				damaged++
			}
			if strings.Contains(msg, "dropped the samples") {
				dropped++
			}
		}
		Expect(damaged).To(Equal(1))
		Expect(dropped).To(Equal(len(keys)))
	})

	It("Should close the segments it took over when a later take over fails", func(
		ctx SpecContext,
	) {
		session(ctx, 10*telem.SecondTS, 100)
		before := opens.open.Load()
		opens.err = xerrors.New("open failed")
		opens.resumes.Store(0)
		opens.failAt.Store(int64(len(keys)))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    20 * telem.SecondTS,
		})).Error().To(MatchError(opens.err))
		Expect(opens.open.Load()).To(Equal(before))
	})

	It("Should take over through a read again when one open of a segment file fails",
		func(ctx SpecContext) {
			session(ctx, 10*telem.SecondTS, 100)
			before := opens.open.Load()
			opens.err = xerrors.New("open failed")
			opens.resumes.Store(0)
			opens.failAt.Store(1)
			opens.failTo.Store(1)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    20 * telem.SecondTS,
			}))
			Expect(w.Close()).To(Succeed())
			Expect(opens.resumes.Load()).To(BeNumerically(">", 1))
			Expect(opens.open.Load()).To(Equal(before))
		})
})

// segmentOpens counts the open segment files of a segmentOpenFS, and the opens of
// existing segment files, each of which from the one numbered failAt on fails with err,
// so a read that reads again fails too. A failTo above 0 ends the failures there.
type segmentOpens struct {
	open, resumes, failAt, failTo atomic.Int64
	err                           error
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
	if flag&os.O_CREATE == 0 {
		n := f.opens.resumes.Add(1)
		failAt, failTo := f.opens.failAt.Load(), f.opens.failTo.Load()
		if failAt > 0 && n >= failAt && (failTo == 0 || n <= failTo) {
			return nil, f.opens.err
		}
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
