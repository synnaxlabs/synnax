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
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const (
	takeoverClock cesium.ChannelKey = iota + 11
	takeoverData
	takeoverText
)

var (
	takeoverKeys  = []cesium.ChannelKey{takeoverClock, takeoverData, takeoverText}
	takeoverTypes = testutil.Types(
		testutil.Channel{Key: takeoverClock, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{
			Key:      takeoverData,
			Index:    takeoverClock,
			DataType: telem.Uint8T,
		},
		testutil.Channel{
			Key:      takeoverText,
			Index:    takeoverClock,
			DataType: telem.StringT,
		},
	)
)

// takeoverEngine adapts Cesium on the pointer log to the crash harness, with each
// record in its own writer session on one clock, so each session takes over the open
// segments of the one before. A session writes the payload at the second of its ID, one
// stamp per byte, with the payload on a fixed channel and a string per byte on a
// variable one. It then writes a frame that it does not commit. Each third session
// reopens the DB first.
type takeoverEngine struct {
	fs   xfs.FS
	opts []func() cesium.Option
	db   *cesium.DB
	stop func() error
	ack  crash.Ack
}

// newTakeoverEngine opens the engine on fs, with each commit read as ack and opts added
// to each open of the DB.
func newTakeoverEngine(
	ctx context.Context,
	fs xfs.FS,
	ack crash.Ack,
	opts ...func() cesium.Option,
) (*takeoverEngine, error) {
	opts = append([]func() cesium.Option{smallLog}, opts...)
	e := &takeoverEngine{fs: fs, opts: opts, ack: ack}
	if err := e.open(ctx); err != nil {
		return nil, err
	}
	return e, nil
}

// smallLog sets the smallest log file, which each takeover engine opens on. It keeps
// the scan of the log at each crash recovery short, and the memory of each check small.
func smallLog() cesium.Option { return cesium.WithLogFileSize(minLogFileSize) }

func openTakeoverEngine(
	ack crash.Ack,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		e, err := newTakeoverEngine(ctx, fs, ack)
		if err != nil {
			return nil, err
		}
		return e, nil
	}
}

func (e *takeoverEngine) open(ctx context.Context) error {
	options := make([]cesium.Option, 0, 5+len(e.opts))
	options = append(
		options,
		cesium.WithFS(e.fs), heldIdentity(e.fs),
		cesium.WithInstrumentation(PanicLogger()),
		cesium.WithPointerLog(),
		cesium.WithRandom(rand.NewPCG(1, 2)),
		smallLog(),
	)
	for _, opt := range e.opts {
		options = append(options, opt())
	}
	db, err := cesium.Open(ctx, "", options...)
	if err != nil {
		return err
	}
	e.db, e.stop = db, GoRun(ctx, db.Run)
	return nil
}

// reopen closes the DB and opens it again on the same file system.
func (e *takeoverEngine) reopen(ctx context.Context) error {
	if err := e.Close(ctx); err != nil {
		return err
	}
	return e.open(ctx)
}

func (e *takeoverEngine) Commit(
	ctx context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	if r.ID%3 == 0 {
		if err := e.reopen(ctx); err != nil {
			return 0, err
		}
	}
	if e.db == nil {
		return 0, cesium.ErrDBClosed
	}
	if err := session(ctx, e.db, r); err != nil {
		return 0, err
	}
	return e.ack, nil
}

// session writes and commits r in one writer, then writes the payload in reverse after
// it, with no commit, and closes the writer.
func session(ctx context.Context, db *cesium.DB, r crash.Record) error {
	start := telem.TimeStamp(r.ID) * telem.SecondTS
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Start:    start,
		Channels: takeoverKeys,
		Clock:    takeoverClock,
		Types:    takeoverTypes,
	})
	if err != nil {
		return err
	}
	if _, _, err = w.Write(ctx, takeoverFrame(start, r.Payload), nil); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	if err == nil {
		after := start + telem.TimeStamp(len(r.Payload))
		_, _, err = w.Write(ctx, takeoverFrame(after, reversed(r.Payload)), nil)
	}
	return errors.Join(err, w.Close(ctx))
}

// takeoverFrame holds payload on the three channels, at stamps one nanosecond apart
// from start.
func takeoverFrame(start telem.TimeStamp, payload []byte) cesium.Frame {
	stamps := make([]telem.TimeStamp, len(payload))
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)
	}
	return telem.MultiFrame(takeoverKeys, []telem.Series{
		telem.NewSeries(stamps),
		telem.NewSeries(slices.Clone(payload)),
		telem.NewSeries(texts(payload)),
	})
}

// texts returns a string of 1 to 32 bytes for each byte of payload, so the samples of a
// workload cross segment blocks.
func texts(payload []byte) []string {
	out := make([]string, len(payload))
	for i, b := range payload {
		out[i] = strings.Repeat(string(rune('a'+b%26)), 1+int(b%32))
	}
	return out
}

