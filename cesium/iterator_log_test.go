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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// openFS counts the open files of its tree, and refuses to remove a file or directory
// that holds an open file, as Windows does.
type openFS struct {
	xfs.FS
	dir   string
	count *openCount
}

type openCount struct {
	mu    sync.Mutex
	files map[string]int
	// segments counts the open segment files, and peak is the most at once.
	segments, peak int
}

func newOpenFS(fs xfs.FS) *openFS {
	return &openFS{FS: fs, count: &openCount{files: map[string]int{}}}
}

func (f *openFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	full, c := path.Join(f.dir, name), f.count
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[full]++
	if strings.HasSuffix(full, ".seg") {
		c.segments++
		c.peak = max(c.peak, c.segments)
	}
	return &openFile{File: file, name: full, count: c}, nil
}

func (f *openFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &openFS{FS: sub, dir: path.Join(f.dir, name), count: f.count}, nil
}

func (f *openFS) Remove(name string) error {
	if n := f.openUnder(path.Join(f.dir, name)); n != "" {
		return errors.Newf("remove of %s, which holds the open file %s", name, n)
	}
	return f.FS.Remove(name)
}

// openUnder returns an open file at or under name, or "" when none is open.
func (f *openFS) openUnder(name string) string {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	for n, open := range f.count.files {
		if open > 0 && (n == name || strings.HasPrefix(n, name+"/")) {
			return n
		}
	}
	return ""
}

// resetPeak makes the open segment files now the peak.
func (f *openFS) resetPeak() {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	f.count.peak = f.count.segments
}

func (f *openFS) peak() int {
	f.count.mu.Lock()
	defer f.count.mu.Unlock()
	return f.count.peak
}

type openFile struct {
	xfs.File
	name  string
	count *openCount
}

func (f *openFile) Close() error {
	c := f.count
	c.mu.Lock()
	c.files[f.name]--
	if strings.HasSuffix(f.name, ".seg") {
		c.segments--
	}
	c.mu.Unlock()
	return f.File.Close()
}

// readGateFS counts the opens of each file of its tree, and holds the first ReadAt of a
// file under prefix, once armed, until release closes.
type readGateFS struct {
	xfs.FS
	dir string
	g   *readGate
}

type readGate struct {
	mu               sync.Mutex
	opens            map[string]int
	prefix           string
	armed            bool
	entered, release chan struct{}
}

func newReadGateFS(fs xfs.FS) *readGateFS {
	return &readGateFS{FS: fs, g: &readGate{
		opens:   map[string]int{},
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}}
}

func (f *readGateFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	full := path.Join(f.dir, name)
	f.g.mu.Lock()
	f.g.opens[full]++
	f.g.mu.Unlock()
	return &readGateFile{File: file, name: full, g: f.g}, nil
}

func (f *readGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &readGateFS{FS: sub, dir: path.Join(f.dir, name), g: f.g}, nil
}

// arm makes the next ReadAt of a file under prefix wait for release, and counts opens
// from zero.
func (f *readGateFS) arm(prefix string) {
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	f.g.prefix, f.g.armed = prefix, true
	clear(f.g.opens)
}

// segmentOpensUnder returns the opens of the segment files under prefix since arm.
func (f *readGateFS) segmentOpensUnder(prefix string) int {
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	n := 0
	for name, opens := range f.g.opens {
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".seg") {
			n += opens
		}
	}
	return n
}

type readGateFile struct {
	xfs.File
	name string
	g    *readGate
}

func (f *readGateFile) ReadAt(p []byte, off int64) (int, error) {
	g := f.g
	g.mu.Lock()
	hold := g.armed && strings.HasPrefix(f.name, g.prefix)
	if hold {
		g.armed = false
	}
	g.mu.Unlock()
	if hold {
		close(g.entered)
		<-g.release
	}
	return f.File.ReadAt(p, off)
}

// errRemoveRefused is the error of a remove that refuseFS refuses.
var errRemoveRefused = errors.New("remove refused")