// Recovered reads each record's second of the three channels. A record whose channels
// do not agree comes back with no payload, so the harness sees a wrong payload.
func (e *takeoverEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	fr, err := e.db.Read(ctx, telem.TimeRangeMax, takeoverClock)
	if err != nil {
		return nil, err
	}
	var records []crash.Record
	for _, s := range fr.Get(takeoverClock).Series {
		for _, stamp := range s.Unmarshal[telem.TimeStamp]() {
			id := uint64(stamp / telem.SecondTS)
			if n := len(records); n == 0 || records[n-1].ID != id {
				records = append(records, crash.Record{ID: id})
			}
		}
	}
	for i := range records {
		if records[i].Payload, err = e.payload(ctx, records[i].ID); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// payload returns the data of record id, or nil when its three channels do not agree.
func (e *takeoverEngine) payload(ctx context.Context, id uint64) ([]byte, error) {
	start := telem.TimeStamp(id) * telem.SecondTS
	fr, err := e.db.Read(ctx, start.Range(start+telem.SecondTS), takeoverKeys...)
	if err != nil {
		return nil, err
	}
	stamps, data, text := columns(fr)
	if !slices.Equal(stamps, stampsOf(crash.Record{ID: id, Payload: data})) ||
		!slices.Equal(text, texts(data)) {
		return nil, nil
	}
	return data, nil
}

func (e *takeoverEngine) Close(ctx context.Context) error {
	if e.db == nil {
		return nil
	}
	err := errors.Combine(e.stop(), e.db.Close(ctx))
	e.db = nil
	return err
}

// takeoverRecord returns record id with a payload of 1 to 1,400 bytes.
func takeoverRecord(id uint64) crash.Record {
	rng := rand.New(rand.NewPCG(7, id))
	p := make([]byte, 1+rng.IntN(1400))
	for i := range p {
		p[i] = byte(rng.Uint32())
	}
	return crash.Record{ID: id, Payload: p}
}

// segments returns the names of the segment files of key in fs.
func segments(fs xfs.FS, key cesium.ChannelKey) []string {
	GinkgoHelper()
	dir := strconv.FormatUint(uint64(key), 10)
	var names []string
	for _, info := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(info.Name(), ".seg") {
			names = append(names, path.Join(dir, info.Name()))
		}
	}
	return names
}

// logHoldFS holds each Sync of a log file while armed holds, until release closes. It
// sends on entered when a Sync starts to wait.
type logHoldFS struct {
	xfs.FS
	armed   *atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (f logHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return logHoldFile{File: file, fs: f}, nil
}

func (f logHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

type logHoldFile struct {
	xfs.File
	fs logHoldFS
}

func (f logHoldFile) Sync() error {
	if f.fs.armed.Load() {
		select {
		case f.fs.entered <- struct{}{}:
		default:
		}
		<-f.fs.release
	}
	return f.File.Sync()
}

// Each entry holds on the pointer log when each session takes over the open segments of
// the session before it. Reads check no segment byte by default, so the corruption
// profiles and Mixed, whose read faults can give back a wrong block, are left out.
var _ = DescribeTable("Takeover crash check",
	func(ctx SpecContext, ack crash.Ack, profile crash.Profile, ordered bool) {
		MustSucceed(crash.Run(ctx, crash.Config{
			Open:           openTakeoverEngine(ack),
			Commits:        8,
			Stride:         1,
			Profile:        profile,
			EntriesOrdered: ordered,
			Corrupt: func(err error) bool {
				return errors.Is(err, place.ErrCorrupt)
			},
		}))
	},
	Entry("Durable, Strict", crash.Durable, crash.Strict, false),
	Entry("Durable, SyncErrors", crash.Durable, crash.SyncErrors, false),
	Entry("Durable, FullDisk", crash.Durable, crash.FullDisk, false),
	Entry("Durable, Partial", crash.Durable, crash.Partial, false),
	Entry("Durable, Partial, ordered", crash.Durable, crash.Partial, true),
	Entry("Visible, Partial", crash.Visible, crash.Partial, false),
)

var _ = Describe("Takeover check", func() {
	It("Should keep one segment file per key across sessions and clean reopens", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		want := make([]crash.Record, 8)
		for i := range want {
			want[i] = takeoverRecord(uint64(i + 1))
			MustSucceed(e.Commit(ctx, want[i], crash.Durable))
		}
		Expect(e.Recovered(ctx)).To(Equal(want))
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(1))
		}
		Expect(e.Close(ctx)).To(Succeed())
	})

	It("Should start a new segment for each key after a crash", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		e := MustSucceed(newTakeoverEngine(ctx, disk, crash.Durable))
		want := []crash.Record{takeoverRecord(1), takeoverRecord(2), takeoverRecord(4)}
		for _, r := range want[:2] {
			MustSucceed(e.Commit(ctx, r, crash.Durable))
		}
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(e.Close(ctx)).To(Succeed())
		e = MustSucceed(newTakeoverEngine(ctx, image, crash.Durable))
		MustSucceed(e.Commit(ctx, want[2], crash.Durable))
		Expect(e.Recovered(ctx)).To(Equal(want))
		for _, key := range takeoverKeys {
			Expect(segments(image, key)).To(HaveLen(2))
		}
		Expect(e.Close(ctx)).To(Succeed())
	})

	It("Should seal an open segment whose tail fails its check after a clean reopen, "+
		"and start a new one", func(ctx SpecContext) {
		var (
			mu      sync.Mutex
			handled []error
		)
		handler := func() cesium.Option {
			return cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			})
		}
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
		MustSucceed(e.Commit(ctx, crash.Record{ID: 1, Payload: []byte{1, 2, 3}}, 0))
		Expect(e.Close(ctx)).To(Succeed())
		names := segments(fs, takeoverData)
		Expect(names).To(HaveLen(1))
		f := MustSucceed(fs.Open(names[0], os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, 1))
		MustSucceed(f.WriteAt([]byte{b[0] ^ 0xFF}, 1))
		Expect(f.Close()).To(Succeed())
		e = MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
		second := crash.Record{ID: 2, Payload: []byte{4, 5}}
		MustSucceed(e.Commit(ctx, second, 0))
		id := MustSucceed(strconv.ParseUint(
			strings.TrimSuffix(path.Base(names[0]), ".seg"),
			16,
			64,
		))
		mu.Lock()
		Expect(handled).To(ConsistOf(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(fmt.Sprintf(
				"sealed segment %d of channel %d, whose tail fails its check: block at "+
					"stream offset 0 failed its check, kept records may be wrong: corrupt",
				id,
				takeoverData,
			)),
		)))
		mu.Unlock()
		Expect(segments(fs, takeoverData)).To(HaveLen(2))
		Expect(e.payload(ctx, 2)).To(Equal(second.Payload))
		Expect(e.Close(ctx)).To(Succeed())
	})

	It(
		"Should drop the samples of a short open segment after a clean reopen from every "+
			"key of its clock, and start a new one",
		func(ctx SpecContext) {
			var (
				mu      sync.Mutex
				handled []error
			)
			handler := func() cesium.Option {
				return cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					handled = append(handled, err)
				})
			}
			fs := xfs.NewMem()
			e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
			MustSucceed(e.Commit(ctx, crash.Record{ID: 1, Payload: []byte{1, 2, 3}}, 0))
			Expect(e.Close(ctx)).To(Succeed())
			names := segments(fs, takeoverData)
			Expect(names).To(HaveLen(1))
			f := MustSucceed(fs.Open(names[0], os.O_RDWR))
			Expect(f.Truncate(2)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			e = MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
			second := crash.Record{ID: 2, Payload: []byte{4, 5}}
			MustSucceed(e.Commit(ctx, second, 0))
			id := MustSucceed(strconv.ParseUint(
				strings.TrimSuffix(path.Base(names[0]), ".seg"),
				16,
				64,
			))
			mu.Lock()
			got := slices.Clone(handled)
			mu.Unlock()
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(MatchError(place.ErrCorrupt))
			Expect(got[0].Error()).To(ContainSubstring(
				"sealed segment %d of channel %d, whose tail fails its check",
				id,
				takeoverData,
			))
			for _, key := range takeoverKeys {
				Expect(got[0].Error()).To(ContainSubstring(
					"dropped the samples of key %d from %d to %d ",
					key, telem.SecondTS, telem.SecondTS+3,
				))
			}
			// The old file has no live pointer after the cut. Its unlink can finish
			// before this read.
			fresh := slices.DeleteFunc(
				segments(fs, takeoverData),
				func(name string) bool {
					return name == names[0]
				},
			)
			Expect(fresh).To(HaveLen(1))
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{second}))
			fr := MustSucceed(
				e.db.Read(ctx, telem.SecondTS.Range(2*telem.SecondTS), takeoverKeys...),
			)
			for _, key := range takeoverKeys {
				Expect(fr.Get(key).Len()).To(BeZero())
			}
			Expect(e.Close(ctx)).To(Succeed())
			e = MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{second}))
			Expect(e.Close(ctx)).To(Succeed())
			Expect(segments(fs, takeoverData)).To(Equal(fresh))
		},
	)

	It("Should take over an open segment with no commit, and report no error", func(
		ctx SpecContext,
	) {
		var (
			mu      sync.Mutex
			handled []error
		)
		handler := func() cesium.Option {
			return cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			})
		}
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
		DeferCleanup(e.Close)
		start := telem.SecondTS
		w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    start,
			Channels: takeoverKeys,
			Clock:    takeoverClock,
			Types:    takeoverTypes,
		}))
		MustSucceed2(w.Write(ctx, takeoverFrame(start, []byte{1, 2}), nil))
		Expect(w.Close(ctx)).To(Succeed())
		second := takeoverRecord(2)
		Expect(session(ctx, e.db, second)).To(Succeed())
		Expect(e.Recovered(ctx)).To(Equal([]crash.Record{second}))
		mu.Lock()
		messages := make([]string, len(handled))
		for i, err := range handled {
			messages[i] = err.Error()
		}
		mu.Unlock()
		Expect(messages).To(BeEmpty())
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(1))
		}
	})

	It("Should take over no segment that another writer holds", func(ctx SpecContext) {
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		live, bounded := takeoverRecord(100), takeoverRecord(10)
		at := telem.TimeStamp(live.ID) * telem.SecondTS
		w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    at,
			Channels: takeoverKeys,
			Clock:    takeoverClock,
			Types:    takeoverTypes,
		}))
		half := len(live.Payload) / 2
		MustSucceed2(w.Write(ctx, takeoverFrame(at, live.Payload[:half]), nil))
		MustSucceed2(w.Commit(ctx, nil))
		// The commits of the held segments are durable, so only their holder keeps them
		// from a takeover.
		Expect(w.Sync(ctx)).To(Succeed())
		start := telem.TimeStamp(bounded.ID) * telem.SecondTS
		b := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    start,
			Channels: takeoverKeys,
			Clock:    takeoverClock,
			Types:    takeoverTypes,
			Bounded:  true,
		}))
		MustSucceed2(b.Write(ctx, takeoverFrame(start, bounded.Payload), nil))
		MustSucceed2(b.Commit(ctx, nil))
		Expect(b.Close(ctx)).To(Succeed())
		after := at + telem.TimeStamp(half)
		MustSucceed2(w.Write(ctx, takeoverFrame(after, live.Payload[half:]), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(e.Recovered(ctx)).To(Equal([]crash.Record{bounded, live}))
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(2))
		}
	})

	It("Should write the trailer of each full block of text with the position and "+
		"the offset of its first sample, across takeovers", func(ctx SpecContext) {
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		// The text lengths of each session. The sample of 140,000 bytes fills a block
		// in which no sample starts.
		sessions := [][]int{
			{10_000, 10_000, 10_000, 10_000, 10_000, 10_000, 10_000},
			{140_000, 1_000, 1_000, 1_000},
			{70_000},
		}
		var (
			starts []int64
			stream int64
			at     = telem.SecondTS
		)
		for _, lengths := range sessions {
			w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    at,
				Channels: takeoverKeys,
				Clock:    takeoverClock,
				Types:    takeoverTypes,
			}))
			for _, n := range lengths {
				starts = append(starts, stream)
				stream += 4 + int64(n)
				fr := telem.MultiFrame(takeoverKeys, []telem.Series{
					telem.NewSeriesV(at),
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesV(strings.Repeat("t", n)),
				})
				MustSucceed2(w.Write(ctx, fr, nil))
				at++
			}
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		names := segments(fs, takeoverText)
		Expect(names).To(HaveLen(1))
		f := MustSucceed(fs.Open(names[0], os.O_RDONLY))
		// variableTrailer is the size of the trailer of a variable-density block, and
		// noStart the offset of a trailer whose block starts no sample, in the segment
		// format.
		const (
			variableTrailer        = 16
			noStart         uint32 = 0xFFFFFFFF
		)
		const stride = segment.BlockSize + variableTrailer
		trailer := make([]byte, variableTrailer)
		for k := int64(0); (k+1)*segment.BlockSize <= stream; k++ {
			MustSucceed(f.ReadAt(trailer, (k+1)*stride-variableTrailer))
			pos, off := 0, noStart
			for i, start := range starts {
				if start < k*segment.BlockSize {
					pos = i + 1
					continue
				}
				if start < (k+1)*segment.BlockSize {
					off = uint32(start - k*segment.BlockSize)
				}
				break
			}
			Expect(binary.LittleEndian.Uint32(trailer)).
				To(Equal(uint32(pos)), "block %d", k)
			Expect(binary.LittleEndian.Uint32(trailer[4:])).
				To(Equal(off), "block %d", k)
		}
		Expect(f.Close()).To(Succeed())
	})

	Describe("Segment sync failure", func() {
		var failing *atomic.Bool
		BeforeEach(func() {
			DeferCleanup(func() { failing = nil })
		})
		// open opens the engine on a file system that fails each segment sync while
		// failing holds. The DB runs until the spec ends.
		open := func(ctx context.Context) *takeoverEngine {
			GinkgoHelper()
			failing = &atomic.Bool{}
			fs := segSyncFS{FS: xfs.NewMem(), failing: failing}
			e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
			DeferCleanup(e.Close)
			return e
		}
		// failedSession writes and commits r in a new writer, then fails each segment
		// sync of its close.
		failedSession := func(ctx context.Context, db *cesium.DB, r crash.Record) {
			GinkgoHelper()
			start := telem.TimeStamp(r.ID) * telem.SecondTS
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    start,
				Channels: takeoverKeys,
				Clock:    takeoverClock,
				Types:    takeoverTypes,
			}))
			MustSucceed2(w.Write(ctx, takeoverFrame(start, r.Payload), nil))
			MustSucceed2(w.Commit(ctx, nil))
			failing.Store(true)
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
			failing.Store(false)
		}

		It("Should log the Seal of a takeover whose session then fails a sync", func(
			ctx SpecContext,
		) {
			var (
				mu      sync.Mutex
				handled []error
			)
			handler := func() cesium.Option {
				return cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					handled = append(handled, err)
				})
			}
			failing = &atomic.Bool{}
			fs := segSyncFS{FS: xfs.NewMem(), failing: failing}
			e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, handler))
			DeferCleanup(e.Close)
			Expect(session(ctx, e.db, takeoverRecord(1))).To(Succeed())
			Expect(e.Close(ctx)).To(Succeed())
			names := segments(fs, takeoverClock)
			Expect(names).To(HaveLen(1))
			f := MustSucceed(fs.Open(names[0], os.O_RDWR))
			b := make([]byte, 1)
			MustSucceed(f.ReadAt(b, 1))
			MustSucceed(f.WriteAt([]byte{b[0] ^ 0xFF}, 1))
			Expect(f.Close()).To(Succeed())
			Expect(e.open(ctx)).To(Succeed())
			failedSession(ctx, e.db, takeoverRecord(2))
			Expect(e.reopen(ctx)).To(Succeed())
			last := takeoverRecord(3)
			Expect(session(ctx, e.db, last)).To(Succeed())
			Expect(e.payload(ctx, last.ID)).To(Equal(last.Payload))
			mu.Lock()
			defer mu.Unlock()
			// The close of the failed session takes back its commit, which readers may
			// have seen, and reports it once beside the report of the takeover.
			taken, others := lo.FilterReject(handled, func(err error, _ int) bool {
				return errors.Is(err, cesium.ErrSamplesTakenBack)
			})
			Expect(others).To(HaveLen(1))
			Expect(taken).To(HaveLen(1))
			Expect(errors.Is(taken[0], syscall.EIO)).To(BeTrue(), "%v", taken[0])
			Expect(taken[0].Error()).To(ContainSubstring("took back the samples from"))
			for _, key := range takeoverKeys {
				Expect(
					taken[0].Error(),
				).To(ContainSubstring(fmt.Sprintf("channel <%d>", key)))
			}
		})

		It("Should take the samples of a segment that a commit rolls out of view "+
			"when the sync before its Seal fails", func(ctx SpecContext) {
			var (
				mu      sync.Mutex
				reports []error
			)
			opts := func() cesium.Option {
				return cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reports = append(reports, err)
				})
			}
			capped := func() cesium.Option {
				return cesium.WithFileSizeCap(telem.Megabyte)
			}
			failing = &atomic.Bool{}
			fs := segSyncFS{FS: xfs.NewMem(), failing: failing}
			e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, capped, opts))
			DeferCleanup(e.Close)
			text := strings.Repeat("x", 100_000)
			at := telem.SecondTS
			w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    at,
				Channels: takeoverKeys,
				Clock:    takeoverClock,
				Types:    takeoverTypes,
			}))
			// The first commit is durable. The second takes the text segment past the
			// cap. Its Commit returns while every file sync fails, and the Sync before
			// the Seal of the segment fails.
			for c, n := range []int{6, 5} {
				for range n {
					fr := telem.MultiFrame(takeoverKeys, []telem.Series{
						telem.NewSeriesV(at),
						telem.NewSeriesV[uint8](1),
						telem.NewSeriesV(text),
					})
					MustSucceed2(w.Write(ctx, fr, nil))
					at++
				}
				if c == 0 {
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Sync(ctx)).To(Succeed())
					continue
				}
				failing.Store(true)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.SyncDue()).To(Receive())
				Expect(w.Sync(ctx)).To(MatchError(syscall.EIO))
				failing.Store(false)
			}
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
			mu.Lock()
			taken := lo.Filter(reports, func(err error, _ int) bool {
				return errors.Is(err, cesium.ErrSamplesTakenBack)
			})
			mu.Unlock()
			Expect(taken).To(HaveLen(1))
			Expect(taken[0]).To(MatchError(syscall.EIO))
			for _, key := range takeoverKeys {
				Expect(
					taken[0].Error(),
				).To(ContainSubstring(fmt.Sprintf("channel <%d>", key)))
			}
			read := func() ([]telem.TimeStamp, []string) {
				GinkgoHelper()
				stamps, _, text := columns(MustSucceed(e.db.Read(
					ctx,
					telem.TimeRangeMax,
					takeoverKeys...,
				)))
				return stamps, text
			}
			stamps, texts := read()
			Expect(stamps).To(HaveLen(6))
			Expect(texts).To(HaveLen(6))
			Expect(e.reopen(ctx)).To(Succeed())
			stamps, texts = read()
			Expect(stamps).To(HaveLen(6))
			Expect(texts).To(HaveLen(6))
		})

		It("Should seal a rolled segment once when a later sync of its session fails",
			func(ctx SpecContext) {
				capped := func() cesium.Option {
					return cesium.WithFileSizeCap(telem.Megabyte)
				}
				failing = &atomic.Bool{}
				fs := segSyncFS{FS: xfs.NewMem(), failing: failing}
				e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, capped))
				DeferCleanup(e.Close)
				text := strings.Repeat("x", 100_000)
				at := telem.SecondTS
				w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
					Start:    at,
					Channels: takeoverKeys,
					Clock:    takeoverClock,
					Types:    takeoverTypes,
				}))
				// The second commit rolls the text segment, and its sync makes the Seal
				// durable. Only the third commit fails its sync.
				for c, n := range []int{6, 5, 1} {
					for range n {
						fr := telem.MultiFrame(takeoverKeys, []telem.Series{
							telem.NewSeriesV(at),
							telem.NewSeriesV[uint8](1),
							telem.NewSeriesV(text),
						})
						MustSucceed2(w.Write(ctx, fr, nil))
						at++
					}
					MustSucceed2(w.Commit(ctx, nil))
					if c < 2 {
						Expect(w.Sync(ctx)).To(Succeed())
					}
				}
				failing.Store(true)
				Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
				failing.Store(false)
				last := takeoverRecord(20)
				Expect(session(ctx, e.db, last)).To(Succeed())
				Expect(e.reopen(ctx)).To(Succeed())
				Expect(e.payload(ctx, last.ID)).To(Equal(last.Payload))
				stamps, _, texts := columns(MustSucceed(e.db.Read(
					ctx,
					telem.SecondTS.Range(at),
					takeoverKeys...,
				)))
				Expect(stamps).To(HaveLen(11))
				Expect(texts).To(HaveLen(11))
			})

		It("Should keep the durable samples of the session before one that fails a "+
			"sync, and take over neither segment", func(ctx SpecContext) {
			e := open(ctx)
			first, last := takeoverRecord(1), takeoverRecord(4)
			MustSucceed(e.Commit(ctx, first, 0))
			failedSession(ctx, e.db, takeoverRecord(2))
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{first}))
			MustSucceed(e.Commit(ctx, last, 0))
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{first, last}))
			Expect(e.reopen(ctx)).To(Succeed())
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{first, last}))
			for _, key := range takeoverKeys {
				Expect(segments(e.fs, key)).To(HaveLen(2))
			}
		})

		It("Should keep only the durable samples of a session that fails a sync, "+
			"before the next session", func(ctx SpecContext) {
			e := open(ctx)
			first, last := takeoverRecord(1), takeoverRecord(2)
			start := telem.TimeStamp(first.ID) * telem.SecondTS
			w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    start,
				Channels: takeoverKeys,
				Clock:    takeoverClock,
				Types:    takeoverTypes,
			}))
			MustSucceed2(w.Write(ctx, takeoverFrame(start, first.Payload), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			after := start + telem.TimeStamp(len(first.Payload))
			MustSucceed2(w.Write(ctx, takeoverFrame(after, []byte{9, 9, 9}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			failing.Store(true)
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
			failing.Store(false)
			MustSucceed(e.Commit(ctx, last, 0))
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{first, last}))
			Expect(e.reopen(ctx)).To(Succeed())
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{first, last}))
			for _, key := range takeoverKeys {
				Expect(segments(e.fs, key)).To(HaveLen(2))
			}
		})
	})

	It("Should refuse a writer on the clock while the session before it closes, then "+
		"take over its segments", func(ctx SpecContext) {
		var (
			armed   atomic.Bool
			entered = make(chan struct{}, 1)
			release = make(chan struct{})
		)
		fs := logHoldFS{
			FS:      xfs.NewMem(),
			armed:   &armed,
			entered: entered,
			release: release,
		}
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		first, second := takeoverRecord(1), takeoverRecord(2)
		start := telem.TimeStamp(first.ID) * telem.SecondTS
		w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    start,
			Channels: takeoverKeys,
			Clock:    takeoverClock,
			Types:    takeoverTypes,
		}))
		MustSucceed2(w.Write(ctx, takeoverFrame(start, first.Payload), nil))
		MustSucceed2(w.Commit(ctx, nil))
		armed.Store(true)
		// A failure below still frees the held log sync, so the close of w and the
		// cleanup of e end.
		var unhold sync.Once
		free := func() {
			unhold.Do(func() {
				armed.Store(false)
				close(release)
			})
		}
		DeferCleanup(free)
		closed := make(chan error, 1)
		go func() { closed <- w.Close(ctx) }()
		Eventually(entered).Should(Receive())
		opened := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			later, err := e.db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    telem.TimeStamp(second.ID) * telem.SecondTS,
				Channels: takeoverKeys,
				Clock:    takeoverClock,
				Types:    takeoverTypes,
			})
			opened <- err
			if err == nil {
				Expect(later.Close(ctx)).To(Succeed())
			}
		}()
		var err error
		Eventually(opened).Should(Receive(&err))
		free()
		held := telem.TimeRange{Start: 2 * telem.SecondTS, End: telem.TimeStampMax}
		Expect(err).To(SatisfyAll(
			MatchError(MatchRegexp(`^writer of key 1[123] starting at 2000000000 `+
				`reaches the claim of another writer from 1000000000: `)),
			Or(
				matchHeld(takeoverKeys[0], held),
				matchHeld(takeoverKeys[1], held),
				matchHeld(takeoverKeys[2], held),
			),
		))
		Eventually(closed).Should(Receive(BeNil()))
		Expect(session(ctx, e.db, second)).To(Succeed())
		Expect(e.Recovered(ctx)).To(Equal([]crash.Record{first, second}))
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(1))
		}
	})

	It("Should start a new segment for a session 7 days after the first stamp of the "+
		"open segment", func(ctx SpecContext) {
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		week := uint64(7 * telem.Day / telem.Second)
		// A session of stretches writes no uncommitted frame, so it makes a file only
		// for a committed sample.
		Expect(stretches(ctx, e.db, 1, 1)).To(Succeed())
		Expect(stretches(ctx, e.db, 1+week, 1)).To(Succeed())
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(2))
		}
		stamps, data, _ := columns(MustSucceed(e.db.Read(
			ctx,
			telem.TimeRangeMax,
			takeoverKeys...,
		)))
		Expect(stamps).To(Equal([]telem.TimeStamp{
			telem.SecondTS,
			telem.TimeStamp(1+week) * telem.SecondTS,
		}))
		Expect(data).To(Equal([]byte{1, byte(1 + week)}))
	})

	It("Should roll a taken-over segment at the commit of its 4,096th pointer, and "+
		"take over the next segment", func(ctx SpecContext) {
		fs := xfs.NewMem()
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		Expect(stretches(ctx, e.db, 1, 4000)).To(Succeed())
		Expect(stretches(ctx, e.db, 4001, 98)).To(Succeed())
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(2))
		}
		Expect(stretches(ctx, e.db, 4099, 1)).To(Succeed())
		for _, key := range takeoverKeys {
			Expect(segments(fs, key)).To(HaveLen(2))
		}
		stamps, data, _ := columns(MustSucceed(e.db.Read(
			ctx,
			telem.TimeRangeMax,
			takeoverKeys...,
		)))
		Expect(stamps).To(HaveLen(4099))
		for i, stamp := range stamps {
			id := uint64(i + 1)
			Expect(stamp).To(Equal(telem.TimeStamp(id) * telem.SecondTS))
			Expect(data[i]).To(Equal(byte(id)))
		}
	})

	It("Should start a new segment for the session after a taken-over segment crosses "+
		"the file size cap", func(ctx SpecContext) {
		fs := xfs.NewMem()
		capped := func() cesium.Option { return cesium.WithFileSizeCap(telem.Megabyte) }
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, capped))
		DeferCleanup(e.Close)
		text := strings.Repeat("x", 100_000)
		// The second session crosses the cap at its first commit, so its second commit
		// starts a new text segment.
		for id, commits := range []int{1, 2} {
			start := telem.TimeStamp(id+1) * telem.SecondTS
			w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    start,
				Channels: takeoverKeys,
				Clock:    takeoverClock,
				Types:    takeoverTypes,
			}))
			at := start
			for c := range commits {
				n := 6 - 5*c
				for range n {
					fr := telem.MultiFrame(takeoverKeys, []telem.Series{
						telem.NewSeriesV(at),
						telem.NewSeriesV[uint8](1),
						telem.NewSeriesV(text),
					})
					MustSucceed2(w.Write(ctx, fr, nil))
					at++
				}
				MustSucceed2(w.Commit(ctx, nil))
			}
			Expect(w.Close(ctx)).To(Succeed())
		}
		Expect(segments(fs, takeoverText)).To(HaveLen(2))
		last := takeoverRecord(3)
		Expect(session(ctx, e.db, last)).To(Succeed())
		Expect(e.payload(ctx, last.ID)).To(Equal(last.Payload))
		Expect(segments(fs, takeoverText)).To(HaveLen(2))
		for _, key := range takeoverKeys[:2] {
			Expect(segments(fs, key)).To(HaveLen(1))
		}
	})

	Describe("Switch", func() {
		// day is the count of seconds in a day.
		const day = uint64(telem.Day / telem.Second)
		// newClock returns a clock at day 29, plus tick nanoseconds, one day before the
		// timer of the checkpointer switches the log.
		newClock := func(tick int64) *timetestutil.Clock {
			return timetestutil.NewClock(time.Unix(int64(29*day), tick))
		}
		// options opens the DB with clk.
		options := func(clk *timetestutil.Clock) []func() cesium.Option {
			return []func() cesium.Option{
				func() cesium.Option { return cesium.WithClock(clk) },
			}
		}
		// switchAt moves clk one day, to the time at which the timer of the
		// checkpointer switches the log, and waits for the head of log 2 in fs.
		switchAt := func(clk *timetestutil.Clock, fs xfs.FS) {
			GinkgoHelper()
			Eventually(clk.Pending).ShouldNot(BeZero())
			clk.Advance(24 * time.Hour)
			Eventually(func() (bool, error) {
				return fs.Exists(checkpoint.Name(2))
			}).Should(BeTrue())
		}

		DescribeTable("Should seal an unheld open segment whose first stamp is more "+
			"than 7 days from the clock, and keep the others open",
			func(ctx SpecContext, at uint64, tick int64, files int) {
				fs, clk := xfs.NewMem(), newClock(tick)
				e := MustSucceed(
					newTakeoverEngine(ctx, fs, crash.Durable, options(clk)...),
				)
				DeferCleanup(e.Close)
				records := []crash.Record{takeoverRecord(at), takeoverRecord(at + 1)}
				Expect(session(ctx, e.db, records[0])).To(Succeed())
				switchAt(clk, fs)
				Expect(session(ctx, e.db, records[1])).To(Succeed())
				Expect(e.Recovered(ctx)).To(Equal(records))
				for _, key := range takeoverKeys {
					Expect(segments(fs, key)).To(HaveLen(files))
				}
			},
			Entry("7 days and a tick before the clock", 23*day, int64(1), 2),
			Entry("7 days before the clock", 23*day, int64(0), 1),
			Entry("on the clock", 30*day, int64(0), 1),
			Entry("7 days after the clock", 37*day, int64(0), 1),
			Entry("7 days and a tick after the clock", 37*day, int64(-1), 2),
		)

		It("Should recover the segments that a switch sealed after a crash in the "+
			"next session", func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			// The segment syncs of a writer call onEvent from several goroutines.
			var (
				mu       sync.Mutex
				images   []*fault.FS
				armed    bool
				crashErr error
			)
			fs := &snapFS{inner: disk, onEvent: func() {
				mu.Lock()
				defer mu.Unlock()
				if !armed || crashErr != nil {
					return
				}
				var image *fault.FS
				if image, crashErr = disk.Crash(fault.CrashConfig{}); crashErr == nil {
					images = append(images, image)
				}
			}}
			// arm sets armed, and returns the images and the error of the crashes so
			// far.
			arm := func(on bool) ([]*fault.FS, error) {
				mu.Lock()
				defer mu.Unlock()
				armed = on
				return images, crashErr
			}
			clk := newClock(1)
			e := MustSucceed(
				newTakeoverEngine(ctx, fs, crash.Durable, options(clk)...),
			)
			DeferCleanup(e.Close)
			records := []crash.Record{
				takeoverRecord(23 * day),
				takeoverRecord(23*day + 1),
			}
			Expect(session(ctx, e.db, records[0])).To(Succeed())
			switchAt(clk, fs)
			MustSucceed(arm(true))
			Expect(session(ctx, e.db, records[1])).To(Succeed())
			taken := MustSucceed(arm(false))
			Expect(taken).ToNot(BeEmpty())
			for i, image := range taken {
				re := MustSucceed(
					newTakeoverEngine(ctx, image, crash.Durable, options(clk)...),
				)
				Expect(re.Recovered(ctx)).To(Or(
					Equal(records[:1]),
					Equal(records),
				), "image %d", i)
				Expect(re.Close(ctx)).To(Succeed())
			}
		})
	})

	It("Should read whole sessions in order while later sessions take over the "+
		"segment", func(ctx SpecContext) {
		e := MustSucceed(newTakeoverEngine(ctx, xfs.NewMem(), crash.Durable))
		DeferCleanup(e.Close)
		records := make([]crash.Record, 12)
		for i := range records {
			records[i] = takeoverRecord(uint64(i + 1))
		}
		var (
			done     atomic.Bool
			reads    atomic.Int64
			failures []string
			wg       sync.WaitGroup
		)
		wg.Go(func() {
			for !done.Load() {
				fr, err := e.db.Read(ctx, telem.TimeRangeMax, takeoverKeys...)
				if err != nil {
					failures = append(failures, err.Error())
					return
				}
				if msg := wholeSessions(fr, records); msg != "" {
					failures = append(failures, msg)
					return
				}
				reads.Add(1)
			}
		})
		for _, r := range records {
			Expect(session(ctx, e.db, r)).To(Succeed())
		}
		done.Store(true)
		wg.Wait()
		Expect(failures).To(BeEmpty())
		Expect(reads.Load()).To(BeNumerically(">", 0))
		Expect(e.Recovered(ctx)).To(Equal(records))
	})
})