// refuseFS refuses each remove of a file under its prefix, once one is set.
type refuseFS struct {
	xfs.FS
	dir    string
	prefix *atomic.Pointer[string]
}

func newRefuseFS(fs xfs.FS) *refuseFS {
	return &refuseFS{FS: fs, prefix: &atomic.Pointer[string]{}}
}

func (f *refuseFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &refuseFS{FS: sub, dir: path.Join(f.dir, name), prefix: f.prefix}, nil
}

func (f *refuseFS) Remove(name string) error {
	if p := f.prefix.Load(); p != nil && strings.HasPrefix(path.Join(f.dir, name), *p) {
		return errRemoveRefused
	}
	return f.FS.Remove(name)
}

var _ = Describe("Reads on the pointer log", func() {
	// keptRead opens a DB on a refuseFS whose error handler sends to errs, writes two
	// segments to data, and opens a read of data that loads both.
	type keptRead struct {
		db        *cesium.DB
		fs        *refuseFS
		errs      chan error
		idx, data cesium.ChannelKey
		iter      *cesium.Iterator
	}
	openKeptRead := func(ctx SpecContext) keptRead {
		GinkgoHelper()
		r := keptRead{fs: newRefuseFS(xfs.NewMem()), errs: make(chan error, 10)}
		r.db = mustOpenDBOnFS(
			ctx,
			r.fs,
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(func(err error) { r.errs <- err }),
			// A cap of two samples gives each session its own segment.
			cesium.WithFileSizeCap(16*telem.Byte),
		)
		r.idx, r.data = GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{r.idx, r.data}
		Expect(r.db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: r.idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: r.data, Index: r.idx, DataType: telem.Int64T},
		)).To(Succeed())
		for _, start := range []telem.TimeStamp{10, 20} {
			w := MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    r.idx,
				Start:    start * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(start, start+1),
				telem.NewSeriesV[int64](1, 2),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		r.iter = MustSucceed(r.db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{r.data},
		}))
		Expect(r.iter.SeekFirst()).To(BeTrue())
		return r
	}

	It("Should close a read with no error when the unlink of a segment that it kept "+
		"after a range delete fails, and send the failure to the error handler",
		func(ctx SpecContext) {
			r := openKeptRead(ctx)
			Expect(r.db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{r.data},
				telem.TimeStamp(0).Range(15*telem.SecondTS),
			)).To(Succeed())
			prefix := strconv.FormatUint(uint64(r.data), 10) + "/"
			r.fs.prefix.Store(&prefix)
			Expect(r.iter.Close()).To(Succeed())
			Eventually(r.errs).Should(Receive(SatisfyAll(
				MatchError(errRemoveRefused),
				MatchError(ContainSubstring(
					"failed to unlink the file of a dead segment",
				)),
			)))
		})

	It("Should close a read with no error when the unlink of a segment that it kept "+
		"and the removal of its directory fail, send each failure to the error "+
		"handler, and leave the key torn until a Delete removes its directory", func(
		ctx SpecContext,
	) {
		r := openKeptRead(ctx)
		deleteKeys(r.db, r.data)
		prefix := strconv.FormatUint(uint64(r.data), 10)
		r.fs.prefix.Store(&prefix)
		Expect(r.iter.Close()).To(Succeed())
		Eventually(r.errs).Should(Receive(SatisfyAll(
			MatchError(errRemoveRefused),
			MatchError(ContainSubstring("failed to unlink the file of a dead segment")),
		)))
		Eventually(r.errs).Should(Receive(SatisfyAll(
			MatchError(errRemoveRefused),
			beMarked(cesium.ErrRemoveFailed),
			MatchError(ContainSubstring(prefix)),
		)))
		Expect(r.db.CreateChannel(
			ctx,
			cesium.Channel{Key: r.data, Index: r.idx, DataType: telem.Int64T},
		)).To(MatchError(ContainSubstring("its delete has not finished")))
		Eventually(r.db.Keys).Should(ContainElement(HaveField("Key", r.data)))
		r.fs.prefix.Store(nil)
		deleteKeys(r.db, r.data)
		Eventually(func() bool { return MustSucceed(r.fs.Exists(prefix)) }).
			Should(BeFalse())
		Eventually(func(ctx SpecContext) error {
			return r.db.CreateChannel(
				ctx,
				cesium.Channel{Key: r.data, Index: r.idx, DataType: telem.Int64T},
			)
		}).WithContext(ctx).Should(Succeed())
	})

	It("Should give a read of a segment its own open of the file while another read "+
		"of it waits inside a read", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeries([]int64{10, 11, 12}),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		dir := strconv.FormatUint(uint64(data), 10) + "/"
		fs.arm(dir)
		first := make(chan error, 1)
		go func() {
			_, err := db.Read(ctx, telem.TimeRangeMax, data)
			first <- err
		}()
		Eventually(fs.g.entered).Should(BeClosed())
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		Expect(fr.Get(data).Series).To(HaveLen(1))
		close(fs.g.release)
		Eventually(first).Should(Receive(BeNil()))
		Expect(fs.segmentOpensUnder(dir)).To(Equal(2))
	})

	It("Should open each segment file once across reads of its ranges", func(
		ctx SpecContext,
	) {
		rec := NewRecorder(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, rec, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
		}))
		const commits = 10
		for i := range commits {
			s := telem.TimeStamp(i + 1)
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(s),
				telem.NewSeries([]int64{int64(s)}),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close()).To(Succeed())
		rec.Reset()
		for i := range commits {
			s := telem.TimeStamp(i+1) * telem.SecondTS
			fr := MustSucceed(db.Read(ctx, s.Range(s+1), data))
			Expect(fr.Get(data).Series).To(HaveLen(1))
			Expect(fr.Get(data).Series[0].Len()).To(BeEquivalentTo(1))
		}
		opens := map[string]int{}
		for _, e := range rec.Events() {
			if e.Op == OpOpen && strings.HasSuffix(e.Name, ".seg") {
				opens[e.Name]++
			}
		}
		Expect(opens).To(HaveLen(len(keys)))
		for name, n := range opens {
			Expect(n).To(Equal(1), name)
		}
	})

	It("Should hold no more segment files open than its limit across reads of more "+
		"segments", func(ctx SpecContext) {
		fs := newOpenFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		// A database holds at most 1024 segment files open. The index makes one more.
		const limit = 1024
		idx := GenerateChannelKey()
		channels := make([]cesium.Channel, 1, 1+limit)
		channels[0] = cesium.Channel{
			Key: idx, IsIndex: true, DataType: telem.TimestampT,
		}
		keys := make([]cesium.ChannelKey, 1, 1+limit)
		keys[0] = idx
		series := make([]telem.Series, 1, 1+limit)
		series[0] = telem.NewSeriesSecondsTSV(1)
		for range limit {
			k := GenerateChannelKey()
			channels = append(channels, cesium.Channel{
				Key: k, Index: idx, DataType: telem.Int64T,
			})
			keys = append(keys, k)
			series = append(series, telem.NewSeries([]int64{1}))
		}
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		fs.resetPeak()
		for _, k := range keys[1:] {
			fr := MustSucceed(db.Read(ctx, telem.SecondTS.Range(telem.SecondTS+1), k))
			Expect(fr.Get(k).Series).To(HaveLen(1))
		}
		Expect(fs.peak()).To(Equal(limit))
	})

	It("Should close the segment files that reads of a key opened before a Delete "+
		"removes them", func(ctx SpecContext) {
		fs := newOpenFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1),
			telem.NewSeries([]int64{1}),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		fr := MustSucceed(db.Read(ctx, telem.SecondTS.Range(telem.SecondTS+1), data))
		Expect(fr.Get(data).Series).To(HaveLen(1))
		dir := strconv.FormatUint(uint64(data), 10)
		Expect(fs.openUnder(dir)).ToNot(BeEmpty())
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(
			fs.Exists,
		).WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		Expect(fs.openUnder(dir)).To(BeEmpty())
	})

	It("Should keep reading the frozen load of a read across a Delete of its key", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeries([]int64{10, 11}),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
		Expect(iter.SeekFirst()).To(BeTrue())
		deleteKeys(db, data)
		Expect(iter.SeekGE(10 * telem.SecondTS)).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).To(HaveLen(1))
		Expect(iter.Value().Get(data).Series[0]).To(MatchSeriesDataV[int64](10, 11))
		Expect(iter.Error()).To(Succeed())
	})

	It("Should seek the first and the last range in bounds that SetBounds sets after "+
		"the open", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		for _, s := range []telem.TimeStamp{10, 20, 30} {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    s * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(s, s+1),
				telem.NewSeries([]int64{int64(s), int64(s) + 1}),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		iter.SetBounds((20 * telem.SecondTS).Range(22 * telem.SecondTS))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).
			To(ConsistOf(MatchSeriesDataV[int64](20, 21)))
		Expect(iter.SeekLast()).To(BeTrue())
		Expect(iter.Prev(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).
			To(ConsistOf(MatchSeriesDataV[int64](20, 21)))
	})

	It("Should read back across both ranges after a step past either end", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		for _, s := range []telem.TimeStamp{10, 20} {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    s * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(s, s+1),
				telem.NewSeries([]int64{int64(s), int64(s) + 1}),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        (5 * telem.SecondTS).Range(40 * telem.SecondTS),
			Channels:      []cesium.ChannelKey{data},
			AutoChunkSize: 2,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Next(cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Prev(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).
			To(ConsistOf(MatchSeriesDataV[int64](20, 21)))
		Expect(iter.Prev(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).
			To(ConsistOf(MatchSeriesDataV[int64](10, 11)))
		Expect(iter.Prev(cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).
			To(ConsistOf(MatchSeriesDataV[int64](10, 11)))
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).
			To(ConsistOf(MatchSeriesDataV[int64](20, 21)))
	})

	It("Should give the next read of an iterator open at a Delete its data, and "+
		"refuse a create of the key until the iterator closes", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		dataCh := cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			dataCh,
		)).To(Succeed())
		write := func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    seconds[0] * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		write(10, 11)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		deleteKeys(db, data)
		Expect(iter.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Series).To(HaveLen(1))
		Expect(iter.Value().Get(data).Series[0]).To(MatchSeriesDataV[int64](10, 11))
		Expect(db.CreateChannel(ctx, dataCh)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("its delete has not finished")),
		))
		Expect(iter.Next(cesium.AutoSpan)).To(BeFalse())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
		Eventually(db.CreateChannel).
			WithArguments(ctx, dataCh).
			WithTimeout(10 * time.Second).
			Should(Succeed())
		write(20, 21)
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Series
		Expect(series).To(HaveLen(1))
		Expect(series[0]).To(MatchSeriesDataV[int64](20, 21))
	})

	It("Should read the strings of a key that a Delete took and a create made again "+
		"over the same time range", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		channels := []cesium.Channel{
			{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			{Key: data, Index: idx, DataType: telem.StringT},
		}
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		write := func(values ...string) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV(values...),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		read := func() telem.Series {
			GinkgoHelper()
			fr := MustSucceed(
				db.Read(ctx, (11 * telem.SecondTS).Range(telem.TimeStampMax), data),
			)
			series := fr.Get(data).Series
			Expect(series).To(HaveLen(1))
			return series[0]
		}
		write("alpha", "be", "gamma")
		Expect(read()).To(MatchSeriesDataV("be", "gamma"))
		Expect(db.Delete(keys)).To(Succeed())
		// A create fails until the removal of each directory ends.
		Eventually(db.CreateChannel).
			WithArguments(ctx, channels[0], channels[1]).
			WithTimeout(10 * time.Second).
			Should(Succeed())
		write("a much longer first string", "b", "a much longer third string")
		Expect(read()).To(MatchSeriesDataV("b", "a much longer third string"))
	})

	It("Should read the strings of a key with iterators at once while a writer "+
		"commits to it", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.StringT},
		)).To(Succeed())
		value := func(s telem.TimeStamp) string {
			n := int(s / telem.SecondTS)
			return strings.Repeat("x", n%7) + strconv.Itoa(n)
		}
		const commits = 1000
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
		}))
		var (
			done    = make(chan struct{})
			readers sync.WaitGroup
		)
		for r := range 8 {
			readers.Go(func() {
				defer GinkgoRecover()
				for n := 0; ; n++ {
					from := 1 + (r+n)%50
					fr := MustSucceed(db.Read(
						ctx,
						(telem.TimeStamp(from) * telem.SecondTS).Range(
							telem.TimeStampMax,
						),
						data,
					))
					k := from
					for _, series := range fr.Get(data).Series {
						for j := range int(series.Len()) {
							s := telem.TimeStamp(k) * telem.SecondTS
							Expect(string(series.At(j))).To(Equal(value(s)))
							k++
						}
					}
					select {
					case <-done:
						return
					default:
					}
				}
			})
		}
		for i := range commits {
			s := telem.TimeStamp(i+1) * telem.SecondTS
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(s),
				telem.NewSeriesV(value(s)),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close()).To(Succeed())
		close(done)
		readers.Wait()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		Expect(fr.Get(data).Series[0].Len()).To(Equal(int64(commits)))
	})

	It(
		"Should open and close a read of one key on its clock with few allocations",
		func(
			ctx SpecContext,
		) {
			if raceEnabled {
				Skip("the race detector adds allocations of its own")
			}
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
			cfg := cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data},
				Bounds:   (11 * telem.SecondTS).SpanRange(telem.Second),
			}
			var (
				found         bool
				openErr, cErr error
			)
			allocs := testing.AllocsPerRun(100, func() {
				var i *cesium.Iterator
				if i, openErr = db.OpenIterator(cfg); openErr == nil {
					found = i.SeekFirst()
					cErr = i.Close()
				}
			})
			Expect(openErr).ToNot(HaveOccurred())
			Expect(cErr).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			// The engine pools the clock with its view, index, and data source. The
			// seek looks up both ends of the bounds in the index, which allocates 7.
			Expect(allocs).To(BeNumerically("<=", 14))
		},
	)
	It("Should open a read of one key on each of many clocks with few allocations "+
		"for each clock", func(ctx SpecContext) {
		if raceEnabled {
			Skip("the race detector adds allocations of its own")
		}
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		keys := make([]cesium.ChannelKey, 20)
		for i := range keys {
			keys[i] = GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: keys[i], IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys[i : i+1],
				Clock:    keys[i],
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(
				ctx,
				telem.UnaryFrame(keys[i], telem.NewSeriesSecondsTSV(10, 11)),
				nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		cfg := cesium.IteratorConfig{Channels: keys, Bounds: telem.TimeRangeMax}
		var (
			found         bool
			openErr, cErr error
		)
		allocs := testing.AllocsPerRun(20, func() {
			var i *cesium.Iterator
			if i, openErr = db.OpenIterator(cfg); openErr == nil {
				found = i.SeekFirst()
				cErr = i.Close()
			}
		})
		Expect(openErr).ToNot(HaveOccurred())
		Expect(cErr).ToNot(HaveOccurred())
		Expect(found).To(BeTrue())
		// The view of each clock fits in its own arrays, so each clock costs the same.
		Expect(allocs).To(BeNumerically("<=", 42))
	})

	It("Should read through iterators that reuse the clocks of a read that closed "+
		"twice, and keep the data of the closed read", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, other := GenerateChannelKey(), GenerateChannelKey()
		a, b := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: a, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: b, Index: other, DataType: telem.Int64T},
		)).To(Succeed())
		write := func(clock, key cesium.ChannelKey, values ...int64) {
			GinkgoHelper()
			keys := []cesium.ChannelKey{clock, key}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV(values...),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		write(idx, a, 1, 2)
		write(other, b, 3, 4)
		seekFirst := func(key cesium.ChannelKey) *cesium.Iterator {
			GinkgoHelper()
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{key},
				Bounds:   telem.TimeRangeMax,
			}))
			Expect(i.SeekFirst()).To(BeTrue())
			Expect(i.Next(cesium.AutoSpan)).To(BeTrue())
			return i
		}
		closed := seekFirst(a)
		kept := closed.Value().Get(a).Series[0]
		Expect(closed.Close()).To(Succeed())
		Expect(closed.Close()).To(Succeed())
		x, y := seekFirst(b), seekFirst(a)
		Expect(x.Value().Get(b).Series[0]).To(MatchSeriesDataV[int64](3, 4))
		Expect(y.Value().Get(a).Series[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(x.SeekFirst()).To(BeTrue())
		Expect(x.Next(cesium.AutoSpan)).To(BeTrue())
		Expect(x.Value().Get(b).Series[0]).To(MatchSeriesDataV[int64](3, 4))
		Expect(x.Close()).To(Succeed())
		Expect(y.Close()).To(Succeed())
		Expect(kept).To(MatchSeriesDataV[int64](1, 2))
	})

	It("Should read each key on its own clock in a read on more clocks than its open "+
		"scans", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		clocks, data := make([]cesium.ChannelKey, 10), make([]cesium.ChannelKey, 10)
		for i := range clocks {
			clocks[i], data[i] = GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{clocks[i], data[i]}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: keys[0], IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: keys[1], Index: keys[0], DataType: telem.Int64T},
			)).To(Succeed())
			start := telem.TimeStamp(10 + 2*i)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    keys[0],
				Start:    start * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(start, start+1),
				telem.NewSeriesV(int64(i), int64(100+i)),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		// The stamps of the clocks after the first five lie past the end of the bounds.
		fr := MustSucceed(db.Read(
			ctx,
			(10 * telem.SecondTS).Range(20*telem.SecondTS),
			slices.Concat(clocks, data)...,
		))
		for i := range clocks {
			if i >= 5 {
				Expect(fr.Get(data[i]).Series).To(BeEmpty())
				continue
			}
			Expect(fr.Get(data[i]).Series).To(HaveLen(1))
			Expect(fr.Get(data[i]).Series[0]).
				To(MatchSeriesDataV(int64(i), int64(100+i)))
			Expect(fr.Get(data[i]).Series[0].Clock).To(Equal(clocks[i]))
		}
	})

	It("Should read a key after an open of a read on its clock fails", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		Expect(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data, GenerateChannelKey()},
			Bounds:   telem.TimeRangeMax,
		})).Error().To(MatchError(cesium.ErrChannelNotFound))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		Expect(fr.Get(data).Series).To(HaveLen(1))
		Expect(fr.Get(data).Series[0]).To(MatchSeriesDataV[int64](1, 2))
	})

	It("Should allocate no range reader at a seek and a step of an open read", func(
		ctx SpecContext,
	) {
		if raceEnabled {
			Skip("the race detector adds allocations of its own")
		}
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		for _, start := range []telem.TimeStamp{10 * telem.SecondTS, 20 * telem.SecondTS} {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    start,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(start, start+telem.SecondTS, start+2*telem.SecondTS),
				telem.NewSeriesV[int64](1, 2, 3),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
		}
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data},
			Bounds:   telem.TimeRangeMax,
		}))
		Expect(i.SeekFirst()).To(BeTrue())
		// A step allocates its frame, its series data, its index lookups, and the ends
		// of its chunks.
		allocs := testing.AllocsPerRun(100, func() {
			i.SeekGE(20 * telem.SecondTS)
			i.Next(3 * telem.Second)
		})
		series := i.Value().Get(data).Series
		Expect(series).To(HaveLen(1))
		Expect(series[0].Len()).To(Equal(int64(3)))
		Expect(allocs).To(BeNumerically("<=", 10))
		Expect(i.Close()).To(Succeed())
	})
})