// wholeSessions returns an empty string when each channel of fr holds the samples of
// the first sessions of records, and else the channel that does not.
func wholeSessions(fr cesium.Frame, records []crash.Record) string {
	stamps, data, text := columns(fr)
	n := 0
	for _, r := range records {
		n += len(r.Payload)
	}
	var (
		wantStamps = make([]telem.TimeStamp, 0, n)
		wantData   = make([]byte, 0, n)
		wantText   = make([]string, 0, n)
		ok         [3]bool
	)
	for i := 0; ; i++ {
		ok[0] = ok[0] || slices.Equal(stamps, wantStamps)
		ok[1] = ok[1] || bytes.Equal(data, wantData)
		ok[2] = ok[2] || slices.Equal(text, wantText)
		if i == len(records) {
			break
		}
		r := records[i]
		wantStamps = append(wantStamps, stampsOf(r)...)
		wantData = append(wantData, r.Payload...)
		wantText = append(wantText, texts(r.Payload)...)
	}
	for i, key := range takeoverKeys {
		if !ok[i] {
			return "channel " + strconv.FormatUint(uint64(key), 10) +
				" holds no whole sessions"
		}
	}
	return ""
}

// columns returns the samples of the three channels of fr.
func columns(fr cesium.Frame) (stamps []telem.TimeStamp, data []byte, text []string) {
	for _, s := range fr.Get(takeoverClock).Series {
		stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
	}
	for _, s := range fr.Get(takeoverData).Series {
		data = append(data, s.Data...)
	}
	for _, s := range fr.Get(takeoverText).Series {
		text = append(text, s.Unmarshal[string]()...)
	}
	return stamps, data, text
}

// stampsOf returns the stamps of the committed samples of r.
func stampsOf(r crash.Record) []telem.TimeStamp {
	return clock(r.ID, len(r.Payload)).Unmarshal[telem.TimeStamp]()
}

// stretches writes n samples in one writer from the second of first, each in its own
// stretch, so each commit adds a pointer to the segment of each key.
func stretches(ctx context.Context, db *cesium.DB, first, n uint64) error {
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Start:    telem.TimeStamp(first) * telem.SecondTS,
		Channels: takeoverKeys,
		Clock:    takeoverClock,
		Types:    takeoverTypes,
	})
	if err != nil {
		return err
	}
	for id := first; id < first+n && err == nil; id++ {
		at := telem.TimeStamp(id) * telem.SecondTS
		_, _, err = w.Write(ctx, takeoverFrame(at, []byte{byte(id)}), nil)
		if err == nil {
			_, err = w.EndDomain(ctx, nil)
		}
	}
	return errors.Join(err, w.Close(ctx))
}
