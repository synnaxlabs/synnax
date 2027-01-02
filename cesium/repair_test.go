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
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
)

// unproven is the reason of a range of data that can belong to another write than that
// of the samples of its clock.
const unproven = "no later Commit shows that it holds the samples of its clock"

// freeStamp is the reason of a range of data whose clock has a stamp from before the
// gap that no sample of its channel uses, and that one of its samples can have.
const freeStamp = "a stamp of its clock from before the gap, which no sample of its " +
	"channel uses, can be the stamp of one of its samples"

var _ = Describe("Repair", func() {
	var (
		fs        xfs.FS
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		// dataTypes holds the data type of each key that a spec writes.
		dataTypes map[cesium.ChannelKey]telem.DataType
		// units holds the unit of each key that a spec writes with one.
		units map[cesium.ChannelKey]uint16
		// capped holds the options that a spec adds to each open.
		capped []cesium.Option
		// logGen is the generation of the log whose frames a spec reads and damages.
		logGen uint64
		// held is the identity of the database at the last open of a spec. The caller
		// still holds it once the heads that name it are lost, as the metadata store of
		// a Core does.
		held uint64
	)
	opts := func() []cesium.Option {
		return append([]cesium.Option{
			cesium.WithFS(fs),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			lateOption(func() cesium.Option {
				GinkgoHelper()
				if id, _ := MustSucceed2(cesium.RootIdentity(fs)); id != 0 {
					held = id
				}
				return cesium.WithIdentity(held)
			}),
		}, capped...)
	}
	open := func(ctx context.Context) (*cesium.DB, error) {
		db, err := cesium.Open(ctx, "", opts()...)
		if err == nil && db.Identity().DB != 0 {
			held = db.Identity().DB
		}
		return db, err
	}
	// repair repairs the root, and checks that no file of it stays open.
	repair := func(
		ctx context.Context,
		confirm func(cesium.Report) bool,
	) (cesium.Report, error) {
		GinkgoHelper()
		files := newOpenFS(fs)
		rep, err := cesium.Repair(ctx, "", confirm, append(
			opts(),
			cesium.WithFS(files),
		)...)
		Expect(files.openAll()).To(BeEmpty())
		return rep, err
	}
	yes := func(cesium.Report) bool { return true }
	// frame returns a frame of chs at seconds: stamps for the index and the seconds as
	// values for the data channel.
	frame := func(chs []cesium.ChannelKey, seconds ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		series := make([]telem.Series, len(chs))
		for i, ch := range chs {
			series[i] = telem.NewSeries(values)
			if ch == idx {
				// The factory scales its arguments in place.
				series[i] = telem.NewSeriesSecondsTSV(slices.Clone(seconds)...)
			}
		}
		return telem.MultiFrame(chs, series)
	}
	// within opens the database, runs fn on it, and closes it.
	within := func(ctx context.Context, fn func(db *cesium.DB)) {
		GinkgoHelper()
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		fn(db)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	// session opens the database with an index and a data channel, and a data channel
	// on the index for each key of more, runs fn on it, and closes it.
	session := func(
		ctx context.Context,
		fn func(db *cesium.DB),
		more ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		for _, key := range more {
			dataTypes[key] = telem.Int64T
		}
		within(ctx, fn)
	}
	// commitFrames writes chs on the index from start, and commits each frame of frames
	// as its own commit in its own frame of the log.
	commitFrames := func(
		ctx context.Context,
		db *cesium.DB,
		chs []cesium.ChannelKey,
		start telem.TimeStamp,
		frames ...cesium.Frame,
	) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    dataTypes,
			Units:    units,
			Clock:    idx,
			Channels: chs,
			Start:    start,
		}))
		for _, fr := range frames {
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	// commitEach writes chs on the index and commits each batch of seconds as its own
	// commit in its own frame.
	commitEach := func(
		ctx context.Context,
		db *cesium.DB,
		chs []cesium.ChannelKey,
		batches ...[]telem.TimeStamp,
	) {
		GinkgoHelper()
		start := batches[0][0] * telem.SecondTS
		frames := make([]cesium.Frame, len(batches))
		for i, b := range batches {
			frames[i] = frame(chs, b...)
		}
		commitFrames(ctx, db, chs, start, frames...)
	}
	stepFrame := func(ctx context.Context, w *cesium.Writer, f cesium.Frame) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, f, nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
	}
	// del deletes the samples of chs from second start to second end.
	del := func(
		ctx context.Context,
		db *cesium.DB,
		chs []cesium.ChannelKey,
		start, end telem.TimeStamp,
	) {
		GinkgoHelper()
		tr := (start * telem.SecondTS).Range(end * telem.SecondTS)
		Expect(db.DeleteTimeRange(ctx, chs, nil, tr)).To(Succeed())
	}
	// step writes and commits seconds through w as its own frame of the log.
	step := func(
		ctx context.Context,
		w *cesium.Writer,
		chs []cesium.ChannelKey,
		seconds ...telem.TimeStamp,
	) {
		GinkgoHelper()
		stepFrame(ctx, w, frame(chs, seconds...))
	}
	// live opens a writer of chs from second start, and behind opens a bounded one,
	// which can write before a live writer of the same index.
	live := func(
		ctx context.Context,
		db *cesium.DB,
		start telem.TimeStamp,
		chs ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    dataTypes,
			Clock:    idx,
			Channels: chs,
			Start:    start * telem.SecondTS,
		}))
	}
	behind := func(
		ctx context.Context,
		db *cesium.DB,
		start telem.TimeStamp,
		chs ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    dataTypes,
			Clock:    idx,
			Channels: chs,
			Start:    start * telem.SecondTS,
			Bounded:  true,
		}))
	}
	// commitOn commits one stamp at a time on the index channel key,
	// from one second up, each in its own frame, until done returns true for the next
	// stamp.
	commitOn := func(
		ctx context.Context,
		db *cesium.DB,
		key cesium.ChannelKey,
		done func(next telem.TimeStamp) bool,
	) {
		GinkgoHelper()
		dataTypes[key] = telem.TimestampT
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    dataTypes,
			Clock:    key,
			Channels: []cesium.ChannelKey{key},
			Start:    telem.SecondTS,
		}))
		for s := telem.TimeStamp(1); !done(s); s++ {
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(s),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	// switchedTo returns whether the log has switched to log g. It then waits for head
	// g, so a spec commits no more while the head is written.
	switchedTo := func(g uint64) func(telem.TimeStamp) bool {
		return func(telem.TimeStamp) bool {
			GinkgoHelper()
			if !MustSucceed(fs.Exists(log.Name(g))) {
				return false
			}
			f := MustSucceed(fs.Open(log.Name(g), os.O_RDONLY))
			b := make([]byte, log.HeaderSize)
			if MustSucceed(f.Stat()).Size() >= log.HeaderSize {
				MustSucceed(f.ReadAt(b, 0))
			}
			Expect(f.Close()).To(Succeed())
			// A log that no switch took yet is short or holds only zeros.
			if MustBeOK(log.HeaderDB(b)) == 0 {
				return false
			}
			// The switch writes the head after the log, so a read can find it short.
			Eventually(func() error {
				_, _, err := checkpoint.Read(fs, g)
				return err
			}).Should(Succeed())
			return true
		}
	}
	switched := switchedTo(2)
	// stretch returns n stamps, one second apart, from from.
	stretch := func(from telem.TimeStamp, n int) []telem.TimeStamp {
		out := make([]telem.TimeStamp, n)
		for i := range out {
			out[i] = from + telem.TimeStamp(i)
		}
		return out
	}
	// segmentIDs returns the identities of the segment files of key, in rising order.
	segmentIDs := func(key cesium.ChannelKey) []uint64 {
		GinkgoHelper()
		var ids []uint64
		for _, name := range entryNames(fs, strconv.FormatUint(uint64(key), 10)) {
			if hex, ok := strings.CutSuffix(name, ".seg"); ok {
				ids = append(ids, MustSucceed(strconv.ParseUint(hex, 16, 64)))
			}
		}
		slices.Sort(ids)
		return ids
	}
	// segmentPath returns the name of the file of segment id of key.
	segmentPath := func(key cesium.ChannelKey, id uint64) string {
		return fmt.Sprintf("%d/%016x.seg", key, id)
	}
	// flipSegment changes the byte at file offset at of the first segment file of key.
	flipSegment := func(key cesium.ChannelKey, at int64) {
		GinkgoHelper()
		name := segmentPath(key, segmentIDs(key)[0])
		b := MustSucceed(xfs.ReadFile(fs, name))
		b[at] ^= 0xFF
		Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
	}
	// cut keeps the first n bytes of the first segment file of key.
	cut := func(key cesium.ChannelKey, n int) {
		GinkgoHelper()
		name := segmentPath(key, segmentIDs(key)[0])
		b := MustSucceed(xfs.ReadFile(fs, name))
		Expect(len(b)).To(BeNumerically(">", n))
		Expect(xfs.WriteFile(fs, name, b[:n])).To(Succeed())
	}
	// readError returns the error of a read of key alone.
	readError := func(ctx context.Context, key cesium.ChannelKey) error {
		GinkgoHelper()
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		_, err := db.Read(ctx, telem.TimeRangeMax, key)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		return err
	}
	// numbers returns n numbers, one apart, from from.
	numbers := func(from int64, n int) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = from + int64(i)
		}
		return out
	}
	// logDB returns the identity of the database in the header of log 1.
	logDB := func() uint64 {
		GinkgoHelper()
		return MustBeOK(log.HeaderDB(MustSucceed(xfs.ReadFile(fs, log.Name(1)))))
	}
	// write commits each batch of seconds of both channels as its own commit in its own
	// frame.
	write := func(ctx context.Context, batches ...[]telem.TimeStamp) {
		GinkgoHelper()
		session(ctx, func(db *cesium.DB) { commitEach(ctx, db, keys, batches...) })
	}
	// seconds returns each of s as nanoseconds.
	seconds := func(s ...int64) []int64 {
		out := make([]int64, len(s))
		for i, v := range s {
			out[i] = int64(telem.TimeStamp(v) * telem.SecondTS)
		}
		return out
	}
	// A rewrite pads its copy to a block. Put another block and a half in the
	// second that a spec deletes so the copy frees a third of the segment. Uneven
	// steps keep a clock with two such stretches from encoding as progressions.
	const extra = 3 * segment.BlockSize / 2
	dense := func(s ...int64) []int64 {
		ns := seconds(s...)
		out := make([]int64, 0, extra/8+len(ns))
		for i := range int64(extra/8 + 1) {
			out = append(out, ns[0]+i*i)
		}
		return append(out, ns[1:]...)
	}
	// frameAt takes stamps in nanoseconds and writes their whole seconds as data.
	frameAt := func(chs []cesium.ChannelKey, ns []int64) cesium.Frame {
		series := make([]telem.Series, len(chs))
		for i, ch := range chs {
			if ch == idx {
				stamps := make([]telem.TimeStamp, len(ns))
				for j, t := range ns {
					stamps[j] = telem.TimeStamp(t)
				}
				series[i] = telem.NewSeries(stamps)
			} else {
				values := make([]int64, len(ns))
				for j, t := range ns {
					values[j] = t / int64(telem.SecondTS)
				}
				series[i] = telem.NewSeries(values)
			}
		}
		return telem.MultiFrame(chs, series)
	}
	// readRange opens the database, reads the samples in tr of each channel of chs, and
	// closes it.
	readRange := func(
		ctx context.Context,
		tr telem.TimeRange,
		chs ...cesium.ChannelKey,
	) cesium.Frame {
		GinkgoHelper()
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		f := MustSucceed(db.Read(ctx, tr, chs...))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		return f
	}
	// readKeys opens the database, reads every sample of each channel of chs, and
	// closes it.
	readKeys := func(ctx context.Context, chs ...cesium.ChannelKey) cesium.Frame {
		GinkgoHelper()
		return readRange(ctx, telem.TimeRangeMax, chs...)
	}
	// samplesOf returns the samples of key in f.
	samplesOf := func(f cesium.Frame, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		var out []int64
		for _, s := range f.Get(key).Series {
			for i := range int(s.Len()) {
				out = append(out, MustSucceed(telem.ValueAs[int64](s, i)))
			}
		}
		return out
	}
	// read returns every sample of the index and of the data channel.
	read := func(ctx context.Context) (stamps, values []int64) {
		GinkgoHelper()
		f := readKeys(ctx, keys...)
		return samplesOf(f, idx), samplesOf(f, data)
	}
	// expectRead expects each sample of the index and of the data channel, in order.
	expectRead := func(ctx context.Context, stamps, values []int64) {
		GinkgoHelper()
		gotStamps, gotValues := read(ctx)
		Expect(gotStamps).To(Equal(stamps))
		Expect(gotValues).To(Equal(values))
	}
	// walkLog calls record with each record of log g, and frame with the offset and the
	// end of each frame after its records.
	walkLog := func(g uint64, record func(log.Record), frame func(off, end int64)) {
		GinkgoHelper()
		f := MustSucceed(fs.Open(log.Name(g), os.O_RDONLY))
		defer func() { Expect(f.Close()).To(Succeed()) }()
		info := MustSucceed(f.Stat())
		b := make([]byte, info.Size())
		MustSucceed(f.ReadAt(b, 0))
		db, ok := log.HeaderDB(b)
		Expect(ok).To(BeTrue())
		var d log.Decoder
		for off := int64(log.FramesStart); off < int64(len(b)); {
			fr, err := log.DecodeFrame(b[off:], db, g, uint64(off))
			if err != nil {
				next := (off + log.BlockSize) &^ (log.BlockSize - 1)
				if next >= int64(len(b)) {
					break
				}
				if _, ok := log.FrameSize(b[next:]); !ok {
					break
				}
				off = next
				continue
			}
			for rest := fr.Entries; len(rest) > 0; {
				n := MustSucceed(d.Reset(rest))
				for {
					r, more := MustSucceed2(d.Next())
					if !more {
						break
					}
					record(r)
				}
				rest = rest[n:]
			}
			end := off + int64(fr.Size())
			frame(off, end)
			off = end
		}
	}
	// framesOf returns the offset and the end in log g of each frame, with the kinds of
	// its records.
	framesOf := func(g uint64) (offsets, ends []int64, kinds [][]string) {
		GinkgoHelper()
		var names []string
		walkLog(
			g,
			func(r log.Record) { names = append(names, kindOf(r)) },
			func(off, end int64) {
				offsets, ends = append(offsets, off), append(ends, end)
				kinds, names = append(kinds, names), nil
			},
		)
		return offsets, ends, kinds
	}
	// segmentAt returns the segment of key that holds the sample at ts by the records
	// of log logGen. A rewrite in the background can copy a sealed segment to one with
	// a higher identity, so the order of segmentIDs does not tell which samples one
	// holds.
	segmentAt := func(key cesium.ChannelKey, ts telem.TimeStamp) uint64 {
		GinkgoHelper()
		var (
			at   uint64
			made = set.New[uint64]()
		)
		walkLog(logGen, func(r log.Record) {
			switch r := r.(type) {
			case *log.Create:
				if r.Key == key {
					made.Add(r.Segment)
				}
			case *log.Commit:
				if int64(ts) < r.First || int64(ts) > r.Last {
					return
				}
				for _, slot := range r.Slots {
					if made.Contains(slot.Segment) {
						at = slot.Segment
					}
				}
			case *log.Replace:
				if r.Old == at {
					at = r.New
				}
			}
		}, func(int64, int64) {})
		Expect(at).ToNot(BeZero(), "no segment of key %d holds %s", key, ts)
		return at
	}
	// frames returns the frames of log logGen, as framesOf does.
	frames := func() (offsets, ends []int64, kinds [][]string) {
		GinkgoHelper()
		return framesOf(logGen)
	}
	// flipIn changes the byte at off of log g.
	flipIn := func(g uint64, off int64) {
		GinkgoHelper()
		f := MustSucceed(fs.Open(log.Name(g), os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, off))
		b[0] ^= 0xFF
		MustSucceed(f.WriteAt(b, off))
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())
	}
	flip := func(off int64) { GinkgoHelper(); flipIn(logGen, off) }
	// breakFramesOf damages the frame of each nth record of kind in log g of ns,
	// counted from zero, or from the last for an n below zero: the count of its first
	// entry, so no record of it decodes.
	breakFramesOf := func(g uint64, kind string, ns ...int) {
		GinkgoHelper()
		offsets, _, kinds := framesOf(g)
		var at []int64
		for i, k := range kinds {
			if slices.Contains(k, kind) {
				at = append(at, offsets[i])
			}
		}
		for _, n := range ns {
			if n < 0 {
				n += len(at)
			}
			Expect(n).To(And(
				BeNumerically(">=", 0),
				BeNumerically("<", len(at)),
			), "kinds: %v", kinds)
			flipIn(g, at[n]+log.FrameHeaderSize+4)
		}
	}
	breakFrames := func(kind string, ns ...int) {
		GinkgoHelper()
		breakFramesOf(logGen, kind, ns...)
	}
	breakCommits := func(ns ...int) { GinkgoHelper(); breakFrames("Commit", ns...) }
	// breakBetween damages each frame of log 1 from that of the nth Commit to that of
	// the mth, so the frames with no entry that follow each synced one go too, and the
	// damage is one bad frame.
	breakBetween := func(n, m int) {
		GinkgoHelper()
		offsets, _, kinds := frames()
		commit := -1
		for i, k := range kinds {
			if slices.Contains(k, "Commit") {
				commit++
			}
			if commit < n || commit > m {
				continue
			}
			flip(offsets[i] + log.FrameHeaderSize - 1)
			if commit == m {
				return
			}
		}
		Fail(fmt.Sprintf("log 1 has no commit %d: %v", m, kinds))
	}
	// emptied makes a root whose data segment holds one lost commit past a range that a
	// delete took out, so a repair leaves it no pointer. more runs on the database
	// after the delete, when it is not nil.
	emptied := func(ctx context.Context, more func(db *cesium.DB)) {
		GinkgoHelper()
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys[:1], stretch(10, 4))
			commitEach(ctx, db, keys[1:], stretch(10, 2), stretch(12, 2))
			del(ctx, db, keys[1:], 10, 12)
			if more != nil {
				more(db)
			}
		})
		breakCommits(2)
	}
	// breakLast damages the last byte of the first frame with a record of kind in log
	// logGen, so its records decode with a wrong value.
	breakLast := func(kind string) {
		GinkgoHelper()
		_, ends, kinds := frames()
		i := slices.IndexFunc(kinds, func(k []string) bool {
			return slices.Contains(k, kind)
		})
		Expect(i).ToNot(Equal(-1), "kinds: %v", kinds)
		flip(ends[i] - 1)
	}
	BeforeEach(func() {
		fs, capped, logGen, held = xfs.NewMem(), nil, 1, 0
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		units = nil
		dataTypes = testutil.Types(withIndex(idx, data, telem.Int64T)...)
	})

	It("Should report nothing on a healthy root, and write nothing", func(
		ctx SpecContext,
	) {
		write(ctx, []telem.TimeStamp{10, 11, 12})
		before := snapshotFS(fs)
		rep := MustSucceed(repair(ctx, func(cesium.Report) bool {
			Fail("confirm called on a healthy root")
			return false
		}))
		Expect(rep.BadFrames).To(BeEmpty())
		Expect(rep.Repaired).To(BeFalse())
		Expect(snapshotFS(fs)).To(Equal(before))
	})

	It("Should keep a newer head that is not complete when the repair is declined",
		func(ctx SpecContext) {
			write(ctx, []telem.TimeStamp{10, 11, 12})
			// A crash in the write of a head, before its header sector, leaves the head
			// with a zero header sector.
			Expect(
				xfs.WriteFile(fs, checkpoint.Name(2), make([]byte, 4096)),
			).To(Succeed())
			Expect(checkpoint.Read(fs, 2)).Error().
				To(MatchError(checkpoint.ErrIncomplete))
			before := snapshotFS(fs)
			asked := false
			rep := MustSucceed(repair(ctx, func(cesium.Report) bool {
				asked = true
				return false
			}))
			Expect(asked).To(BeTrue())
			Expect(rep.Repaired).To(BeFalse())
			Expect(snapshotFS(fs)).To(Equal(before))
		})

	It("Should refuse a root of the old layout", func(ctx SpecContext) {
		Expect(xfs.WriteFile(MustSucceed(fs.Sub("1")), "meta.json", []byte("{}"))).
			To(Succeed())
		Expect(repair(ctx, yes)).Error().To(MatchError(errors.ErrUnsupported))
	})

	It(
		"Should keep every converted file when it repairs a later commit",
		func(ctx SpecContext) {
			root := oldRootOf("two-writers")
			held := heldBy(ctx, root)
			Expect(oldlayout.Write(fs, root...)).To(Succeed())
			idx, data = 4, 5
			keys = []cesium.ChannelKey{idx, data}
			dataTypes = testutil.Types(withIndex(idx, data, telem.Int64T)...)
			write(
				ctx,
				[]telem.TimeStamp{10},
				[]telem.TimeStamp{11},
				[]telem.TimeStamp{12},
			)
			breakCommits(1)
			Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.Removed).To(BeEmpty())
			Expect(rep.Unrecovered).To(BeEmpty())
			within(ctx, func(db *cesium.DB) {
				Expect(readBytes(ctx, db, keysOf(root))).To(Equal(held))
			})
		},
	)

	It("Should list unnamed old files in number order without moving them",
		func(ctx SpecContext) {
			write(ctx, stretch(10, 1), stretch(11, 1), stretch(12, 1))
			names := []string{"2/2.domain", "2/10.domain", "10/1.domain"}
			files := append(slices.Clone(names), "2/index.domain", "2/counter.domain",
				"2/01.domain", "2/0.domain", "2/65536.domain", "2/2.domain_temp",
				"2/2.domain_swap", "2/2.domain_gc")
			for i, name := range files {
				dir := MustSucceed(fs.Sub(path.Dir(name)))
				Expect(
					xfs.WriteFile(dir, path.Base(name), make([]byte, i)),
				).To(Succeed())
			}
			before := filesOf(fs)
			rep := MustSucceed(repair(ctx, func(cesium.Report) bool {
				Fail("unnamed files alone must not call confirm")
				return false
			}))
			Expect(rep.Repaired).To(BeFalse())
			Expect(filesOf(fs)).To(Equal(before))
			breakCommits(1)
			damaged := filesOf(fs)
			var preview []string
			rep = MustSucceed(repair(ctx, func(r cesium.Report) bool {
				preview = slices.Clone(r.Unnamed)
				return false
			}))
			Expect(rep.Unnamed).To(Equal(names))
			Expect(preview).To(Equal(names))
			Expect(filesOf(fs)).To(Equal(damaged))
			rep = MustSucceed(repair(ctx, yes))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.Unnamed).To(Equal(preview))
			Expect(rep.Unrecovered).To(BeEmpty())
			for i, name := range files {
				Expect(xfs.ReadFile(fs, name)).To(Equal(make([]byte, i)))
			}
		},
	)

	It("Should keep a shared old file off the list while a segment still names it",
		func(ctx SpecContext) {
			const n = 4097
			stamps := make([]telem.TimeStamp, n)
			ptrs := make([]oldlayout.Pointer, n)
			for i := range n {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
				ptrs[i] = oldlayout.Pointer{
					Start: stamps[i], End: stamps[i] + 1,
					File: 1, Offset: uint32(i * 8), Size: 8,
				}
			}
			b := telem.NewSeries(stamps).Data
			Expect(oldlayout.Write(fs, oldlayout.Key{
				Channel: oldlayout.Channel{
					Name:     "time",
					Key:      1,
					IsIndex:  true,
					DataType: telem.TimestampT,
					Version:  3,
				},
				Counter: 1, Pointers: ptrs, Files: map[uint16][]byte{1: b},
			})).To(Succeed())
			idx, data = 4, 5
			keys = []cesium.ChannelKey{idx, data}
			dataTypes = testutil.Types(withIndex(idx, data, telem.Int64T)...)
			watch, taken := watchHeads()
			capped = []cesium.Option{cesium.WithPartSize(telem.Byte), watch}
			logGen = 2
			session(ctx, func(db *cesium.DB) {
				taken.await(logGen)
				_, head := MustSucceed2(checkpoint.Read(fs, logGen))
				Expect(head.Channels[0].Len()).To(BeZero())
				Expect(head.Channels[0].Oldest).NotTo(BeZero())
				Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{1}, nil,
					stamps[0].Range(stamps[n-1]))).To(Succeed())
				commitEach(
					ctx,
					db,
					keys,
					stretch(10, 1),
					stretch(11, 1),
					stretch(12, 1),
				)
			})
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unnamed).To(BeEmpty())
			for range 2 {
				within(ctx, func(db *cesium.DB) {
					Expect(
						readBytes(ctx, db, []cesium.ChannelKey{1})[1],
					).To(Equal(b[len(b)-8:]))
				})
			}
			Expect(xfs.ReadFile(fs, "1/1.domain")).To(Equal(b))
		},
	)

	It("Should report a missing converted clock file and keep the untimed files",
		func(ctx SpecContext) {
			root := oldRootOf("two-writers")
			held := heldBy(ctx, root)
			Expect(oldlayout.Write(fs, root...)).To(Succeed())
			idx, data = 4, 5
			keys = []cesium.ChannelKey{idx, data}
			dataTypes = testutil.Types(withIndex(idx, data, telem.Int64T)...)
			write(ctx, stretch(10, 1), stretch(11, 1), stretch(12, 1))
			breakCommits(1)
			// The first file of the clock times all of the first file of the text
			// and part of the first file of the numbers.
			const missing = "1/1.domain"
			before := filesOf(fs)
			Expect(fs.Remove(missing)).To(Succeed())
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Removed).To(HaveLen(1))
			Expect(rep.Removed[0].Filename()).To(Equal(missing))
			names := make([]string, 0, len(rep.Untimed))
			for _, r := range rep.Untimed {
				names = append(names, r.Filename())
				Expect(r.Samples).To(Equal(int64(10)))
			}
			Expect(names).To(ConsistOf("2/1.domain", "3/1.domain"))
			Expect(rep.Unrecovered).To(BeEmpty())
			Expect(rep.Unnamed).To(Equal([]string{
				"1/5.domain", "3/1.domain", "3/5.domain",
			}))
			within(ctx, func(db *cesium.DB) {
				got := readBytes(ctx, db, keysOf(root))
				Expect(got[1]).To(Equal(held[1][10*8:]))
				Expect(got[2]).To(Equal(held[2][10*4:]))
				Expect(got[3]).To(Equal(held[3][len(before["3/1.domain"]):]))
			})
			for _, name := range names {
				Expect(xfs.ReadFile(fs, name)).To(Equal(before[name]))
			}
		},
	)

	DescribeTable("Should cut converted text again only from intact blocks",
		func(ctx SpecContext, damaged string, active bool) {
			root := oldRootOf("two-writers")
			Expect(oldlayout.Write(fs, root...)).To(Succeed())
			idx, data = 1, 3
			dataTypes = testutil.Types(withIndex(idx, data, telem.StringT)...)
			chs := []cesium.ChannelKey{data}
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			capped = []cesium.Option{cesium.WithInstrumentation(ins)}
			var want []byte
			cut := (4 * telem.SecondTS).Range(5 * telem.SecondTS)
			within(ctx, func(db *cesium.DB) {
				Eventually(counted(logs, roundDone)).Should(Equal(1))
				for _, tr := range []telem.TimeRange{
					telem.TimeStampMin.Range(cut.Start),
					cut.End.Range(telem.TimeStampMax),
				} {
					fr := MustSucceed(db.Read(ctx, tr, data))
					for _, s := range fr.Get(data).Series {
						want = append(want, s.Data...)
					}
				}
				del(ctx, db, chs, 3, 6)
				commitFrames(ctx, db, chs, 3*telem.SecondTS,
					telem.UnaryFrame(data, telem.NewSeriesV("a", "b", "c")))
				Expect(db.DeleteTimeRange(ctx, chs, nil, cut)).To(Succeed())
			})
			breakFrames("Tombstone", 0)
			if !active {
				_, _, kinds := frames()
				var checks []int
				for _, k := range kinds {
					if slices.Contains(k, "Check") {
						checks = append(checks, len(checks))
					}
				}
				Expect(checks).NotTo(BeEmpty())
				breakFrames("Check", checks...)
			}
			if damaged == ".chk" {
				for name := range filesOf(fs) {
					if strings.HasSuffix(name, ".chk") {
						Expect(xfs.WriteFile(fs, name, []byte{1})).To(Succeed())
					}
				}
			} else if damaged != "" {
				b := MustSucceed(xfs.ReadFile(fs, damaged))
				b[len(b)-1] ^= 1
				Expect(xfs.WriteFile(fs, damaged, b)).To(Succeed())
			}
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Removed).To(BeEmpty())
			Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(3)),
				HaveField("Reason", ContainSubstring("refused by the state")),
			)))
			if damaged != "" && active {
				Expect(rep.Skipped).To(ContainElement(SatisfyAll(
					HaveField("Kind", "Tombstone"),
					HaveField("Key", data),
					HaveField("TimeRange", cut),
				)))
				return
			}
			within(ctx, func(db *cesium.DB) {
				Expect(readBytes(ctx, db, chs)[data]).To(Equal(want))
			})
		},
		Entry("when the text and clock pass their checks", "", true),
		Entry("when the stamp block fails its check", "1/1.domain", true),
		Entry("when the text block fails its check", "3/1.domain", true),
		Entry("when the active check file is damaged", ".chk", true),
		Entry("when the check files have no record", ".chk", false),
	)

	It("Should rebuild a lost commit from a bad frame, and apply the frames after it",
		func(ctx SpecContext) {
			write(
				ctx,
				[]telem.TimeStamp{10, 11, 12},
				[]telem.TimeStamp{13, 14, 15},
				[]telem.TimeStamp{16, 17},
			)
			breakCommits(1)
			Expect(open(ctx)).Error().To(MatchError(cesium.ErrCorrupt))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.Generation).To(Equal(uint64(2)))
			Expect(fs.Exists(checkpoint.Name(2))).To(BeTrue())
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.BadFrames[0].Name).To(Equal(log.Name(1) + ".damaged"))
			Expect(rep.Lost).To(BeEmpty())
			Expect(rep.Rebuilt).To(HaveLen(2))
			for _, r := range rep.Rebuilt {
				Expect(r.Samples).To(Equal(int64(3)))
				Expect(r.TimeRange).To(Equal(
					(13 * telem.SecondTS).Range(15*telem.SecondTS + 1),
				))
			}
			Expect(rep.Skipped).To(BeEmpty())
			stamps, values := read(ctx)
			Expect(values).To(Equal([]int64{10, 11, 12, 13, 14, 15, 16, 17}))
			Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14, 15, 16, 17)))
		})

	// Each entry gives the number of samples of each commit. A mark frame between two
	// commits comes only when the log is idle, so two bad frames side by side can read
	// as one. A valid commit between them keeps two.
	DescribeTable("Should rebuild the lost commits of two bad frames",
		func(ctx SpecContext, sizes ...int) {
			batches := make([][]telem.TimeStamp, 0, len(sizes))
			n := 0
			for _, size := range sizes {
				batches = append(batches, stretch(telem.TimeStamp(10+n), size))
				n += size
			}
			write(ctx, batches...)
			breakCommits(1, 3)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(2))
			rebuilt := func(key cesium.ChannelKey, samples int) OmegaMatcher {
				return SatisfyAll(
					HaveField("Key", key),
					HaveField("Samples", int64(samples)),
				)
			}
			Expect(rep.Rebuilt).To(ConsistOf(
				rebuilt(idx, sizes[1]), rebuilt(idx, sizes[3]),
				rebuilt(data, sizes[1]), rebuilt(data, sizes[3]),
			))
			Expect(rep.Skipped).To(BeEmpty())
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Tails).To(BeEmpty())
			want := numbers(10, n)
			expectRead(ctx, seconds(want...), want)
		},
		Entry("in one block", 2, 2, 2, 2, 1),
		Entry("over the ends of blocks", 2, 9000, 600, 600, 600),
	)

	// Each entry gives the offsets of the log at which only the first read is bad, from
	// the offsets of its valid frames and the offset of its bad one.
	DescribeTable("Should repair the same when the first read of a log is bad",
		func(ctx SpecContext, misread func(frames []int64, bad int64) []int64) {
			write(ctx, stretch(10, 3), stretch(13, 2), stretch(15, 1), stretch(16, 2))
			// The next valid frame is more than a block after the start of the bad one.
			// The search for the end of the bad one is then the first to read it again.
			breakBetween(1, 2)
			var want cesium.Report
			MustSucceed(repair(ctx, func(r cesium.Report) bool {
				want = r
				return false
			}))
			Expect(want.BadFrames).To(HaveLen(1))
			offsets, _, _ := frames()
			disk := Intercept(fs)
			fs = disk
			// The option before this one reads the header for the identity.
			capped = []cesium.Option{lateOption(func() cesium.Option {
				for _, at := range misread(offsets, int64(want.BadFrames[0].Offset)) {
					disk.Add(badRead(log.Name(1), at, flipByte))
				}
				return cesium.WithLogFileSize(minLogFileSize)
			})}
			rep := MustSucceed(repair(ctx, func(r cesium.Report) bool {
				Expect(r).To(Equal(want))
				return true
			}))
			Expect(rep.Repaired).To(BeTrue())
			capped = nil
			expectRead(ctx, seconds(numbers(10, 8)...), numbers(10, 8))
		},
		Entry("in both copies of its header", func([]int64, int64) []int64 {
			return []int64{0, log.HeaderCopy}
		}),
		// A repair that does not read the frame again never ends.
		Entry("in a frame before the bad one", SpecTimeout(time.Minute), func(
			frames []int64,
			_ int64,
		) []int64 {
			return frames[:1]
		}),
		Entry("in each frame after the bad one", func(
			frames []int64,
			bad int64,
		) []int64 {
			return slices.DeleteFunc(frames, func(at int64) bool { return at < bad })
		}),
	)

	It("Should keep each valid frame that is larger than a window of reads", func(
		ctx SpecContext,
	) {
		more := make([]cesium.ChannelKey, 4500)
		for i := range more {
			more[i] = GenerateChannelKey()
		}
		session(ctx, func(db *cesium.DB) {
			commitEach(
				ctx,
				db,
				slices.Concat(keys, more),
				stretch(10, 2),
				stretch(12, 2),
				stretch(14, 1),
			)
		}, more...)
		offsets, ends, kinds := frames()
		commits := 0
		for i := range offsets {
			if slices.Contains(kinds[i], "Commit") {
				Expect(ends[i] - offsets[i]).To(BeNumerically(">", 16*log.BlockSize))
				commits++
			}
		}
		Expect(commits).To(Equal(3))
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.BadFrames).To(HaveLen(1))
		Expect(rep.Rebuilt).To(HaveLen(len(keys) + len(more)))
		expectRead(ctx, seconds(numbers(10, 5)...), numbers(10, 5))
	})

	It("Should rebuild a lost commit of a variable-density channel by the lengths of "+
		"its samples", func(ctx SpecContext) {
		text := GenerateChannelKey()
		chs := []cesium.ChannelKey{idx, text}
		// words returns a word of s letters for each of seconds.
		words := func(seconds ...telem.TimeStamp) []string {
			out := make([]string, len(seconds))
			for i, s := range seconds {
				out[i] = strings.Repeat("w", int(s))
			}
			return out
		}
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		dataTypes[idx] = telem.TimestampT
		dataTypes[text] = telem.StringT
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    dataTypes,
			Clock:    idx,
			Channels: chs,
			Start:    10 * telem.SecondTS,
		}))
		for _, b := range [][]telem.TimeStamp{{10, 11}, {12, 13, 14}, {15}} {
			// NewSeriesSecondsTSV scales b in place, so the words come first.
			values := telem.NewSeries(words(b...))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(chs, []telem.Series{
				telem.NewSeriesSecondsTSV(b...),
				values,
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
		}
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Rebuilt).To(HaveExactElements(
			HaveField("Samples", int64(3)),
			HaveField("Samples", int64(3)),
		))
		Expect(rep.Skipped).To(BeEmpty())
		db = MustSucceed(open(ctx))
		stop = StartRun(db.Run)
		f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, text))
		want := words(10, 11, 12, 13, 14, 15)
		got := make([]string, 0, len(want))
		for _, s := range f.Get(text).Series {
			got = append(got, s.Unmarshal[string]()...)
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(got).To(Equal(want))
	})

	DescribeTable("Should rebuild a lost commit of video", func(
		ctx SpecContext,
		lost int,
		want int64,
	) {
		video := GenerateChannelKey()
		chs := []cesium.ChannelKey{idx, video}
		var frames []videoFrame
		session(ctx, func(db *cesium.DB) {
			dataTypes[idx], dataTypes[video] = telem.TimestampT, telem.VideoT
			batches := make([]cesium.Frame, 4)
			for i := range batches {
				batch := make([]videoFrame, 5)
				seconds := make([]telem.TimeStamp, len(batch))
				for j := range batch {
					n := len(frames) + j
					batch[j] = videoFrame{n: n, key: n%7 == 0}
					seconds[j] = telem.TimeStamp(10 + n)
				}
				frames = append(frames, batch...)
				batches[i] = telem.MultiFrame(chs, []telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					{DataType: telem.VideoT, Data: encodeVideo(20_000, batch...)},
				})
			}
			commitFrames(ctx, db, chs, 10*telem.SecondTS, batches...)
		})
		breakCommits(lost)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(rep.Skipped).To(BeEmpty())
		Expect(rep.Rebuilt).To(HaveExactElements(
			HaveField("Samples", want), HaveField("Samples", want),
		))
		var got []videoFrame
		for _, s := range readKeys(ctx, video).Get(video).Series {
			more, _ := decodeVideo(s.Data)
			got = append(got, more...)
		}
		Expect(got).To(Equal(frames))
		Expect(videoFiles(fs, video)).To(Equal([][]videoFrame{frames}))
	},
		Entry("with its Create", 0, int64(5)),
		Entry("between two others", 1, int64(5)),
	)

	It("Should cut a rebuilt range again for a later delete whose cut names its lost "+
		"alignment", func(ctx SpecContext) {
		session(ctx, func(db *cesium.DB) {
			commitEach(
				ctx,
				db,
				keys,
				[]telem.TimeStamp{10, 11, 12},
				[]telem.TimeStamp{13, 14, 15},
				[]telem.TimeStamp{16, 17},
			)
			del(ctx, db, keys, 14, 17)
		})
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Skipped).To(BeEmpty())
		stamps, values := read(ctx)
		Expect(values).To(Equal([]int64{10, 11, 12, 13, 17}))
		Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 17)))
	})

	It("Should align a later commit of data against stored stamps again from its "+
		"first stamp, when the stamps were in the bad frame", func(ctx SpecContext) {
		session(ctx, func(db *cesium.DB) {
			commitEach(
				ctx,
				db,
				[]cesium.ChannelKey{idx},
				[]telem.TimeStamp{10, 11, 12},
				[]telem.TimeStamp{13, 14, 15},
				[]telem.TimeStamp{16},
			)
			commitEach(
				ctx,
				db,
				[]cesium.ChannelKey{data},
				[]telem.TimeStamp{13, 14, 15},
			)
		})
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Rebuilt).To(HaveLen(1))
		Expect(rep.Skipped).To(BeEmpty())
		stamps, values := read(ctx)
		Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14, 15, 16)))
		Expect(values).To(Equal([]int64{13, 14, 15}))
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		del(ctx, db, []cesium.ChannelKey{data}, 14, 15)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		_, values = read(ctx)
		Expect(values).To(Equal([]int64{13, 15}))
	})

	// Each entry loses four stamps of the clock, a delete of the two in the middle, and
	// new stamps in their place, whose file is gone. A later commit of data names the
	// new ones, and one of the clock ends the range of the four.
	DescribeTable(
		"Should skip a later commit of data on stored stamps that no file holds, when "+
			"the repair rebuilds other stamps around them",
		func(ctx SpecContext, stamps ...telem.TimeStamp) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys[:1], []telem.TimeStamp{5},
					[]telem.TimeStamp{10, 19, 20, 30})
				del(ctx, db, keys[:1], 15, 25)
				w := live(ctx, db, 40, idx)
				b := behind(ctx, db, stamps[0], idx)
				// frame turns its seconds into stamps in place.
				step(ctx, b, keys[:1], slices.Clone(stamps)...)
				Expect(b.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], stamps)
				step(ctx, w, keys[:1], 40)
				Expect(w.Close(ctx)).To(Succeed())
			})
			clocks := segmentIDs(idx)
			Expect(clocks).To(HaveLen(2))
			Expect(fs.Remove(segmentPath(idx, clocks[1]))).To(Succeed())
			breakBetween(1, 2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Samples", BeEquivalentTo(4)),
			)))
			Expect(rep.Skipped).To(ContainElement(SatisfyAll(
				HaveField("Kind", "Commit"),
				HaveField("TimeRange", (stamps[0]*telem.SecondTS).Range(
					stamps[len(stamps)-1]*telem.SecondTS+1,
				)),
			)))
			got, values := read(ctx)
			Expect(got).To(Equal(seconds(5, 10, 19, 20, 30, 40)))
			Expect(values).To(BeEmpty())
		},
		Entry("with another first stamp", telem.TimeStamp(18), telem.TimeStamp(20)),
		Entry("with another last stamp", telem.TimeStamp(19), telem.TimeStamp(22)),
		Entry("with more stamps", telem.TimeStamp(19), telem.TimeStamp(21),
			telem.TimeStamp(22), telem.TimeStamp(23)),
	)

	It("Should place a segment that a lost Create made and a later Commit names, by "+
		"its type and clock, when it holds a full block", func(ctx SpecContext) {
		first := make([]telem.TimeStamp, 9000)
		for i := range first {
			first[i] = telem.TimeStamp(10 + i)
		}
		write(ctx, first, []telem.TimeStamp{9010, 9011}, []telem.TimeStamp{9012})
		breakCommits(0)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(rep.Skipped).To(BeEmpty())
		Expect(rep.Rebuilt).To(HaveLen(2))
		for _, r := range rep.Rebuilt {
			Expect(r.Samples).To(BeNumerically(">", 8192))
		}
		stamps, values := read(ctx)
		Expect(values).To(HaveLen(9003))
		Expect(values[:3]).To(Equal([]int64{10, 11, 12}))
		Expect(stamps[9002]).To(Equal(seconds(9012)[0]))
	})

	// word returns the string sample at second s.
	word := func(s telem.TimeStamp) string { return strings.Repeat("w", int(s)) }

	It(
		"Should place the segments that a lost Create made and that hold no full "+
			"block, by the checksums of the first later Commit",
		func(ctx SpecContext) {
			text := GenerateChannelKey()
			chs := []cesium.ChannelKey{idx, data, text}
			session(ctx, func(db *cesium.DB) {
				dataTypes[text] = telem.StringT
				batches := [][]telem.TimeStamp{{10, 11, 12}, {13, 14}, {15}}
				frames := make([]cesium.Frame, len(batches))
				for j, b := range batches {
					// frame turns the seconds of b into stamps in place.
					words := make([]string, len(b))
					for i, s := range b {
						words[i] = word(s)
					}
					frames[j] = frame(chs, b...)
					frames[j].SetRawSeriesAt(2, telem.NewSeries(words))
				}
				commitFrames(ctx, db, chs, 10*telem.SecondTS, frames...)
			})
			breakCommits(0)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unrecovered).To(BeEmpty())
			Expect(rep.Skipped).To(BeEmpty())
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Rebuilt).To(HaveLen(3))
			Expect(rep.Rebuilt).To(HaveEach(HaveField("Samples", BeEquivalentTo(3))))
			f := readKeys(ctx, chs...)
			Expect(samplesOf(f, idx)).To(Equal(seconds(10, 11, 12, 13, 14, 15)))
			Expect(samplesOf(f, data)).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
			got := make([][]string, 0, 3)
			for _, ser := range f.Get(text).Series {
				got = append(got, ser.Unmarshal[string]())
			}
			Expect(slices.Concat(got...)).To(Equal([]string{
				word(10), word(11), word(12), word(13), word(14), word(15),
			}))
		},
	)

	It("Should give a segment whose Create is lost the unknown unit, and list its "+
		"channel once", func(ctx SpecContext) {
		units = map[cesium.ChannelKey]uint16{data: 7}
		write(ctx, stretch(10, 3), stretch(13, 2), stretch(15, 1))
		breakCommits(0)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(rep.LostUnits).To(Equal([]cesium.ChannelKey{data}))
		session(ctx, func(db *cesium.DB) {
			f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
			Expect(samplesOf(f, data)).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
			Expect(
				f.Get(data).Series,
			).To(HaveEach(HaveField("Unit", telem.UnknownUnit)))
			Expect(f.Get(idx).Series).To(HaveEach(HaveField("Unit", BeZero())))
			commitFrames(ctx, db, keys, 20*telem.SecondTS, frame(keys, 20, 21))
			later := (20 * telem.SecondTS).Range(22 * telem.SecondTS)
			after := MustSucceed(db.Read(ctx, later, data))
			Expect(samplesOf(after, data)).To(Equal([]int64{20, 21}))
			Expect(after.Get(data).Series).To(HaveEach(HaveField("Unit", uint16(7))))
		})
	})

	It("Should keep the unit of a segment that lost only a commit", func(
		ctx SpecContext,
	) {
		units = map[cesium.ChannelKey]uint16{data: 7}
		write(ctx, stretch(10, 3), stretch(13, 2), stretch(15, 1))
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Rebuilt).To(HaveLen(2))
		Expect(rep.LostUnits).To(BeEmpty())
		f := readKeys(ctx, data)
		Expect(samplesOf(f, data)).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
		Expect(f.Get(data).Series).To(HaveEach(HaveField("Unit", uint16(7))))
	})

	// unknown creates a segment of a format version that no Core knows.
	unknown := &log.Create{Segment: 1 << 40, Key: data, Clock: idx, Version: 1 << 15}
	// expectNothing expects a repair to fail with an error that each of is matches,
	// with no question and no change of a file.
	expectNothing := func(ctx context.Context, is ...types.GomegaMatcher) {
		GinkgoHelper()
		before := snapshotFS(fs)
		Expect(repair(ctx, func(cesium.Report) bool {
			defer GinkgoRecover()
			Fail("the repair asked")
			return true
		})).Error().To(And(is...))
		Expect(snapshotFS(fs)).To(Equal(before))
	}
	expectUnknown := func(ctx context.Context) {
		GinkgoHelper()
		expectNothing(ctx, beMarked(log.ErrUnknown),
			Not(beMarked(cesium.ErrRecordRefused)))
	}
	// before puts r before a record.
	before := func(r log.Record) func(log.Record) []log.Record {
		return func(next log.Record) []log.Record { return []log.Record{r, next} }
	}
	// slotOf changes the slot of a Commit in the one segment of key.
	slotOf := func(
		key *cesium.ChannelKey,
		change func(*log.Slot),
	) func(log.Record) []log.Record {
		return func(r log.Record) []log.Record {
			GinkgoHelper()
			commit, ok := r.(*log.Commit)
			Expect(ok).To(BeTrue())
			slots := commit.Slots
			i := slices.IndexFunc(slots, func(s log.Slot) bool {
				return s.Segment == segmentIDs(*key)[0]
			})
			Expect(i).To(BeNumerically(">=", 0))
			change(&slots[i])
			return []log.Record{r}
		}
	}

	It("Should skip a Seal that the state refuses, and keep every sample",
		func(ctx SpecContext) {
			write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12},
				[]telem.TimeStamp{13})
			testutil.AppendRefusedSeal(fs)
			before := snapshotFS(fs)
			Expect(open(ctx)).Error().To(beMarked(cesium.ErrRecordRefused))
			rep := MustSucceed(repair(ctx, func(cesium.Report) bool { return false }))
			Expect(rep.Refused).To(BeTrue())
			Expect(rep.Repaired).To(BeFalse())
			Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
				HaveField("Kind", "Seal"),
				HaveField("Reason", ContainSubstring("which no create made")),
			)))
			Expect(snapshotFS(fs)).To(Equal(before))
			Expect(MustSucceed(repair(ctx, yes)).Repaired).To(BeTrue())
			expectRead(ctx, seconds(10, 11, 12, 13), []int64{10, 11, 12, 13})
			write(ctx, []telem.TimeStamp{14})
			expectRead(ctx, seconds(10, 11, 12, 13, 14), []int64{10, 11, 12, 13, 14})
			Expect(MustSucceed(repair(ctx, yes))).To(BeZero())
		},
	)

	// countOf counts the records of log 1 for which is returns true.
	countOf := func(is func(log.Record) bool) (n int) {
		GinkgoHelper()
		walkLog(1, func(r log.Record) {
			if is(r) {
				n++
			}
		}, func(int64, int64) {})
		return n
	}
	createsData := func(r log.Record) bool {
		c, ok := r.(*log.Create)
		return ok && c.Key == data
	}
	// changeSeal passes the Seal of segment id in log 1 through change.
	changeSeal := func(id uint64, change func(log.Seal) []log.Record) {
		GinkgoHelper()
		testutil.ChangeLog(fs, 1, func(r log.Record) []log.Record {
			if s, ok := r.(*log.Seal); ok && s.Segment == id {
				return change(*s)
			}
			return []log.Record{r}
		})
	}
	again := func(s log.Seal) []log.Record { return []log.Record{&s, &s} }
	longer := func(s log.Seal) []log.Record { s.Length++; return []log.Record{&s} }

	DescribeTable("Should keep every sample when it skips a Seal that a later Create "+
		"and Commits of the channel follow",
		func(ctx SpecContext, change func(log.Seal) []log.Record, reason string) {
			// The first commit fills a segment. The second segment stays open.
			capped = []cesium.Option{cesium.WithFileSizeCap(24 * telem.Byte)}
			write(ctx, []telem.TimeStamp{10, 11, 12}, []telem.TimeStamp{13},
				[]telem.TimeStamp{14})
			Expect(countOf(createsData)).To(Equal(2))
			for _, key := range keys {
				changeSeal(segmentIDs(key)[0], change)
			}
			Expect(open(ctx)).Error().To(beMarked(cesium.ErrRecordRefused))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(HaveLen(2))
			Expect(rep.Skipped).To(HaveEach(SatisfyAll(
				HaveField("Kind", "Seal"),
				HaveField("Reason", ContainSubstring(reason)),
			)))
			expectRead(ctx, seconds(10, 11, 12, 13, 14), []int64{10, 11, 12, 13, 14})
			write(ctx, []telem.TimeStamp{15}, []telem.TimeStamp{16})
			expectRead(ctx, seconds(10, 11, 12, 13, 14, 15, 16),
				[]int64{10, 11, 12, 13, 14, 15, 16})
			Expect(MustSucceed(repair(ctx, yes))).To(BeZero())
		},
		Entry("a second Seal", again, "which is sealed"),
		Entry("a Seal of another length", longer, "not its committed"),
	)

	Describe("of a segment that one log compacted twice", func() {
		// first is the first segment of the data.
		var first uint64
		BeforeEach(func(ctx SpecContext) {
			capped = []cesium.Option{
				cesium.WithFileSizeCap(2*extra + 64),
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.25}),
			}
			session(ctx, func(db *cesium.DB) {
				commitFrames(ctx, db, keys, 10*telem.SecondTS,
					frameAt(keys, append(dense(10, 11), dense(12, 13)...)))
				first = segmentIDs(data)[0]
				// compact deletes the second at of chs, and waits for the copy of each
				// file.
				compact := func(at telem.TimeStamp, chs ...cesium.ChannelKey) {
					GinkgoHelper()
					old := make([]uint64, 0, len(chs))
					for _, key := range chs {
						old = append(old, segmentIDs(key)...)
					}
					Expect(old).To(HaveLen(len(chs)))
					del(ctx, db, chs, at, at+1)
					for i, key := range chs {
						Eventually(func() []uint64 { return segmentIDs(key) }).
							Should(SatisfyAll(HaveLen(1), Not(ContainElement(old[i]))))
					}
				}
				// The second delete cuts the copy that the first one left of the data,
				// and takes its stamps out of the clock file.
				compact(10, data)
				compact(12, idx, data)
			})
			Expect(countOf(createsData)).To(Equal(3))
		})

		DescribeTable("Should keep every sample when it skips a Seal",
			func(ctx SpecContext, refuse func()) {
				refuse()
				Expect(open(ctx)).Error().To(beMarked(cesium.ErrRecordRefused))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Skipped).To(HaveExactElements(HaveField("Kind", "Seal")))
				Expect(rep.Unrecovered).To(BeEmpty())
				expectRead(ctx, append(dense(10, 11), seconds(13)...), []int64{11, 13})
			},
			Entry("after the copies", func() { testutil.AppendRefusedSeal(fs) }),
			Entry("before the copies", func() { changeSeal(first, again) }),
		)

		It("Should offer nothing when the copy needs the Seal", func(ctx SpecContext) {
			changeSeal(first, longer)
			expectNothing(ctx, beMarked(state.ErrRefused),
				MatchError(ContainSubstring("a repair cannot skip the Replace")))
		})
	})

	// A later Commit of a segment takes the bytes after its length.
	DescribeTable(
		"Should offer nothing for a refused record that is no Seal",
		func(
			ctx SpecContext,
			change func(log.Record) []log.Record,
			kind, reason string,
		) {
			write(ctx, []telem.TimeStamp{10}, []telem.TimeStamp{11},
				[]telem.TimeStamp{12}, []telem.TimeStamp{13})
			commits := 0
			testutil.ChangeLog(fs, 1, func(r log.Record) []log.Record {
				if _, ok := r.(*log.Commit); ok {
					if commits++; commits == 2 {
						return change(r)
					}
				}
				return []log.Record{r}
			})
			Expect(open(ctx)).Error().To(beMarked(cesium.ErrRecordRefused))
			expectNothing(ctx, beMarked(state.ErrRefused),
				MatchError(ContainSubstring("a repair cannot skip the "+kind)),
				MatchError(ContainSubstring(reason)))
		},
		Entry("a Commit whose clock slot ends too low",
			slotOf(&idx, func(s *log.Slot) { s.Length = 1 }), "Commit", "not above"),
		Entry("a Commit whose data slot ends too low",
			slotOf(&data, func(s *log.Slot) { s.Length = 1 }), "Commit", "not above"),
		Entry("a Commit whose data slot names a segment that no Create made",
			slotOf(&data, func(s *log.Slot) { s.Segment = 1 << 40 }), "Commit",
			"which no create made"),
		Entry(
			"a Create",
			before(&log.Create{Segment: 1 << 40, Key: 1, Clock: 1, Version: 1}),
			"Create",
			"not from 1 to below the limit",
		),
		Entry("a Tombstone", before(&log.Tombstone{Key: 1, Start: 9, End: 3}),
			"Tombstone", "which holds no segment"),
		Entry(
			"a Replace",
			before(&log.Replace{Old: 1 << 40, New: 1<<40 + 1, Length: 8}),
			"Replace",
			"which is not sealed",
		),
		Entry("a Kept", before(&log.Kept{Segment: 1 << 40}), "Kept",
			"which is not sealed"),
		Entry("a Check", before(&log.Check{Segment: 1 << 40, Key: 1}), "Check",
			"which no create made"),
		Entry("a Reserve", before(&log.Reserve{Segments: 1, Alignments: 1}), "Reserve",
			"below"),
	)

	DescribeTable(
		"Should offer nothing for a segment of a format version that it does "+
			"not know, and change no file",
		func(ctx SpecContext, refused bool, opens types.GomegaMatcher) {
			write(ctx, []telem.TimeStamp{10, 11})
			if refused {
				testutil.AppendRefusedSeal(fs)
			}
			testutil.AppendRecord(fs, 1, unknown)
			before := snapshotFS(fs)
			Expect(open(ctx)).Error().To(opens)
			Expect(snapshotFS(fs)).To(Equal(before))
			expectUnknown(ctx)
		},
		Entry("alone", false,
			And(beMarked(log.ErrUnknown), Not(beMarked(cesium.ErrRecordRefused)))),
		Entry("after a record that the state refuses", true,
			beMarked(cesium.ErrRecordRefused)),
	)

	It("Should set aside the segments that a lost Create made when no later record "+
		"names them", func(ctx SpecContext) {
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12})
			commitOn(ctx, db, GenerateChannelKey(), func(s telem.TimeStamp) bool {
				return s > 2
			})
		})
		breakCommits(0)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Unrecovered).To(HaveLen(2))
		for _, f := range rep.Unrecovered {
			Expect(f.Reason).To(Equal("no record names it"))
			Expect(MustSucceed(fs.Exists(f.Name))).To(BeTrue())
		}
		Expect(rep.Skipped).To(BeEmpty())
		stamps, values := read(ctx)
		Expect(stamps).To(BeEmpty())
		Expect(values).To(BeEmpty())
	})

	It(
		"Should set aside a damaged segment that a lost Create made, and apply the "+
			"later Commits to the other channels",
		func(ctx SpecContext) {
			write(ctx, []telem.TimeStamp{10, 11, 12}, []telem.TimeStamp{13, 14},
				[]telem.TimeStamp{15})
			flipSegment(data, 4)
			breakCommits(0)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unrecovered).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Reason", "no candidate passes a block"),
			)))
			Expect(rep.Skipped).To(HaveLen(2))
			Expect(rep.Skipped).To(HaveEach(SatisfyAll(
				HaveField("Kind", "Commit"),
				HaveField("Reason", ContainSubstring("which no create made")),
			)))
			Expect(rep.Unplaced).To(BeEmpty())
			stamps, values := read(ctx)
			Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14, 15)))
			Expect(values).To(BeEmpty())
		},
	)

	It("Should keep a segment file that a repair set aside when a delete drops its "+
		"key", func(ctx SpecContext) {
		write(ctx, []telem.TimeStamp{10, 11, 12}, []telem.TimeStamp{13, 14})
		flipSegment(idx, 4)
		flipSegment(data, 4)
		breakCommits(0)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Unrecovered).To(HaveLen(2))
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		Expect(db.Delete(keys)).To(Succeed())
		for _, f := range rep.Unrecovered {
			Eventually(func() []string { return entryNames(fs, path.Dir(f.Name)) }).
				WithTimeout(10 * time.Second).
				Should(ConsistOf(path.Base(f.Name)))
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	})

	// extraFile is a file that no record names, in a root with a lost commit.
	type extraFile struct {
		name    func() string
		content []byte
		// suffix is what the repair adds to the name when it sets the file aside.
		suffix string
		// listed is true when the report lists the file as unrecovered.
		listed bool
	}
	DescribeTable(
		"Should rebuild the lost commit, set its damaged log aside, and keep "+
			"the bytes of",
		func(ctx SpecContext, x extraFile) {
			name := x.name()
			write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
				[]telem.TimeStamp{14})
			Expect(xfs.WriteFile(fs, name, x.content)).To(Succeed())
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.BadFrames[0].Name).To(Equal(log.Name(1) + ".damaged"))
			Expect(MustSucceed(fs.Exists(log.Name(1) + ".damaged"))).To(BeTrue())
			var unrecovered []cesium.RepairFile
			if x.listed {
				unrecovered = []cesium.RepairFile{{
					Key:     data,
					Segment: 0xff,
					Bytes:   telem.Size(len(x.content)),
					Reason:  "no record names it",
					Name:    name + x.suffix,
				}}
			}
			Expect(rep.Unrecovered).To(ConsistOf(unrecovered))
			Expect(MustSucceed(fs.Exists(name))).To(Equal(x.suffix == ""))
			Expect(xfs.ReadFile(fs, name+x.suffix)).To(Equal(x.content))
			Expect(MustSucceed(fs.Exists(name + x.suffix + ".1"))).To(BeFalse())
			expectRead(ctx, seconds(10, 11, 12, 13, 14), []int64{10, 11, 12, 13, 14})
		},
		Entry("a segment file that no record names, which it sets aside", extraFile{
			name:    func() string { return segmentPath(data, 0xff) },
			content: make([]byte, 70),
			suffix:  ".unrecovered",
			listed:  true,
		}),
		Entry("a segment file that an earlier repair set aside", extraFile{
			name:    func() string { return segmentPath(data, 0xff) + ".unrecovered" },
			content: make([]byte, 70),
			listed:  true,
		}),
		Entry("an undone head above the newest log", extraFile{
			name: func() string {
				return checkpoint.Name(9) + ".00000000000000ab.undone"
			},
			content: []byte("undone"),
		}),
	)

	It("Should bury a sealed segment with no pointer that a head names, and list it",
		func(ctx SpecContext) {
			session(ctx, func(*cesium.DB) {})
			h, snap := MustSucceed2(checkpoint.Read(fs, 1))
			snap.Limits.Segments = max(snap.Limits.Segments, 8)
			snap.Channels = append(snap.Channels, state.NewChannel(data, state.Segment{
				ID:       7,
				Clock:    idx,
				Version:  1,
				DataType: uint8(telem.DataTypeCodeInt64),
				Sealed:   true,
			}))
			Expect(fs.Remove(checkpoint.Name(1))).To(Succeed())
			Expect(checkpoint.Write(fs, h.DB, 1, snap)).To(Succeed())
			Expect(open(ctx)).Error().To(MatchError(ContainSubstring(
				"sealed with no pointer",
			)))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(BeEmpty())
			Expect(
				rep.Buried,
			).To(Equal([]cesium.RepairSegment{{Key: data, Segment: 7}}))
			Expect(rep.Repaired).To(BeTrue())
			stamps, values := read(ctx)
			Expect(stamps).To(BeEmpty())
			Expect(values).To(BeEmpty())
		})

	It("Should make a database with a new identity and set aside each segment file of "+
		"a root whose heads and logs are lost, and write nothing when declined",
		func(ctx SpecContext) {
			write(ctx, []telem.TimeStamp{10, 11, 12})
			old, _ := MustSucceed2(cesium.RootIdentity(fs))
			for _, info := range MustSucceed(fs.List("")) {
				if ext := path.Ext(info.Name()); ext == ".head" || ext == ".log" {
					Expect(fs.Remove(info.Name())).To(Succeed())
				}
			}
			part := checkpoint.PartName(3)
			Expect(xfs.WriteFile(fs, part, []byte("records"))).To(Succeed())
			before := snapshotFS(fs)
			var segs []string
			for name := range before {
				if path.Ext(name) == ".seg" {
					segs = append(segs, name)
				}
			}
			Expect(segs).ToNot(BeEmpty())
			Expect(open(ctx)).Error().To(And(
				MatchError(cesium.ErrCorrupt),
				beMarked(cesium.ErrHeadsLost),
			))
			var stored []uint64
			capped = []cesium.Option{
				// The random source of the first create draws the old identity again.
				cesium.WithRandom(rand.NewPCG(3, 4)),
				cesium.WithIdentityStore(func(id uint64) error {
					stored = append(stored, id)
					return nil
				}),
			}
			var listed cesium.Report
			rep := MustSucceed(repair(ctx, func(rep cesium.Report) bool {
				listed = rep
				return false
			}))
			Expect(rep.Repaired).To(BeFalse())
			Expect(snapshotFS(fs)).To(Equal(before))
			Expect(stored).To(BeEmpty())
			Expect(listed.Unrecovered).To(HaveLen(len(segs)))
			Expect(listed.Unrecovered).To(HaveEach(HaveField(
				"Reason",
				"the heads and logs of its database are lost",
			)))
			Expect(listed.BadParts).To(Equal([]cesium.BadPart{{
				ID:     3,
				Reason: "the heads and logs of its database are lost",
			}}))
			rep = MustSucceed(repair(ctx, yes))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.Generation).To(Equal(uint64(1)))
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).ToNot(BeElementOf(uint64(0), old))
			after := snapshotFS(fs)
			for _, name := range segs {
				Expect(after).ToNot(HaveKey(name))
				Expect(after).To(HaveKeyWithValue(name+".unrecovered", before[name]))
			}
			Expect(cesium.RootIdentity(fs)).To(Equal(stored[0]))
			Expect(after).ToNot(HaveKey(part))
			Expect(after).To(HaveKeyWithValue(part+".damaged", "records"))
			within(ctx, func(*cesium.DB) {})
			Expect(snapshotFS(fs)).To(HaveKey(segs[0] + ".unrecovered"))
			Expect(snapshotFS(fs)).To(HaveKey(part + ".damaged"))
			Expect(repair(ctx, func(cesium.Report) bool {
				Fail("a repair of a root that opens asks")
				return false
			})).To(HaveField("Repaired", BeFalse()))
		})

	// claim zeros log 1 from the frame of its first Commit on, and puts a mark at the
	// next block, jump entries after the first entry of that frame. It returns that
	// entry.
	claim := func(ctx context.Context, jump uint64) uint64 {
		GinkgoHelper()
		write(ctx, []telem.TimeStamp{10}, []telem.TimeStamp{11}, []telem.TimeStamp{12})
		offsets, _, kinds := frames()
		i := slices.IndexFunc(kinds, func(k []string) bool {
			return slices.Contains(k, "Commit")
		})
		Expect(i).To(BeNumerically(">=", 0))
		db, end := logDB(), offsets[i]
		b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
		sequence := MustSucceed(log.DecodeFrame(b[end:], db, 1, uint64(end))).Sequence
		at := (end + log.BlockSize) &^ (log.BlockSize - 1)
		clear(b[end:])
		mark := log.Frame{Sequence: sequence + jump}
		copy(b[at:], mark.Append(nil, db, 1, uint64(at)))
		Expect(xfs.WriteFile(fs, log.Name(1), b)).To(Succeed())
		return sequence
	}

	DescribeTable(
		"Should name the entries of a bad frame that do not decode by its range alone",
		func(ctx SpecContext, jump uint64) {
			sequence := claim(ctx, jump)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(ConsistOf(And(
				HaveField("FirstSequence", sequence),
				HaveField("LastSequence", sequence+jump-1),
			)))
			Expect(rep.Lost).To(BeEmpty())
		},
		Entry("when the next frame is a million entries later", uint64(1<<20)),
		Entry("when the next frame is 2^40 entries later", uint64(1<<40)),
	)

	// damaged commits three batches and damages the frame of the second Commit.
	damaged := func(ctx context.Context) {
		GinkgoHelper()
		write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
			[]telem.TimeStamp{14})
		breakCommits(1)
	}

	// crashSwitch leaves the root as a crash in the switch to log 2 does, before head
	// 2: head 1, both logs, and the prepared log 3 stay. before and after are the
	// batches on each side of the switch.
	crashSwitch := func(
		ctx context.Context,
		before [][]telem.TimeStamp,
		after ...[]telem.TimeStamp,
	) {
		GinkgoHelper()
		older := make(map[string][]byte)
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys, before...)
			commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
			for _, name := range []string{checkpoint.Name(1), log.Name(1)} {
				older[name] = MustSucceed(xfs.ReadFile(fs, name))
			}
			if len(after) > 0 {
				commitEach(ctx, db, keys, after...)
			}
		})
		for name, b := range older {
			Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
		}
		Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
	}

	It("Should keep the bytes of a damaged log above the newest head, and open after "+
		"the repair", func(ctx SpecContext) {
		crashSwitch(ctx, [][]telem.TimeStamp{{10}}, []telem.TimeStamp{20},
			[]telem.TimeStamp{21}, []telem.TimeStamp{22})
		offsets, _, kinds := framesOf(2)
		first := slices.IndexFunc(kinds, func(k []string) bool { return len(k) > 0 })
		Expect(first).ToNot(Equal(-1))
		flipIn(2, offsets[first]+log.FrameHeaderSize-1)
		b := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.BadFrames).ToNot(BeEmpty())
		Expect(rep.BadFrames).To(HaveEach(HaveField("Generation", uint64(2))))
		aside := slices.DeleteFunc(entryNames(fs, ""), func(name string) bool {
			return !strings.HasPrefix(name, log.Name(2)) || name == log.Name(2)
		})
		Expect(aside).To(HaveLen(1))
		Expect(bytes.Equal(MustSucceed(xfs.ReadFile(fs, aside[0])), b)).To(BeTrue(),
			"the set-aside log 2 must hold every byte of the damaged log")
		within(ctx, func(*cesium.DB) {})
	})

	DescribeTable(
		"Should write over a log that a switch prepared and never used, with the "+
			"report of a root without it",
		func(ctx SpecContext, prepared func(context.Context) uint64) {
			g := prepared(ctx)
			b := MustSucceed(xfs.ReadFile(fs, log.Name(g)))
			Expect(b[log.FramesStart:]).To(Equal(make([]byte, len(b)-log.FramesStart)))
			disk, without := fs, xfs.NewMem()
			Expect(xfs.CopyDir(disk, without, "")).To(Succeed())
			fs = without
			Expect(fs.Remove(log.Name(g))).To(Succeed())
			want := MustSucceed(repair(ctx, yes))
			Expect(want.Repaired).To(BeTrue())
			stamps, values := read(ctx)
			fs = disk
			Expect(repair(ctx, yes)).To(Equal(want))
			Expect(fs.Exists(checkpoint.Name(g))).To(BeTrue())
			expectRead(ctx, stamps, values)
		},
		Entry("when it holds only zeros", func(ctx context.Context) uint64 {
			damaged(ctx)
			return 2
		}),
		Entry("when its headers fail their checks", func(ctx context.Context) uint64 {
			damaged(ctx)
			f := MustSucceed(fs.Open(log.Name(2), os.O_RDWR))
			torn := slices.Repeat([]byte{0xa5}, log.HeaderSize/2)
			MustSucceed(f.WriteAt(torn, 0))
			MustSucceed(f.WriteAt(torn, log.HeaderCopy))
			Expect(f.Close()).To(Succeed())
			return 2
		}),
		Entry(
			"after a log whose header passes and that holds no frame",
			func(ctx context.Context) uint64 {
				crashSwitch(ctx, [][]telem.TimeStamp{{10, 11}, {12, 13}, {14}})
				// The first frame of log 2 did not reach the disk.
				b := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
				clear(b[log.FramesStart:])
				Expect(xfs.WriteFile(fs, log.Name(2), b)).To(Succeed())
				breakCommits(1)
				return 3
			},
		),
	)

	Describe("A crash of a repair", func() {
		// crashes repairs the root that damage makes, and expects each crash of the
		// repair to leave a root that opens, or a root that refuses to open and repairs
		// to the same report. check runs on each of them.
		crashes := func(ctx context.Context, damage, check func()) cesium.Report {
			GinkgoHelper()
			disk := MustSucceed(fault.New(fault.Config{}))
			fs = disk
			damage()
			m := &createImager{disk: disk}
			fs = afterSteps(disk, m.take)
			m.armed.Store(true)
			want := MustSucceed(repair(ctx, yes))
			m.armed.Store(false)
			Expect(m.err).ToNot(HaveOccurred())
			Expect(m.images).ToNot(BeEmpty())
			var refused, opened int
			for i, image := range m.images {
				By(image.step)
				fs = image.disk
				// Each image grows when it opens, so the loop lets go of the last one.
				m.images[i].disk = nil
				db, err := open(ctx)
				if err == nil {
					Expect(db.Close(ctx)).To(Succeed())
					opened++
				} else {
					refused++
					Expect(err).To(MatchError(place.ErrCorrupt))
					Expect(repair(ctx, yes)).To(sameRepair(want))
				}
				check()
			}
			Expect(refused).To(BeNumerically(">", 0))
			Expect(opened).To(BeNumerically(">", 0))
			return want
		}

		It("Should leave the lost commit to the next repair, or in the state", func(
			ctx SpecContext,
		) {
			crashes(ctx, func() {
				write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
					[]telem.TimeStamp{14})
				breakCommits(1)
			}, func() {
				_, values := read(ctx)
				Expect(values).To(Equal([]int64{10, 11, 12, 13, 14}))
			})
		})

		It("Should keep the bytes of a segment file that it sets aside", func(
			ctx SpecContext,
		) {
			var (
				name string
				b    []byte
			)
			rep := crashes(ctx, func() {
				emptied(ctx, nil)
				name = segmentPath(data, segmentIDs(data)[0])
				b = MustSucceed(xfs.ReadFile(fs, name))
			}, func() {
				for range 2 {
					Expect(samplesOf(readKeys(ctx, idx), idx)).
						To(Equal(seconds(10, 11, 12, 13)))
				}
				Expect(fs.Exists(name)).To(BeFalse())
				Expect(xfs.ReadFile(fs, name+".unrecovered")).To(Equal(b))
			})
			Expect(rep.Unrecovered).To(HaveLen(1))
		})
	})

	It("Should return no report, and say that it committed, when it cannot set a "+
		"damaged log aside after its commit point", func(ctx SpecContext) {
		write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
			[]telem.TimeStamp{14})
		breakCommits(1)
		disk := fs
		fs = asideFS{FS: disk, ext: ".log"}
		Expect(repair(ctx, yes)).Error().To(And(
			MatchError(errAside),
			MatchError(ContainSubstring("the repair committed")),
			MatchError(func(err error) bool {
				committed, ok := errors.AsType[cesium.CommittedError](err)
				return ok && committed.Report.Repaired
			}, "a cesium.CommittedError of a committed repair"),
			MatchError(ContainSubstring("copy "+log.Name(1))),
		))
		fs = disk
		Expect(MustSucceed(fs.Exists(log.Name(1)))).To(BeTrue())
		_, values := read(ctx)
		Expect(values).To(Equal([]int64{10, 11, 12, 13, 14}))
	})

	It("Should leave each segment file that it set aside to an undo of the pointer "+
		"log, so a later repair never reads it", func(ctx SpecContext) {
		write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
			[]telem.TimeStamp{14})
		unrecovered := segmentPath(data, 0xff) + ".unrecovered"
		Expect(xfs.WriteFile(fs, unrecovered, make([]byte, 70))).To(Succeed())
		again := segmentPath(data, 0xfe) + ".unrecovered.1"
		Expect(xfs.WriteFile(fs, again, make([]byte, 70))).To(Succeed())
		breakCommits(1)
		MustSucceed(repair(ctx, yes))
		suffix := MustSucceed(cesium.UndoPointerLog(fs))
		for _, name := range []string{unrecovered, again} {
			Expect(MustSucceed(fs.Exists(name))).To(BeFalse(), name)
			Expect(MustSucceed(fs.Exists(name+suffix))).To(BeTrue(), name)
		}
	})

	It("Should keep a damaged log of the same name from an earlier repair, and rename "+
		"to the next free name", func(ctx SpecContext) {
		write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
			[]telem.TimeStamp{14})
		earlier := log.Name(1) + ".damaged"
		Expect(xfs.WriteFile(fs, earlier, []byte("earlier"))).To(Succeed())
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.BadFrames[0].Name).To(Equal(earlier + ".1"))
		Expect(xfs.ReadFile(fs, earlier)).To(Equal([]byte("earlier")))
		Expect(MustSucceed(fs.Exists(earlier + ".1"))).To(BeTrue())
		_, values := read(ctx)
		Expect(values).To(Equal([]int64{10, 11, 12, 13, 14}))
	})

	Describe("A segment whose file is cut short", func() {
		DescribeTable("Should repair the rest, and list what the file lacks",
			func(ctx SpecContext, n int, samples, start int64) {
				write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
					[]telem.TimeStamp{14})
				cut(data, n)
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				seg := segmentIDs(data)[0]
				Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{
					{
						Key:     data,
						Segment: seg,
						Bytes:   16,
						Samples: 2,
						Reason:  "from a block that fails its check",
					},
					{
						Key:     data,
						Segment: seg,
						Bytes:   telem.Size(40 - n),
						Samples: samples,
						TimeRange: (telem.TimeStamp(start) * telem.SecondTS).
							Range(14*telem.SecondTS + 1),
						Reason: fmt.Sprintf(
							"its file holds %d of its 40 committed bytes",
							n,
						),
					},
				}))
				Expect(rep.Skipped).To(BeEmpty())
				Expect(readError(ctx, data)).To(MatchError(place.ErrCorrupt))
				Expect(readError(ctx, idx)).To(Succeed())
			},
			Entry("before the bad frame", 8, int64(3), int64(10)),
			Entry("inside the lost range", 20, int64(1), int64(14)),
			Entry("after the lost range", 34, int64(1), int64(14)),
		)

		It("Should repair the rest when the lost range crosses two bad frames", func(
			ctx SpecContext,
		) {
			write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
				[]telem.TimeStamp{14, 15}, []telem.TimeStamp{16})
			cut(data, 20)
			breakCommits(1, 2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(2))
			seg := segmentIDs(data)[0]
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{
				{
					Key:     data,
					Segment: seg,
					Bytes:   32,
					Samples: 4,
					Reason:  "from a block that fails its check",
				},
				{
					Key:       data,
					Segment:   seg,
					Bytes:     36,
					Samples:   1,
					TimeRange: (16 * telem.SecondTS).Range(16*telem.SecondTS + 1),
					Reason:    "its file holds 20 of its 56 committed bytes",
				},
			}))
			Expect(rep.Skipped).To(BeEmpty())
			Expect(readError(ctx, data)).To(MatchError(place.ErrCorrupt))
			Expect(readError(ctx, idx)).To(Succeed())
		})

		It("Should skip a later commit of data on stored stamps that the file of its "+
			"clock lacks", func(ctx SpecContext) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, []cesium.ChannelKey{idx}, []telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13}, []telem.TimeStamp{14})
				commitEach(ctx, db, []cesium.ChannelKey{data}, stretch(10, 4))
			})
			cut(idx, 8)
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
				HaveField("Kind", "Commit"),
				HaveField(
					"TimeRange",
					(10*telem.SecondTS).Range(13*telem.SecondTS+1),
				),
			)))
		})

		It("Should leave a damaged block of another segment for read checks to refuse "+
			"when its later Commit breaks a rule", func(ctx SpecContext) {
			capped = []cesium.Option{cesium.WithReadsChecked()}
			text := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				dataTypes[text] = telem.StringT
				chs := []cesium.ChannelKey{idx, data, text}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    dataTypes,
					Clock:    idx,
					Channels: chs,
					Start:    10 * telem.SecondTS,
				}))
				for s := telem.TimeStamp(10); s < 18; s += 2 {
					MustSucceed2(w.Write(ctx, telem.MultiFrame(chs, []telem.Series{
						telem.NewSeriesSecondsTSV(s, s+1),
						telem.NewSeriesV(int64(s), int64(s+1)),
						telem.NewSeriesV("a", "b"),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Sync(ctx)).To(Succeed())
				}
				Expect(w.Close(ctx)).To(Succeed())
			})
			// The later Commit names the text segment, whose samples no walk finds, so
			// the repair skips it. The byte is of the first sample of data.
			cut(text, 20)
			flipSegment(data, 4)
			breakCommits(1, 2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(HaveExactElements(HaveField("Kind", "Commit")))
			Expect(readError(ctx, data)).To(MatchError(place.ErrCorrupt))
			Expect(readError(ctx, idx)).To(Succeed())
		})

		It("Should place the segment of a lost create, and list what its file lacks",
			func(ctx SpecContext) {
				write(ctx, stretch(10, 20_000), []telem.TimeStamp{20_010})
				cut(data, 70_000)
				breakCommits(0)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unrecovered).To(BeEmpty())
				seg := segmentIDs(data)[0]
				Expect(rep.Rebuilt).To(ConsistOf(
					SatisfyAll(
						HaveField("Key", idx),
						HaveField("Samples", BeEquivalentTo(8192)),
					),
					SatisfyAll(
						HaveField("Key", data),
						HaveField("Samples", BeEquivalentTo(8192)),
					),
				))
				Expect(rep.Unplaced).To(ContainElements(
					cesium.RepairExtent{
						Key:     data,
						Segment: seg,
						Bytes:   94_464,
						Samples: 11_808,
						Reason:  "from a block that fails its check",
					},
					cesium.RepairExtent{
						Key:     data,
						Segment: seg,
						Bytes:   90_012,
						Samples: 1,
						TimeRange: (20_010 * telem.SecondTS).
							Range(20_010*telem.SecondTS + 1),
						Reason: "its file holds 69996 of its 160008 committed bytes",
					},
				))
			})

		It("Should list a file that no later record ends", func(ctx SpecContext) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13})
				commitOn(ctx, db, GenerateChannelKey(), func(s telem.TimeStamp) bool {
					return s > 1
				})
			})
			cut(data, 8)
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:       data,
				Segment:   segmentIDs(data)[0],
				Bytes:     8,
				Samples:   2,
				TimeRange: (10 * telem.SecondTS).Range(11*telem.SecondTS + 1),
				Reason:    "its file holds 8 of its 16 committed bytes",
			}}))
			Expect(rep.Tails).To(HaveExactElements(HaveField("Key", idx)))
		})

		It("Should list a sealed segment that the bad frame does not touch", func(
			ctx SpecContext,
		) {
			// A commit seals a segment at the cap, so the next commit makes a new one.
			capped = []cesium.Option{cesium.WithFileSizeCap(64 << 10)}
			write(ctx, stretch(10, 9000), []telem.TimeStamp{9010, 9011},
				[]telem.TimeStamp{9012, 9013}, []telem.TimeStamp{9014})
			cut(data, 100)
			breakCommits(2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveLen(2))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:       data,
				Segment:   segmentIDs(data)[0],
				Bytes:     71_900,
				Samples:   9000,
				TimeRange: (10 * telem.SecondTS).Range(9009*telem.SecondTS + 1),
				Reason:    "its file holds 100 of its 72000 committed bytes",
			}}))
		})
	})

	It("Should leave a damaged block before the bad frame for read checks to refuse",
		func(ctx SpecContext) {
			capped = []cesium.Option{cesium.WithReadsChecked()}
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12})
				commitOn(ctx, db, GenerateChannelKey(), switched)
			})
			breakCommits(1)
			Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
			// A byte of the first sample, which the Commit before the bad frame holds.
			// The later Seal has the checksum of the undamaged block.
			flipSegment(data, 4)
			rep := MustSucceed(repair(ctx, yes))
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().
				To(MatchError(place.ErrCorrupt))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(rep.Skipped).To(BeEmpty())
		})

	Describe("A segment whose file is gone", func() {
		It("Should take a sealed segment out of the state, and list it", func(
			ctx SpecContext,
		) {
			// A commit seals a segment at the cap, so the next commit makes a new one.
			capped = []cesium.Option{cesium.WithFileSizeCap(64 << 10)}
			write(ctx, stretch(10, 9000), []telem.TimeStamp{9010, 9011},
				[]telem.TimeStamp{9012, 9013}, []telem.TimeStamp{9014})
			sealed := segmentIDs(idx)[0]
			Expect(fs.Remove(segmentPath(idx, sealed))).To(Succeed())
			breakCommits(2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Removed).To(Equal([]cesium.RepairSegment{{
				Key:       idx,
				Segment:   sealed,
				TimeRange: (10 * telem.SecondTS).Range(9009*telem.SecondTS + 1),
			}}))
			Expect(rep.Removed[0].Filename()).To(Equal(segmentPath(idx, sealed)))
		})

		DescribeTable(
			"Should take an open segment out of the state when a crash took",
			func(ctx SpecContext, gone func(seg uint64) string) {
				write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
					[]telem.TimeStamp{14})
				seg := segmentIDs(data)[0]
				Expect(fs.Remove(gone(seg))).To(Succeed())
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Removed).To(Equal([]cesium.RepairSegment{{
					Key:       data,
					Segment:   seg,
					TimeRange: (10 * telem.SecondTS).Range(14*telem.SecondTS + 1),
				}}))
				Expect(rep.Untimed).To(BeEmpty())
				stamps, values := read(ctx)
				Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14)))
				Expect(values).To(BeEmpty())
			},
			Entry(
				"its file",
				func(seg uint64) string { return segmentPath(data, seg) },
			),
			Entry("the directory of its key", func(uint64) string {
				return strconv.FormatUint(uint64(data), 10)
			}),
		)

		Describe("A clock segment", func() {
			var narrow, text cesium.ChannelKey
			// lose commits n samples of each channel, then two, two, and one, with
			// files of up to 7.5n bytes, so that the clock and the data channel, which
			// are the widest, each have two segments, and damages the third Commit. A
			// flip of one bit in the length of the first text, 7, makes it 3 and leaves
			// 4 bytes that read as an empty text.
			lose := func(ctx context.Context, n int) {
				GinkgoHelper()
				narrow, text = GenerateChannelKey(), GenerateChannelKey()
				capped = []cesium.Option{cesium.WithFileSizeCap(telem.Size(15 * n / 2))}
				within(ctx, func(db *cesium.DB) {
					dataTypes[idx] = telem.TimestampT
					dataTypes[data] = telem.Int64T
					dataTypes[narrow] = telem.Uint8T
					dataTypes[text] = telem.StringT
					chs := []cesium.ChannelKey{idx, data, narrow, text}
					wide := func(secs ...telem.TimeStamp) cesium.Frame {
						low := make([]uint8, len(secs))
						words := make([]string, len(secs))
						for i, s := range secs {
							low[i], words[i] = uint8(s), fmt.Sprintf("%03d", s%1000)
							if s == 10 {
								words[i] += "\x00\x00\x00\x00"
							}
						}
						f := frame(keys, secs...)
						return telem.MultiFrame(chs, []telem.Series{
							f.Get(idx).Series[0],
							f.Get(data).Series[0],
							telem.NewSeries(low),
							telem.NewSeriesV(words...),
						})
					}
					next := telem.TimeStamp(10 + n)
					commitFrames(ctx, db, chs, 10*telem.SecondTS,
						wide(stretch(10, n)...), wide(next, next+1),
						wide(next+2, next+3), wide(next+4))
				})
				breakCommits(2)
			}
			textOf := func(ctx context.Context) []string {
				GinkgoHelper()
				words := make([]string, 0, 5)
				for _, series := range readKeys(ctx, text).Get(text).Series {
					words = append(words, series.Unmarshal[string]()...)
				}
				return words
			}

			It(
				"Should take the data that it times with it, and set aside the file "+
					"of a data segment that keeps no sample",
				func(ctx SpecContext) {
					lose(ctx, 9000)
					clocks, wides := segmentIDs(idx), segmentIDs(data)
					Expect(clocks).To(HaveLen(2))
					Expect(wides).To(HaveLen(2))
					Expect(segmentIDs(narrow)).To(HaveLen(1))
					Expect(segmentIDs(text)).To(HaveLen(1))
					Expect(fs.Remove(segmentPath(idx, clocks[0]))).To(Succeed())
					rep := MustSucceed(repair(ctx, yes))
					lost := (10 * telem.SecondTS).Range(9009*telem.SecondTS + 1)
					Expect(rep.Removed).To(Equal([]cesium.RepairSegment{{
						Key:       idx,
						Segment:   clocks[0],
						TimeRange: lost,
					}}))
					untimed := func(
						key cesium.ChannelKey,
						id uint64,
						bytes telem.Size,
						tr telem.TimeRange,
					) any {
						return Equal(cesium.RepairExtent{
							Key:       key,
							Segment:   id,
							Bytes:     bytes,
							Samples:   9000,
							TimeRange: tr,
							Reason:    "no segment of its clock holds its stamps",
						})
					}
					// The stamp of the last lost sample went with the clock, so a range
					// that a kept sample follows ends at the stamp of that sample.
					before := (10 * telem.SecondTS).Range(9010 * telem.SecondTS)
					Expect(rep.Untimed).To(ConsistOf(
						untimed(data, wides[0], 72_000, lost),
						untimed(narrow, segmentIDs(narrow)[0], 9000, before),
						untimed(text, segmentIDs(text)[0], 63_004, before),
					))
					Expect(rep.Unrecovered).To(Equal([]cesium.RepairFile{{
						Key:     data,
						Segment: wides[0],
						Bytes:   rep.Unrecovered[0].Bytes,
						Reason:  "the repair places none of its samples",
						Name:    segmentPath(data, wides[0]) + ".unrecovered",
					}}))
					f := readKeys(ctx, idx, data, narrow)
					Expect(samplesOf(f, idx)).
						To(Equal(seconds(9010, 9011, 9012, 9013, 9014)))
					Expect(samplesOf(f, data)).To(Equal(numbers(9010, 5)))
					Expect(samplesOf(f, narrow)).To(Equal(numbers(50, 5)))
					Expect(textOf(ctx)).
						To(Equal([]string{"010", "011", "012", "013", "014"}))
				},
			)

			It(
				"Should take out the whole pointer of text with a damaged length "+
					"before its samples with stamps",
				func(ctx SpecContext) {
					// The samples with stamps start in the second block of the text.
					const n = 16_400
					lose(ctx, n)
					clock := segmentAt(idx, 10*telem.SecondTS)
					Expect(clock).ToNot(Equal(segmentAt(idx, (10+n)*telem.SecondTS)))
					Expect(fs.Remove(segmentPath(idx, clock))).To(Succeed())
					texts := segmentIDs(text)
					Expect(texts).To(HaveLen(1))
					name := segmentPath(text, texts[0])
					b := MustSucceed(xfs.ReadFile(fs, name))
					Expect(b[0]).To(Equal(uint8(7)))
					b[0] = 3
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
					rep := MustSucceed(repair(ctx, yes))
					Expect(rep.Untimed).To(ContainElement(Equal(cesium.RepairExtent{
						Key:     text,
						Segment: texts[0],
						Bytes:   7*(n+2) + 4,
						Samples: n + 2,
						TimeRange: (10 * telem.SecondTS).Range(
							(n+11)*telem.SecondTS + 1,
						),
						Reason: "no segment of its clock holds some of its stamps, " +
							"and its file does not show where the samples with " +
							"stamps start",
					})))
					Expect(textOf(ctx)).To(Equal([]string{"412", "413", "414"}))
				},
			)

			It("Should take out a text segment whose file is gone too",
				func(ctx SpecContext) {
					const n = 9000
					lose(ctx, n)
					clocks, texts := segmentIDs(idx), segmentIDs(text)
					Expect(clocks).To(HaveLen(2))
					Expect(texts).To(HaveLen(1))
					Expect(fs.Remove(segmentPath(idx, clocks[1]))).To(Succeed())
					Expect(fs.Remove(segmentPath(text, texts[0]))).To(Succeed())
					rep := MustSucceed(repair(ctx, yes))
					Expect(rep.Removed).To(ConsistOf(
						SatisfyAll(
							HaveField("Key", idx),
							HaveField("Segment", clocks[1]),
						),
						SatisfyAll(
							HaveField("Key", text),
							HaveField("Segment", texts[0]),
						),
					))
					f := readKeys(ctx, idx, data, narrow)
					Expect(samplesOf(f, idx)).To(HaveLen(n))
					Expect(samplesOf(f, data)).To(Equal(numbers(10, n)))
					Expect(samplesOf(f, narrow)).To(HaveLen(n))
				},
			)
		})
	})

	Describe("A segment whose record a part holds", func() {
		var (
			// part holds the bytes of the part, and seg the identity of the segment of
			// the data channel that it names.
			part []byte
			seg  uint64
		)
		old := (10 * telem.SecondTS).Range(13*telem.SecondTS + 1)
		// partedBy runs write, moves the records of the segments that it wrote to a
		// part, and runs fn, whose records go to log 3.
		partedBy := func(ctx context.Context, write, fn func(db *cesium.DB)) {
			GinkgoHelper()
			clock := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			watch, taken := watchHeads()
			capped = []cesium.Option{
				cesium.WithClock(clock), watch,
				cesium.WithPartSize(telem.Byte),
			}
			session(ctx, func(db *cesium.DB) {
				write(db)
				switchTwice(clock, taken)
				fn(db)
			})
			part, logGen = MustSucceed(xfs.ReadFile(fs, partFile)), 3
		}
		// parted commits samples of both channels at 10 to 13 seconds, moves the
		// records of their segments to a part, and runs fn, whose records go to log 3.
		parted := func(ctx context.Context, fn func(db *cesium.DB)) {
			GinkgoHelper()
			partedBy(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12, 13})
				seg = segmentIDs(data)[0]
			}, fn)
		}
		later := func(ctx context.Context) func(db *cesium.DB) {
			return func(db *cesium.DB) {
				GinkgoHelper()
				commitEach(ctx, db, keys, []telem.TimeStamp{20, 21},
					[]telem.TimeStamp{22, 23}, []telem.TimeStamp{24})
			}
		}
		// diskSize opens the root and returns the size of its samples, which counts the
		// samples of the records of its parts from its head.
		diskSize := func(ctx context.Context) (size telem.Size) {
			GinkgoHelper()
			within(ctx, func(db *cesium.DB) { size = sampleSize(db) })
			return size
		}

		It("Should keep its file and its part, and read all its samples", func(
			ctx SpecContext,
		) {
			parted(ctx, later(ctx))
			files := append(segmentIDs(idx), segmentIDs(data)...)
			breakCommits(1)
			Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unrecovered).To(BeEmpty())
			Expect(rep.Removed).To(BeEmpty())
			Expect(rep.Untimed).To(BeEmpty())
			Expect(rep.Skipped).To(BeEmpty())
			Expect(append(segmentIDs(idx), segmentIDs(data)...)).To(Equal(files))
			Expect(xfs.ReadFile(fs, partFile)).To(Equal(part))
			expectRead(
				ctx,
				seconds(10, 11, 12, 13, 20, 21, 22, 23, 24),
				[]int64{10, 11, 12, 13, 20, 21, 22, 23, 24},
			)
			// 18 samples of 8 B.
			Expect(diskSize(ctx)).To(Equal(telem.Size(144)))
		})

		It(
			"Should not place data that an older stamp of its clock in the part is free "+
				"for",
			func(ctx SpecContext) {
				// The part holds the clock alone at 10 to 13 seconds. The gap loses the
				// clock at 100 and 101 seconds and the first commit of data, which the
				// stamps in the part can hold.
				partedBy(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys[:1], []telem.TimeStamp{10, 11, 12, 13})
				}, func(db *cesium.DB) {
					w := live(ctx, db, 100, idx)
					step(ctx, w, keys[:1], 100, 101)
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{12, 13})
					step(ctx, w, keys[:1], 102)
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{102})
				})
				breakBetween(0, 1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Samples", BeEquivalentTo(2)),
				)))
				Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField("Samples", BeEquivalentTo(2)),
					HaveField("Reason", freeStamp),
				)))
				expectRead(ctx, seconds(10, 11, 12, 13, 100, 101, 102), []int64{102})
			},
		)

		It("Should keep data whose clock only the part holds", func(ctx SpecContext) {
			partedBy(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys[:1], []telem.TimeStamp{10, 11, 12, 13})
			}, func(db *cesium.DB) {
				commitEach(ctx, db, keys[1:], []telem.TimeStamp{10, 11, 12, 13})
				later(ctx)(db)
			})
			breakCommits(2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Untimed).To(BeEmpty())
			expectRead(
				ctx,
				seconds(10, 11, 12, 13, 20, 21, 22, 23, 24),
				[]int64{10, 11, 12, 13, 20, 21, 22, 23, 24},
			)
		})

		DescribeTable("Should apply a delete of its samples", func(
			ctx SpecContext,
			broken int,
		) {
			parted(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{20}, []telem.TimeStamp{21})
				del(ctx, db, keys, 11, 13)
				commitEach(ctx, db, keys, []telem.TimeStamp{22}, []telem.TimeStamp{23},
					[]telem.TimeStamp{24})
			})
			breakCommits(broken)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Skipped).To(BeEmpty())
			// The second open reads the head of a switch or of the repair alone.
			for range 2 {
				expectRead(
					ctx,
					seconds(10, 13, 20, 21, 22, 23, 24),
					[]int64{10, 13, 20, 21, 22, 23, 24},
				)
			}
			// The repair cut the records in the part: 14 samples of 8 B are left.
			Expect(diskSize(ctx)).To(Equal(telem.Size(112)))
		},
			Entry("before the bad frame", 3),
			Entry("after the bad frame", 1),
		)

		It("Should take it out of its part when its file is gone, and list it", func(
			ctx SpecContext,
		) {
			parted(ctx, later(ctx))
			Expect(fs.Remove(segmentPath(data, seg))).To(Succeed())
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Removed).To(Equal([]cesium.RepairSegment{{
				Key:       data,
				Segment:   seg,
				TimeRange: old,
			}}))
			expectRead(
				ctx,
				seconds(10, 11, 12, 13, 20, 21, 22, 23, 24),
				[]int64{20, 21, 22, 23, 24},
			)
		})

		It("Should take it out of its part when the segment of its clock is gone", func(
			ctx SpecContext,
		) {
			parted(ctx, later(ctx))
			clockSeg := segmentIDs(idx)[0]
			Expect(fs.Remove(segmentPath(idx, clockSeg))).To(Succeed())
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Removed).To(Equal([]cesium.RepairSegment{{
				Key:       idx,
				Segment:   clockSeg,
				TimeRange: old,
			}}))
			Expect(rep.Untimed).To(HaveExactElements(SatisfyAll(
				HaveField("Segment", seg),
				HaveField("Samples", int64(4)),
				HaveField("TimeRange", old),
			)))
			Expect(rep.Unrecovered).To(HaveExactElements(HaveField("Segment", seg)))
			expectRead(ctx, seconds(20, 21, 22, 23, 24), []int64{20, 21, 22, 23, 24})
		})

		It("Should leave out the records of a channel that a Drop took out", func(
			ctx SpecContext,
		) {
			disk := &unreadFS{FS: fs}
			fs = disk
			clock := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			watch, taken := watchHeads()
			capped = []cesium.Option{
				cesium.WithClock(clock), watch,
				cesium.WithPartSize(telem.Byte),
				cesium.WithErrorHandler(func(error) {}),
			}
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12, 13})
				switchTwice(clock, taken)
			})
			newest := func() uint64 {
				GinkgoHelper()
				var out uint64
				for _, name := range entryNames(fs, "") {
					if hex, ok := strings.CutSuffix(name, ".head"); ok {
						out = max(out, MustSucceed(strconv.ParseUint(hex, 16, 64)))
					}
				}
				return out
			}
			// The removal of a deleted key reads the parts for the users of its clock,
			// so the part reads until the Drop ends. No switch runs then.
			within(ctx, func(db *cesium.DB) {
				Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
				Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{data})).To(Succeed())
			})
			// After an open that cannot read the part, no head can mark the records
			// that the Drop ends in it. Only the part range of the new channel leaves
			// them out. The open also leaves out the records that the removal read.
			disk.fail(".part")
			within(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{15, 16})
				for range 2 {
					// One step of the clock for each switch: a second one would switch
					// to a head that reads the part again.
					switchHead(clock, taken.logs)
				}
				logGen = newest()
				disk.fail("")
				later(ctx)(db)
			})
			Expect(fs.Exists(partFile)).To(BeTrue())
			Expect(fs.Exists(checkpoint.PartName(2))).To(BeTrue())
			Expect(newest()).To(Equal(logGen))
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Removed).To(BeEmpty())
			Expect(rep.Unrecovered).To(BeEmpty())
			expectRead(
				ctx,
				seconds(10, 11, 12, 13, 15, 16, 20, 21, 22, 23, 24),
				[]int64{15, 16, 20, 21, 22, 23, 24},
			)
		})

		It("Should keep it when its head names a segment of its key with no pointer",
			func(ctx SpecContext) {
				// No record names the segment of a channel that a Drop took out, so its
				// identity is free.
				var id uint64
				partedBy(ctx, func(db *cesium.DB) {
					gone := GenerateChannelKey()
					commitOn(ctx, db, gone, func(next telem.TimeStamp) bool {
						return next > 1
					})
					id = segmentIDs(gone)[0]
					Expect(db.Delete([]cesium.ChannelKey{gone})).To(Succeed())
					commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12, 13})
				}, later(ctx))
				h, snap := MustSucceed2(checkpoint.Read(fs, 3))
				i := slices.IndexFunc(
					snap.Channels,
					func(ch *state.Channel) bool { return ch.Key == data },
				)
				was := snap.Channels[i]
				ch := state.NewChannel(data, state.Segment{
					ID:       id,
					Clock:    idx,
					Version:  1,
					DataType: uint8(telem.DataTypeCodeInt64),
					Sealed:   true,
				})
				ch.Oldest, ch.Newest = was.Oldest, was.Newest
				ch.PartedSize, ch.PartedLast = was.PartedSize, was.PartedLast
				snap.Channels[i] = ch
				parts := checkpoint.NewIndex(h, snap)
				Expect(fs.Remove(checkpoint.Name(3))).To(Succeed())
				o := MustSucceed(checkpoint.New(checkpoint.Config{
					FS:         fs,
					DB:         h.DB,
					LogSize:    minLogFileSize,
					OnPrepared: func(uint64, error) {},
					OnFailed: func(_ uint64, err error) {
						defer GinkgoRecover()
						Expect(err).ToNot(HaveOccurred())
					},
					Executor: func(f func()) { f() },
					Parts:    parts,
				}))
				o.Head(3, snap)
				// The owner writes the queued head, then stops, once its context is
				// done.
				done, cancel := context.WithCancel(ctx)
				cancel()
				o.Run(done)
				Expect(open(ctx)).Error().To(MatchError(ContainSubstring(
					"sealed with no pointer",
				)))
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(
					rep.Buried,
				).To(Equal([]cesium.RepairSegment{{Key: data, Segment: id}}))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Unrecovered).To(BeEmpty())
				expectRead(
					ctx,
					seconds(10, 11, 12, 13, 20, 21, 22, 23, 24),
					[]int64{10, 11, 12, 13, 20, 21, 22, 23, 24},
				)
				// A read that starts inside the part, and the size of the channel, see
				// the samples of the part only while the channel keeps the last stamp
				// and the size of its records in parts.
				late := readRange(ctx, telem.TimeRange{
					Start: 11 * telem.SecondTS,
					End:   telem.TimeStampMax,
				}, data)
				Expect(samplesOf(late, data)).To(Equal(
					[]int64{11, 12, 13, 20, 21, 22, 23, 24},
				))
				db := MustSucceed(open(ctx))
				stored := MustSucceed(db.Keys())
				Expect(db.Close(ctx)).To(Succeed())
				Expect(stored).To(ContainElement(cesium.StoredKey{
					Key:  data,
					Size: telem.Int64T.Density().Size(9),
				}))
			})

		It("Should offer nothing for a segment of a format version that it does not "+
			"know when the part fails its checks", func(ctx SpecContext) {
			parted(ctx, later(ctx))
			part[4096+8] ^= 0xFF
			Expect(xfs.WriteFile(fs, partFile, part)).To(Succeed())
			testutil.AppendRecord(fs, logGen, unknown)
			expectUnknown(ctx)
		})

		It(
			"Should list a part that fails its checks, write nothing when declined, and "+
				"once confirmed set aside the segments of the part",
			func(ctx SpecContext) {
				parted(ctx, later(ctx))
				breakCommits(1)
				// The part is one chunk, from byte 4096, so a flip there fails the
				// chunk against both copies of its checksum, and no record of the part
				// reads.
				part[4096+8] ^= 0xFF
				Expect(xfs.WriteFile(fs, partFile, part)).To(Succeed())
				before := snapshotFS(fs)
				rep := MustSucceed(
					repair(ctx, func(cesium.Report) bool { return false }),
				)
				Expect(rep.Repaired).To(BeFalse())
				Expect(rep.BadParts).To(HaveLen(1))
				Expect(rep.BadParts[0].Reason).ToNot(BeEmpty())
				Expect(snapshotFS(fs)).To(Equal(before))
				rep = MustSucceed(repair(ctx, yes))
				Expect(rep.Repaired).To(BeTrue())
				Expect(rep.Unrecovered).To(ContainElement(HaveField("Segment", seg)))
				// The clock file that the repair sets aside can hold the stamps of the
				// data of the bad frame, so the repair lists that data as unplaced.
				Expect(rep.Unplaced).To(ConsistOf(SatisfyAll(
					HaveField("Key", data),
					HaveField("Samples", int64(2)),
				)))
				expectRead(ctx, seconds(20, 21, 22, 23, 24), []int64{20, 21, 24})
			},
		)
	})

	It("Should give a writer after a repair alignments above each rebuilt range", func(
		ctx SpecContext,
	) {
		write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
			[]telem.TimeStamp{14})
		breakCommits(1)
		MustSucceed(repair(ctx, yes))
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    dataTypes,
			Clock:    idx,
			Channels: keys,
			Start:    20 * telem.SecondTS,
		}))
		written, _ := MustSucceed2(w.Write(ctx, frame(keys, 20, 21), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		next := written.Get(idx).Series[0].Alignment.DomainIndex()
		for _, key := range keys {
			Expect(stored.Get(key).Series).ToNot(BeEmpty())
			for _, series := range stored.Get(key).Series {
				Expect(series.Alignment.DomainIndex()).To(BeNumerically("<", next))
			}
		}
	})

	It("Should list the end of a lost commit that no later record names as a tail",
		func(ctx SpecContext) {
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12},
					[]telem.TimeStamp{13, 14, 15})
				commitOn(ctx, db, other, func(s telem.TimeStamp) bool { return s > 1 })
			})
			breakCommits(1)
			Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(BeEmpty())
			Expect(rep.Tails).To(ConsistOf(
				HaveField("Key", idx),
				HaveField("Key", data),
			))
			Expect(rep.Tails).To(HaveEach(HaveField("Bytes", BeEquivalentTo(24))))
			expectRead(ctx, seconds(10, 11, 12), []int64{10, 11, 12})
		})

	It("Should end a lost range at the length of a later Seal in a newer log", func(
		ctx SpecContext,
	) {
		other := GenerateChannelKey()
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12})
			commitOn(ctx, db, other, switched)
		})
		breakCommits(1)
		Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
		Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Tails).To(BeEmpty())
		ended := func(key cesium.ChannelKey) OmegaMatcher {
			return SatisfyAll(
				HaveField("Key", key),
				HaveField("Samples", BeEquivalentTo(1)),
				HaveField("Open", BeFalse()),
			)
		}
		Expect(rep.Rebuilt).To(HaveExactElements(ended(idx)))
		// A Seal names no alignment, so nothing shows that the data channel was in the
		// lost commit of the index.
		Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
			ended(data),
			HaveField("Reason", unproven),
		)))
		expectRead(ctx, seconds(10, 11, 12), []int64{10, 11})
	})

	It("Should give a lost commit an alignment above the Reserve of its bad frame",
		func(ctx SpecContext) {
			// Writers far apart start new stretches, so each takes a new alignment.
			session(ctx, func(db *cesium.DB) {
				for i := range 30 {
					t := telem.TimeStamp(10 + 1000*i)
					commitEach(ctx, db, keys, []telem.TimeStamp{t, t + 1})
				}
			})
			breakFrames("Reserve", 1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.Skipped).To(BeEmpty())
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			domains := set.New[uint32]()
			for _, series := range stored.Get(idx).Series {
				d := series.Alignment.DomainIndex()
				Expect(domains).ToNot(HaveKey(d))
				domains.Add(d)
			}
			stamps, _ := read(ctx)
			Expect(stamps).To(HaveLen(60))
		})

	It("Should list once the ranges that two bad frames leave open", func(
		ctx SpecContext,
	) {
		// A commit seals each segment at the cap, so the next commit makes a new one. A
		// Sync after each Commit gives each its own frame.
		capped = []cesium.Option{cesium.WithFileSizeCap(64 << 10)}
		other := GenerateChannelKey()
		session(ctx, func(db *cesium.DB) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    dataTypes,
				Clock:    idx,
				Channels: keys,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, frame(keys, 10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			for _, s := range [][]telem.TimeStamp{
				stretch(12, 9000),
				stretch(9012, 100),
				stretch(9112, 100),
			} {
				MustSucceed2(w.Write(ctx, frame(keys, s...), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
			}
			Expect(w.Close(ctx)).To(Succeed())
			commitOn(ctx, db, other, switched)
		})
		// The frame of the first Commit holds the Seal of the first segment, and that
		// of
		// the second the Create of the next, which the third Commit names.
		breakCommits(1, 2)
		Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
		files := segmentIDs(data)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.BadFrames).To(HaveLen(2))
		Expect(rep.Unplaced).To(HaveExactElements(
			SatisfyAll(
				HaveField("Segment", files[0]),
				HaveField("Open", BeTrue()),
				HaveField(
					"Reason",
					"no later record ends it, so its count is not known",
				),
			),
			SatisfyAll(
				HaveField("Segment", files[1]),
				HaveField("Open", BeFalse()),
				HaveField(
					"Reason",
					"its channel has more than one segment with bytes in the gap",
				),
			),
		))
		Expect(rep.Tails).To(ConsistOf(HaveField("Key", idx), HaveField("Key", data)))
	})

	DescribeTable("Should give an open range of data the reason that no later record "+
		"ends it, when the repair places the stamps of its clock",
		func(ctx SpecContext, synced bool, broken []int) {
			capped = []cesium.Option{cesium.WithFileSizeCap(64 << 10)}
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    dataTypes,
					Clock:    idx,
					Channels: keys,
					Start:    10 * telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, frame(keys, 10, 11), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				for _, from := range []telem.TimeStamp{12, 9012} {
					MustSucceed2(w.Write(ctx, frame(keys, stretch(from, 9000)...), nil))
					MustSucceed2(w.Commit(ctx, nil))
					if synced {
						Expect(w.Sync(ctx)).To(Succeed())
					}
				}
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				commitOn(ctx, db, other, switched)
			})
			breakCommits(broken...)
			Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
			files := segmentIDs(data)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(len(broken)))
			Expect(rep.Rebuilt).To(ConsistOf(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Samples", int64(8190)),
			)))
			Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Segment", files[0]),
				HaveField("Samples", int64(8190)),
				HaveField("Open", BeTrue()),
				HaveField(
					"Reason",
					"no later record ends it, so its count is not known",
				),
			)))
			Expect(rep.Unrecovered).To(ConsistOf(
				HaveField("Key", idx),
				HaveField("Segment", files[1]),
			))
		},
		Entry("in each gap that lists it, when each Commit has its own frame",
			true, []int{1, 2}),
		Entry("when two Commits share one frame", false, []int{1}),
	)

	It("Should not pair data with a clock that has two segments in its gap", func(
		ctx SpecContext,
	) {
		other := GenerateChannelKey()
		// A bounded writer writes behind a live one on its own segment of the clock.
		later := telem.TimeStamp(8 * telem.Day / telem.Second)
		session(ctx, func(db *cesium.DB) {
			live := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    dataTypes,
				Clock:    idx,
				Channels: keys,
				Start:    later * telem.SecondTS,
			}))
			MustSucceed2(live.Write(ctx, frame(keys, later, later+1), nil))
			MustSucceed2(live.Commit(ctx, nil))
			Expect(live.Sync(ctx)).To(Succeed())
			behind := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    dataTypes,
				Clock:    idx,
				Channels: keys,
				Start:    10 * telem.SecondTS,
				Bounded:  true,
			}))
			MustSucceed2(behind.Write(ctx, frame(keys, 10, 11), nil))
			MustSucceed2(behind.Commit(ctx, nil))
			Expect(behind.Sync(ctx)).To(Succeed())
			MustSucceed2(live.Write(ctx, frame(keys, stretch(later+2, 9000)...), nil))
			MustSucceed2(live.Commit(ctx, nil))
			MustSucceed2(behind.Write(ctx, frame(keys, stretch(12, 9000)...), nil))
			MustSucceed2(behind.Commit(ctx, nil))
			Expect(behind.Sync(ctx)).To(Succeed())
			Expect(live.Close(ctx)).To(Succeed())
			Expect(behind.Close(ctx)).To(Succeed())
			commitOn(ctx, db, other, switched)
		})
		// The later commits of the live writer and of the bounded one.
		breakCommits(2, 3)
		Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Rebuilt).To(BeEmpty())
		Expect(rep.Unplaced).To(HaveLen(4))
		Expect(rep.Unplaced).To(HaveEach(HaveField(
			"Reason",
			"its clock has more than one segment with bytes in the gap",
		)))
		Expect(rep.Unplaced).To(ContainElements(
			HaveField("Key", data),
			HaveField("Key", data),
		))
	})

	Describe("Data with as many samples as the lost range of its clock", func() {
		const (
			later telem.TimeStamp = 100
			aside                 = "a file of its clock that this repair or an " +
				"earlier one sets aside can hold its stamps"
		)

		// commitLost commits what the gap of a spec loses: the clock at 100 and 101
		// seconds, which start a stretch, and data at lost. It then commits both at 102
		// seconds.
		commitLost := func(
			ctx context.Context,
			db *cesium.DB,
			lost ...telem.TimeStamp,
		) {
			GinkgoHelper()
			w := live(ctx, db, later, idx)
			step(ctx, w, keys[:1], later, later+1)
			commitEach(ctx, db, keys[1:], lost)
			step(ctx, w, keys[:1], later+2)
			Expect(w.Close(ctx)).To(Succeed())
			commitEach(ctx, db, keys[1:], []telem.TimeStamp{later + 2})
		}
		// unplacedPair matches the range of two lost samples of data that reason leaves
		// unplaced.
		unplacedPair := func(reason string) types.GomegaMatcher {
			return SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", BeEquivalentTo(2)),
				HaveField("Reason", reason),
			)
		}
		// doubted is the reason when a delete of key from second start to second end
		// can have taken out the lost samples.
		doubted := func(key cesium.ChannelKey, start, end telem.TimeStamp) string {
			return fmt.Sprintf(
				"a later delete of key %d over %s can have taken out these samples",
				key,
				(start * telem.SecondTS).Range(end*telem.SecondTS),
			)
		}

		// No dead share is above 1, so no Replace after the gap copies a segment whose
		// samples these specs read.
		BeforeEach(func() {
			capped = []cesium.Option{
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 1}),
			}
		})

		It("Should not place it when its next Commit is of another write", func(
			ctx SpecContext,
		) {
			session(ctx, func(db *cesium.DB) {
				b := behind(ctx, db, 10, keys...)
				step(ctx, b, keys, 10, 11)
				w := live(ctx, db, later, idx)
				step(ctx, w, keys[:1], later, later+1)
				step(ctx, b, keys, 12, 13)
				step(ctx, w, keys[:1], later+2, later+3)
				step(ctx, w, keys[:1], later+4)
				Expect(b.Close(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], []telem.TimeStamp{later + 4})
			})
			clocks, datas := segmentIDs(idx), segmentIDs(data)
			Expect(clocks).To(HaveLen(2))
			Expect(datas).To(HaveLen(1))
			breakCommits(2, 3)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Segment", clocks[1]),
				HaveField("Samples", BeEquivalentTo(2)),
			)))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:     data,
				Segment: datas[0],
				Bytes:   16,
				Samples: 2,
				Reason:  unproven,
			}}))
			expectRead(
				ctx,
				seconds(10, 11, 100, 101, 102, 103, 104),
				[]int64{10, 11, 104},
			)
		})

		It(
			"Should not place it when it belongs to older stamps",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					clock := live(ctx, db, 10, idx)
					step(ctx, clock, keys[:1], 10, 11, 12, 13)
					values := live(ctx, db, 10, data)
					step(ctx, values, keys[1:], 10)
					step(ctx, clock, keys[:1], 14, 15)
					step(ctx, values, keys[1:], 11, 12)
					step(ctx, clock, keys[:1], 16)
					step(ctx, values, keys[1:], 13)
					Expect(values.Close(ctx)).To(Succeed())
					Expect(clock.Close(ctx)).To(Succeed())
				})
				breakCommits(2, 3)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Samples", BeEquivalentTo(2)),
				)))
				Expect(rep.Unplaced).To(HaveExactElements(unplacedPair(freeStamp)))
				expectRead(ctx, seconds(10, 11, 12, 13, 14, 15, 16), []int64{10, 13})
			},
		)

		DescribeTable(
			"Should place it at stamps before the last one of the open segment",
			func(ctx SpecContext, before func(context.Context, *cesium.DB) *cesium.Writer) {
				session(ctx, func(db *cesium.DB) {
					w := before(ctx, db)
					step(ctx, w, keys, 20, 21)
					step(ctx, w, keys, 22)
					Expect(w.Close(ctx)).To(Succeed())
				})
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unplaced).To(BeEmpty())
				Expect(rep.Rebuilt).To(ConsistOf(
					SatisfyAll(
						HaveField("Key", idx),
						HaveField("Samples", BeEquivalentTo(2)),
					),
					SatisfyAll(
						HaveField("Key", data),
						HaveField("Samples", BeEquivalentTo(2)),
					),
				))
				expectRead(
					ctx,
					seconds(20, 21, 22, 50, 51),
					[]int64{20, 21, 22, 50, 51},
				)
			},
			Entry("that its writer took over", func(
				ctx context.Context,
				db *cesium.DB,
			) *cesium.Writer {
				commitEach(ctx, db, keys, []telem.TimeStamp{50, 51})
				return live(ctx, db, 60, keys...)
			}),
			Entry("that its writer wrote in an earlier stretch", func(
				ctx context.Context,
				db *cesium.DB,
			) *cesium.Writer {
				w := live(ctx, db, 50, keys...)
				step(ctx, w, keys, 50, 51)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				return w
			}),
		)

		It("Should not place it when its clock has a file that no record names", func(
			ctx SpecContext,
		) {
			session(ctx, func(db *cesium.DB) {
				w := live(ctx, db, later, keys...)
				step(ctx, w, keys, later, later+1)
				b := behind(ctx, db, 10, idx)
				step(ctx, w, keys, later+2, later+3)
				step(ctx, b, keys[:1], 10, 11)
				step(ctx, w, keys, later+4)
				Expect(b.Close(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			})
			clocks := segmentIDs(idx)
			Expect(clocks).To(HaveLen(2))
			breakCommits(1, 2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unrecovered).To(HaveExactElements(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Segment", clocks[1]),
			)))
			Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Segment", clocks[0]),
			)))
			Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", BeEquivalentTo(2)),
				HaveField("Reason", aside),
			)))
			expectRead(ctx, seconds(100, 101, 102, 103, 104), []int64{100, 101, 104})
		})

		// Each entry loses a commit of the clock at 100 and 101 seconds, which starts a
		// new stretch, and one of data with as many samples. The next Commit of both is
		// at 102 seconds.
		DescribeTable(
			"Should not place it when an older stamp that it can have has no "+
				"sample of it",
			func(ctx SpecContext, before, lost []telem.TimeStamp, first int) {
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(10, 4))
					if len(before) > 0 {
						commitEach(ctx, db, keys[1:], before)
					}
					commitLost(ctx, db, lost...)
				})
				breakBetween(first, first+1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Samples", BeEquivalentTo(2)),
				)))
				Expect(rep.Unplaced).To(HaveExactElements(unplacedPair(freeStamp)))
				expectRead(
					ctx,
					seconds(10, 11, 12, 13, 100, 101, 102),
					append(numbers(10, len(before)), 102),
				)
			},
			Entry("and it is of the older stamps", []telem.TimeStamp{10, 11},
				[]telem.TimeStamp{12, 13}, 2),
			Entry("and it is the first of its channel, of the older stamps", nil,
				[]telem.TimeStamp{12, 13}, 1),
			Entry("and it is the first of its channel, of the new stretch", nil,
				[]telem.TimeStamp{later, later + 1}, 1),
		)

		It("Should not place it when a skipped Commit of its clock has stamps that it "+
			"can have", func(ctx SpecContext) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, stretch(10, 4))
				del(ctx, db, keys, 13, 14)
				commitEach(ctx, db, keys[:1], stretch(13, 3))
				commitEach(ctx, db, keys[1:], stretch(13, 1))
				commitLost(ctx, db, stretch(14, 2)...)
			})
			breakBetween(3, 4)
			// The Commit of the clock at 13 seconds overlaps the sample that the lost
			// delete took out.
			breakFrames("Tombstone", 0)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(ContainElement(unplacedPair(freeStamp)))
			expectRead(
				ctx,
				seconds(10, 11, 12, 13, 100, 101, 102),
				[]int64{10, 11, 12, 13, 102},
			)
		})

		// doubt is a root whose gap holds data that a later delete can have taken out.
		type doubt struct {
			// fileCap bounds each segment.
			fileCap telem.Size
			write   func(ctx context.Context, db *cesium.DB)
			// from and to are the first and the last Commit of the gap.
			from, to int
			// start and end bound the delete that the repair doubts, in seconds. It is
			// a delete of the clock when stampsOnly is set, and of the data if not.
			start, end telem.TimeStamp
			stampsOnly bool
			// clocks counts the segments of the clock that the delete leaves.
			clocks int
			// stamps, in seconds, and values are what the root holds after the repair.
			stamps, values []int64
		}
		// lostSegment writes size stamps of the clock from 50 seconds, which the gap
		// makes a segment for, and deletes them. When they fill it, its Seal is in the
		// gap too. The gap also holds the clock at 100 and 101 seconds and the data at
		// 50 and 51 seconds.
		lostSegment := func(size int) func(context.Context, *cesium.DB) {
			return func(ctx context.Context, db *cesium.DB) {
				GinkgoHelper()
				commitEach(ctx, db, keys[:1], stretch(10, 4))
				commitEach(ctx, db, keys[1:], stretch(13, 1))
				w := live(ctx, db, later, idx)
				b := behind(ctx, db, 50, idx)
				step(ctx, b, keys[:1], stretch(50, size)...)
				step(ctx, w, keys[:1], later, later+1)
				commitEach(ctx, db, keys[1:], stretch(50, 2))
				Expect(b.Close(ctx)).To(Succeed())
				del(ctx, db, keys, 50, 54)
				step(ctx, w, keys[:1], later+2)
				Expect(w.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], []telem.TimeStamp{later + 2})
			}
		}
		// otherStretch makes and fills a segment of the clock at 50 to 56 seconds in
		// the gap, and deletes it with a stamp that the repair knows. The gap also
		// holds the clock at 100 and 101 seconds and the data at 50 and 51 seconds.
		otherStretch := func(start, end telem.TimeStamp) func(context.Context, *cesium.DB) {
			return func(ctx context.Context, db *cesium.DB) {
				GinkgoHelper()
				commitEach(ctx, db, keys, stretch(10, 4))
				w := live(ctx, db, later, idx)
				b := behind(ctx, db, 50, idx)
				step(ctx, b, keys[:1], stretch(50, 7)...)
				step(ctx, w, keys[:1], later, later+1)
				commitEach(ctx, db, keys[1:], stretch(50, 2))
				Expect(b.Close(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				del(ctx, db, keys, start, end)
				commitEach(ctx, db, keys[:1], stretch(later+2, 1))
				commitEach(ctx, db, keys[1:], stretch(later+2, 1))
			}
		}
		DescribeTable(
			"Should not place it when a later delete took out",
			func(ctx SpecContext, d doubt) {
				capped = append(capped, cesium.WithFileSizeCap(d.fileCap))
				session(ctx, func(db *cesium.DB) { d.write(ctx, db) })
				within(ctx, func(*cesium.DB) {})
				Expect(segmentIDs(idx)).To(HaveLen(d.clocks))
				breakBetween(d.from, d.to)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				key := data
				if d.stampsOnly {
					key = idx
				}
				Expect(rep.Unplaced).
					To(HaveExactElements(unplacedPair(doubted(key, d.start, d.end))))
				expectRead(ctx, seconds(d.stamps...), d.values)
			},
			Entry("lost stamps before a known stamp of its clock", doubt{
				fileCap: 32,
				write: func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(10, 4))
					commitEach(ctx, db, keys[1:], stretch(13, 1))
					commitEach(ctx, db, keys[:1], stretch(25, 1))
					w := live(ctx, db, 30, idx)
					b := behind(ctx, db, 20, idx)
					step(ctx, b, keys[:1], stretch(20, 4)...)
					Expect(b.Close(ctx)).To(Succeed())
					step(ctx, w, keys[:1], 30, 31)
					commitEach(ctx, db, keys[1:], stretch(20, 2))
					del(ctx, db, keys, 20, 24)
					step(ctx, w, keys[:1], 32)
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(32, 1))
				},
				from: 3, to: 5,
				start: 20, end: 24,
				clocks: 2,
				stamps: []int64{10, 11, 12, 13, 25, 30, 31, 32},
				values: []int64{13, 32},
			}),
			Entry("lost stamps of its clock, with a lost delete of the samples", doubt{
				fileCap: 32,
				write: func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(10, 4))
					commitEach(ctx, db, keys[1:], stretch(13, 1))
					w := live(ctx, db, 30, idx)
					b := behind(ctx, db, 20, idx)
					step(ctx, b, keys[:1], stretch(20, 4)...)
					Expect(b.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(20, 2))
					del(ctx, db, keys[1:], 20, 22)
					step(ctx, w, keys[:1], 30, 31)
					del(ctx, db, keys[:1], 20, 24)
					step(ctx, w, keys[:1], 32)
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(32, 1))
				},
				from: 2, to: 4,
				stampsOnly: true,
				start:      20, end: 24,
				clocks: 2,
				stamps: []int64{10, 11, 12, 13, 30, 31, 32},
				values: []int64{13, 32},
			}),
			Entry("lost stamps of its clock before its next Commit", doubt{
				fileCap: 32,
				write: func(ctx context.Context, db *cesium.DB) {
					w := live(ctx, db, 50, idx)
					b := behind(ctx, db, 10, idx)
					step(ctx, b, keys[:1], stretch(10, 4)...)
					commitEach(ctx, db, keys[1:], stretch(13, 1))
					step(ctx, b, keys[:1], 30, 31)
					step(ctx, w, keys[:1], stretch(50, 4)...)
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(50, 2))
					del(ctx, db, keys, 50, 54)
					step(ctx, b, keys[:1], 60)
					Expect(b.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(60, 1))
				},
				from: 2, to: 4,
				start: 50, end: 54,
				clocks: 2,
				stamps: []int64{10, 11, 12, 13, 30, 31, 60},
				values: []int64{13, 60},
			}),
			Entry("lost stamps of its clock after its next Commit", doubt{
				fileCap: 32,
				write: func(ctx context.Context, db *cesium.DB) {
					w := live(ctx, db, 50, idx)
					b := behind(ctx, db, 10, idx)
					step(ctx, b, keys[:1], stretch(10, 4)...)
					commitEach(ctx, db, keys[1:], stretch(13, 1))
					step(ctx, b, keys[:1], 30, 31)
					step(ctx, w, keys[:1], stretch(50, 4)...)
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(50, 2))
					del(ctx, db, keys, 50, 54)
					step(ctx, b, keys[:1], 32)
					Expect(b.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(32, 1))
				},
				from: 2, to: 4,
				start: 50, end: 54,
				clocks: 2,
				stamps: []int64{10, 11, 12, 13, 30, 31, 32},
				values: []int64{13, 32},
			}),
			Entry("known stamps of its clock after its next Commit", doubt{
				fileCap: 32,
				write: func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(later, 4))
					b := behind(ctx, db, 10, idx)
					step(ctx, b, keys[:1], stretch(10, 4)...)
					commitEach(ctx, db, keys[1:], stretch(13, 1))
					step(ctx, b, keys[:1], 30, 31)
					commitEach(ctx, db, keys[1:], stretch(later, 2))
					del(ctx, db, keys[1:], later, later+2)
					step(ctx, b, keys[:1], 32)
					Expect(b.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(32, 1))
				},
				from: 3, to: 4,
				start: later, end: later + 2,
				clocks: 3,
				stamps: []int64{10, 11, 12, 13, 30, 31, 32, 100, 101, 102, 103},
				values: []int64{13, 32},
			}),
			Entry("a lost segment of its clock that a later Seal names", doubt{
				fileCap: telem.Megabyte,
				write:   lostSegment(2),
				from:    2, to: 4,
				start: 50, end: 54,
				clocks: 1,
				stamps: []int64{10, 11, 12, 13, 100, 101, 102},
				values: []int64{13, 102},
			}),
			Entry("a lost segment of its clock that no later record names", doubt{
				fileCap: 32,
				write:   lostSegment(4),
				from:    2, to: 4,
				start: 50, end: 54,
				clocks: 2,
				stamps: []int64{10, 11, 12, 13, 100, 101, 102},
				values: []int64{13, 102},
			}),
			Entry(
				"a lost segment of its clock on another stretch, and a stamp from "+
					"before the gap",
				doubt{
					fileCap: 56,
					write:   otherStretch(13, 57),
					from:    1, to: 3,
					start: 13, end: 57,
					clocks: 1,
					stamps: []int64{10, 11, 12, 100, 101, 102},
					values: []int64{10, 11, 12, 102},
				},
			),
			Entry(
				"a lost segment of its clock on another stretch, and a stamp that the "+
					"repair rebuilds",
				doubt{
					fileCap: 56,
					write:   otherStretch(50, 101),
					from:    1, to: 3,
					start: 50, end: 101,
					clocks: 1,
					stamps: []int64{10, 11, 12, 13, 101, 102},
					values: []int64{10, 11, 12, 13, 102},
				},
			),
			Entry("lost stamps before a new stretch in a segment of its clock", doubt{
				fileCap: 56,
				write: func(ctx context.Context, db *cesium.DB) {
					// The clock goes on at 30 seconds in its segment at 10 to 13
					// seconds, and another segment holds the stamps between the two.
					w := behind(ctx, db, 10, idx)
					step(ctx, w, keys[:1], stretch(10, 4)...)
					commitEach(ctx, db, keys[1:], stretch(13, 1))
					b := behind(ctx, db, 20, idx)
					Expect(w.Close(ctx)).To(Succeed())
					step(ctx, b, keys[:1], stretch(20, 7)...)
					Expect(b.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], stretch(20, 2))
					commitEach(ctx, db, keys[:1], stretch(30, 2))
					commitEach(ctx, db, keys[:1], stretch(32, 1))
					commitEach(ctx, db, keys[1:], stretch(32, 1))
					del(ctx, db, keys, 20, 27)
				},
				from: 2, to: 4,
				start: 20, end: 27,
				clocks: 1,
				stamps: []int64{10, 11, 12, 13, 30, 31, 32},
				values: []int64{13, 32},
			}),
		)

		// alignmentsOf returns the alignment of each series of key in f.
		alignmentsOf := func(f cesium.Frame, key cesium.ChannelKey) []telem.Alignment {
			series := f.Get(key).Series
			out := make([]telem.Alignment, len(series))
			for i, s := range series {
				out[i] = s.Alignment
			}
			return out
		}
		// compacted writes the clock in two stretches, from 10 and from 30 seconds,
		// around a write of the clock from 20 seconds that a delete takes out with its
		// data. It turns compaction on, waits for the Replace that copies the data
		// segment, and damages the frames of the gap. It returns the identity of the
		// data segment that the copy replaced, and the alignments of a read of the
		// copy.
		compacted := func(
			ctx context.Context,
			more func(),
		) (old uint64, copied []telem.Alignment) {
			GinkgoHelper()
			capped = []cesium.Option{cesium.WithFileSizeCap(extra + 32)}
			var before []uint64
			session(ctx, func(db *cesium.DB) {
				w := behind(ctx, db, 10, idx)
				stepFrame(ctx, w, frameAt(keys[:1], dense(10, 11, 12, 13)))
				Expect(w.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], stretch(13, 1))
				b := behind(ctx, db, 20, idx)
				stepFrame(ctx, b, frameAt(keys[:1], dense(20, 21, 22, 23)))
				Expect(b.Close(ctx)).To(Succeed())
				// A Commit that goes on with a stretch holds the time since its last
				// stamp, so a stretch from 10 seconds cannot go on past the clock at
				// 20.
				w = behind(ctx, db, 30, idx)
				step(ctx, w, keys[:1], 30, 31)
				Expect(w.Close(ctx)).To(Succeed())
				commitFrames(ctx, db, keys[1:], 20*telem.SecondTS,
					frameAt(keys[1:], dense(20, 21)))
				commitEach(ctx, db, keys[:1], stretch(32, 1))
				commitEach(ctx, db, keys[1:], stretch(32, 1))
				before = segmentIDs(data)
				del(ctx, db, keys, 20, 24)
				Eventually(func() []uint64 { return segmentIDs(data) }).
					Should(SatisfyAll(HaveLen(1), Not(ContainElements(before))))
			})
			Expect(before).To(HaveLen(1))
			copied = alignmentsOf(readKeys(ctx, data), data)
			within(ctx, func(*cesium.DB) {})
			breakBetween(2, 4)
			more()
			return before[0], copied
		}
		// removed matches a list whose segments of data are those of ids, each once.
		removed := func(ids ...uint64) types.GomegaMatcher {
			each := make([]any, len(ids))
			for i, id := range ids {
				each[i] = HaveField("Segment", id)
			}
			return WithTransform(
				func(segs []cesium.RepairSegment) []cesium.RepairSegment {
					return slices.DeleteFunc(
						slices.Clone(segs),
						func(s cesium.RepairSegment) bool {
							return s.Key != data
						},
					)
				},
				ConsistOf(each...),
			)
		}

		It("Should place the copy of a segment whose file is gone at the alignments "+
			"that the later Replace states", func(ctx SpecContext) {
			old, copied := compacted(ctx, func() {})
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Removed).To(removed(old))
			Expect(rep.Unplaced).To(BeEmpty())
			f := readKeys(ctx, keys...)
			Expect(samplesOf(f, data)).To(Equal([]int64{13, 32}))
			Expect(alignmentsOf(f, data)).To(Equal(copied))
		})

		It("Should not place the copy of a segment whose file is gone when a block of "+
			"the copy fails its check", func(ctx SpecContext) {
			old, _ := compacted(ctx, func() { flipSegment(data, 0) })
			id := segmentIDs(data)[0]
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Removed).To(removed(old))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:       data,
				Segment:   id,
				Bytes:     segment.BlockSize,
				Samples:   2,
				TimeRange: (13 * telem.SecondTS).Range(32*telem.SecondTS + 1),
				Reason: "the copy of a segment whose file is gone: the blocks of " +
					"its copy fail their checks",
			}}))
			Expect(samplesOf(readKeys(ctx, data), data)).To(BeEmpty())
		})

		It("Should list no copy of a segment whose file is gone when the file of "+
			"the copy is gone too", func(ctx SpecContext) {
			var id uint64
			old, _ := compacted(ctx, func() {
				id = segmentIDs(data)[0]
				Expect(fs.Remove(segmentPath(data, id))).To(Succeed())
			})
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Removed).To(removed(old, id))
			Expect(rep.Skipped).To(ContainElement(SatisfyAll(
				HaveField("Kind", "Replace"),
				HaveField("Reason", "the file of its copy is gone"),
			)))
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(samplesOf(readKeys(ctx, data), data)).To(BeEmpty())
		})

		// lostCopy writes the index and the data and damages the log. With clock false,
		// it writes both from 10 to 15 seconds in commits of two seconds, and deletes
		// 10 and 11 seconds of the data. With clock true, it writes the index from 8
		// seconds and the data from 10 seconds in a write of its own, and deletes 8 and
		// 9
		// seconds, which takes out no data, so the data keeps its segment. It waits for
		// the Replace that copies the segment of the data, or of the index, runs more,
		// and damages the frames of the commits of 12 and 13 seconds.
		lostCopy := func(ctx context.Context, clock bool, more func()) {
			GinkgoHelper()
			capped = []cesium.Option{cesium.WithFileSizeCap(extra + 48)}
			session(ctx, func(db *cesium.DB) {
				target, taken, from := data, keys[1:], telem.TimeStamp(10)
				if clock {
					target, taken, from = idx, keys, 8
					w, d := live(ctx, db, 8, idx), live(ctx, db, 10, data)
					stepFrame(ctx, w, frameAt(keys[:1], dense(8, 9)))
					for _, at := range []telem.TimeStamp{10, 12, 14} {
						step(ctx, w, keys[:1], at, at+1)
						step(ctx, d, keys[1:], at, at+1)
					}
					Expect(w.Close(ctx)).To(Succeed())
					Expect(d.Close(ctx)).To(Succeed())
				} else {
					commitFrames(ctx, db, keys, 10*telem.SecondTS,
						frameAt(keys, dense(10, 11)), frame(keys, 12, 13),
						frame(keys, 14, 15))
				}
				before := segmentIDs(target)
				del(ctx, db, taken, from, from+2)
				Eventually(func() []uint64 { return segmentIDs(target) }).
					ShouldNot(ContainElement(before[0]))
			})
			within(ctx, func(*cesium.DB) {})
			more()
			if clock {
				breakBetween(3, 4)
			} else {
				breakCommits(1)
			}
		}

		DescribeTable("Should read each sample of a copy and its clock when the gap "+
			"holds a commit of the copy",
			func(ctx SpecContext, clock bool, values ...int64) {
				lostCopy(ctx, clock, func() {})
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Unplaced).To(BeEmpty())
				Expect(rep.Untimed).To(BeEmpty())
				// The repair rebuilds the gap in the segment that the copy does not
				// take out.
				rebuilt := idx
				if clock {
					rebuilt = data
				}
				Expect(rep.Rebuilt).To(ContainElement(SatisfyAll(
					HaveField("Key", rebuilt),
					HaveField("Samples", int64(2)),
					HaveField(
						"TimeRange",
						(12*telem.SecondTS).Range(13*telem.SecondTS+1),
					),
				)))
				stamps, got := read(ctx)
				want := seconds(10, 11, 12, 13, 14, 15)
				if !clock {
					want = dense(10, 11, 12, 13, 14, 15)
				}
				Expect(stamps).To(Equal(want))
				Expect(got).To(Equal(values))
			},
			Entry("a copy of data", false, int64(12), int64(13), int64(14), int64(15)),
			Entry("a copy of the clock", true, int64(10), int64(11), int64(12),
				int64(13), int64(14), int64(15)),
		)

		It("Should take the unit of a segment with no Create from its copy", func(
			ctx SpecContext,
		) {
			units = map[cesium.ChannelKey]uint16{data: 7}
			capped = []cesium.Option{cesium.WithFileSizeCap(extra + 48)}
			var (
				name string
				old  []byte
			)
			session(ctx, func(db *cesium.DB) {
				commitFrames(ctx, db, keys, 10*telem.SecondTS,
					frameAt(keys, dense(10, 11)), frame(keys, 12, 13),
					frame(keys, 14, 15))
				before := segmentIDs(data)[0]
				name = segmentPath(data, before)
				old = MustSucceed(xfs.ReadFile(fs, name))
				del(ctx, db, keys[1:], 10, 12)
				Eventually(func() []uint64 { return segmentIDs(data) }).
					ShouldNot(ContainElement(before))
			})
			within(ctx, func(*cesium.DB) {})
			// A crash before the removal of the old file leaves it.
			Expect(xfs.WriteFile(fs, name, old)).To(Succeed())
			breakCommits(0)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.LostUnits).To(BeEmpty())
			Expect(rep.Skipped).ToNot(ContainElement(HaveField("Kind", "Replace")))
			f := readKeys(ctx, data)
			Expect(samplesOf(f, data)).To(Equal([]int64{12, 13, 14, 15}))
			Expect(f.Get(data).Series).To(HaveEach(HaveField("Unit", uint16(7))))
		})

		It("Should not place the data of a gap when the copy of its clock fails its "+
			"check", func(ctx SpecContext) {
			lostCopy(ctx, true, func() {
				// The copy is the last segment of the index.
				name := segmentPath(idx, slices.Max(segmentIDs(idx)))
				b := MustSucceed(xfs.ReadFile(fs, name))
				b[0] ^= 0xFF
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
			})
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(ContainElement(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(2)),
				HaveField("Reason", "its clock has no bytes in the gap"),
			)))
			_, got := read(ctx)
			Expect(got).NotTo(ContainElement(BeElementOf(int64(12), int64(13))))
		})

		It("Should read each sample of a segment that a lost commit grew, after "+
			"readable copies of its clock and its data", func(ctx SpecContext) {
			capped = []cesium.Option{cesium.WithFileSizeCap(extra + 48)}
			session(ctx, func(db *cesium.DB) {
				commitFrames(ctx, db, keys, 10*telem.SecondTS,
					frameAt(keys, append(seconds(10), dense(11, 12)...)),
					frame(keys, 13, 14))
				commitEach(ctx, db, keys, stretch(20, 1))
				oldIdx, oldData := segmentIDs(idx)[0], segmentIDs(data)[0]
				del(ctx, db, keys, 11, 13)
				Eventually(func() []uint64 { return segmentIDs(idx) }).
					ShouldNot(ContainElement(oldIdx))
				Eventually(func() []uint64 { return segmentIDs(data) }).
					ShouldNot(ContainElement(oldData))
			})
			within(ctx, func(*cesium.DB) {})
			// The second commit grew the pointer that the first one made.
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unrecovered).To(BeEmpty())
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Untimed).To(BeEmpty())
			expectRead(ctx, seconds(10, 13, 14, 20), []int64{10, 13, 14, 20})
		})

		It("Should not place it when the gap holds the delete of a segment of its "+
			"clock that a later Seal names", func(ctx SpecContext) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys[:1], stretch(10, 4))
				commitEach(ctx, db, keys[1:], stretch(13, 1))
				w := live(ctx, db, 30, idx)
				b := behind(ctx, db, 20, idx)
				step(ctx, b, keys[:1], 20, 21)
				Expect(b.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], stretch(20, 2))
				step(ctx, w, keys[:1], 30, 31)
				del(ctx, db, keys, 20, 22)
				step(ctx, w, keys[:1], 32)
				Expect(w.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], stretch(32, 1))
			})
			within(ctx, func(*cesium.DB) {})
			breakFrames("Tombstone", 0)
			breakBetween(2, 4)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(HaveExactElements(unplacedPair(freeStamp)))
			expectRead(ctx, seconds(10, 11, 12, 13, 30, 31, 32), []int64{13, 32})
		})

		It("Should not place it when the gap made a segment of its clock that a later "+
			"delete took out with stamps from before the gap", func(ctx SpecContext) {
			// The commit at 15 to 19 seconds fills a segment, so its Seal is in the gap
			// too, and the delete takes out that segment and the stamp at 14 seconds.
			// Only the alignments show it: the commit at 22 seconds lies seven samples
			// into its stretch, and the gap holds two.
			capped = append(capped, cesium.WithFileSizeCap(40))
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys[:1], stretch(10, 5))
				commitEach(ctx, db, keys[1:], stretch(14, 1))
				w := live(ctx, db, 15, idx)
				step(ctx, w, keys[:1], stretch(15, 5)...)
				step(ctx, w, keys[:1], 20, 21)
				commitEach(ctx, db, keys[1:], stretch(15, 2))
				step(ctx, w, keys[:1], 22)
				Expect(w.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], stretch(17, 1))
				commitEach(ctx, db, keys[1:], stretch(22, 1))
				del(ctx, db, keys, 14, 20)
			})
			within(ctx, func(*cesium.DB) {})
			Expect(segmentIDs(idx)).To(HaveLen(2))
			breakBetween(2, 4)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveExactElements(HaveField("Key", idx)))
			Expect(rep.Unplaced).To(ContainElement(unplacedPair(doubted(data, 14, 20))))
			expectRead(ctx, seconds(10, 11, 12, 13, 20, 21, 22), []int64{22})
		})

		It("Should not place it when a full segment that its clock lost is gone", func(
			ctx SpecContext,
		) {
			// Only the alignments show that segment, at 15 to 19 seconds: the commit at
			// 22 seconds lies seven samples past the stamp at 14 seconds, and the gap
			// holds two.
			capped = append(capped, cesium.WithFileSizeCap(40))
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys[:1], stretch(10, 5))
				commitEach(ctx, db, keys[1:], stretch(14, 1))
				w := live(ctx, db, 15, idx)
				step(ctx, w, keys[:1], stretch(15, 5)...)
				step(ctx, w, keys[:1], 20, 21)
				commitEach(ctx, db, keys[1:], stretch(15, 2))
				step(ctx, w, keys[:1], 22)
				Expect(w.Close(ctx)).To(Succeed())
				commitEach(ctx, db, keys[1:], stretch(17, 1))
			})
			Expect(fs.Remove(segmentPath(idx, segmentIDs(idx)[1]))).To(Succeed())
			breakBetween(2, 4)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(ContainElement(unplacedPair(unproven)))
			expectRead(ctx, seconds(10, 11, 12, 13, 14, 20, 21, 22), []int64{14})
		})

		DescribeTable(
			"Should not place it when its clock has a file that only a later gap names",
			func(ctx SpecContext, empty bool) {
				var made []uint64
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 4))
					w := live(ctx, db, later, idx)
					b := behind(ctx, db, 50, idx)
					known := segmentIDs(idx)
					step(ctx, b, keys[:1], 50, 51)
					made = slices.DeleteFunc(segmentIDs(idx), func(id uint64) bool {
						return slices.Contains(known, id)
					})
					step(ctx, w, keys[:1], later, later+1)
					commitEach(ctx, db, keys[1:], stretch(50, 2))
					step(ctx, w, keys[:1], later+2)
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{later + 2})
					step(ctx, b, keys[:1], 52)
					step(ctx, b, keys[:1], 53)
					Expect(b.Close(ctx)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
				})
				Expect(made).To(HaveLen(1))
				if empty {
					Expect(xfs.WriteFile(fs, segmentPath(idx, made[0]), nil)).
						To(Succeed())
				}
				breakBetween(1, 3)
				// The first Commit of the older writer after those.
				breakCommits(3)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(2))
				Expect(rep.Unplaced).To(ContainElement(unplacedPair(freeStamp)))
				_, values := read(ctx)
				Expect(values).To(Equal([]int64{10, 11, 12, 13, 102}))
			},
			Entry("and it has stamps that the data can have", false),
			Entry("and it is empty, so nothing shows which stamps it had", true),
		)

		It("Should place it when a later record names a segment that the log makes "+
			"after the gap", func(ctx SpecContext) {
			// The first three commits fill a segment of each channel.
			capped = append(capped, cesium.WithFileSizeCap(40))
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, stretch(10, 2), stretch(12, 2),
					stretch(14, 1), stretch(15, 1))
			})
			Expect(segmentIDs(idx)).To(HaveLen(2))
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(BeEmpty())
			expectRead(ctx, seconds(numbers(10, 6)...), numbers(10, 6))
		})

		It("Should place it when deletes between two gaps took out a segment of its "+
			"clock", func(ctx SpecContext) {
			// The commit at 50 seconds fills its segment of the clock.
			capped = append(capped, cesium.WithFileSizeCap(40))
			session(ctx, func(db *cesium.DB) {
				w := live(ctx, db, later, keys...)
				step(ctx, w, keys, later)
				b := behind(ctx, db, 50, idx)
				step(ctx, b, keys[:1], stretch(50, 5)...)
				Expect(b.Close(ctx)).To(Succeed())
				commitOn(ctx, db, GenerateChannelKey(),
					func(next telem.TimeStamp) bool { return next > 3 })
				step(ctx, w, keys, later+1)
				// The first delete names the segment, and the second takes it out.
				for _, tr := range []telem.TimeRange{
					(52 * telem.SecondTS).Range(53 * telem.SecondTS),
					(50 * telem.SecondTS).Range(55 * telem.SecondTS),
				} {
					Expect(db.DeleteTimeRange(ctx, keys[:1], nil, tr)).To(Succeed())
				}
				step(ctx, w, keys, later+2)
				step(ctx, w, keys, later+3)
				Expect(w.Close(ctx)).To(Succeed())
			})
			within(ctx, func(*cesium.DB) {})
			Expect(segmentIDs(idx)).To(HaveLen(1))
			// The second commit of the other channel, and that at 102 seconds.
			breakCommits(3, 6)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(2))
			Expect(rep.Unplaced).To(BeEmpty())
			expectRead(
				ctx,
				seconds(numbers(int64(later), 4)...),
				numbers(int64(later), 4),
			)
		})

		It("Should place it when a later delete took out only data that the gap made",
			func(ctx SpecContext) {
				other := GenerateChannelKey()
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, append(keys, other), stretch(10, 2),
						stretch(12, 2))
					Expect(db.Delete([]cesium.ChannelKey{other})).To(Succeed())
					Expect(
						db.WaitRemoved(ctx, []cesium.ChannelKey{other}),
					).To(Succeed())
				}, other)
				within(ctx, func(*cesium.DB) {})
				Expect(fs.Exists(strconv.FormatUint(uint64(other), 10))).To(BeFalse())
				breakCommits(0)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unplaced).To(BeEmpty())
				expectRead(ctx, seconds(10, 11, 12, 13), numbers(10, 4))
			},
		)

		It("Should place it when a later delete took out lost stamps of its clock "+
			"that are older than its last one before the gap", func(ctx SpecContext) {
			// The commit at 50 to 52 seconds fills its segment, so no later record
			// names that one.
			capped = append(capped, cesium.WithFileSizeCap(24))
			session(ctx, func(db *cesium.DB) {
				w := live(ctx, db, later, keys...)
				step(ctx, w, keys, later)
				b := behind(ctx, db, 50, idx)
				step(ctx, b, keys[:1], stretch(50, 3)...)
				step(ctx, w, keys, later+1)
				Expect(b.Close(ctx)).To(Succeed())
				del(ctx, db, keys, 50, 53)
				step(ctx, w, keys, later+2)
				Expect(w.Close(ctx)).To(Succeed())
			})
			within(ctx, func(*cesium.DB) {})
			Expect(segmentIDs(idx)).To(HaveLen(1))
			breakBetween(1, 2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(BeEmpty())
			expectRead(ctx, seconds(100, 101, 102), []int64{100, 101, 102})
		})

		DescribeTable(
			"Should place it when a later delete took out only known stamps of its "+
				"clock",
			func(
				ctx SpecContext,
				fileCap telem.Size,
				start, end telem.TimeStamp,
				stamps ...int64,
			) {
				// With a cap of 32 bytes, the commits at 10 and 14 seconds each fill a
				// segment.
				capped = append(capped, cesium.WithFileSizeCap(fileCap))
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(later, 2))
					commitEach(ctx, db, keys, stretch(10, 4), stretch(14, 4),
						stretch(18, 2), stretch(20, 1))
					del(ctx, db, keys, start, end)
				})
				breakCommits(3)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).ToNot(BeEmpty())
				Expect(rep.Unplaced).To(BeEmpty())
				expectRead(ctx, seconds(stamps...), stamps)
			},
			Entry("in one segment", 32*telem.Byte, telem.TimeStamp(11),
				telem.TimeStamp(13), int64(10), int64(13), int64(14), int64(15),
				int64(16), int64(17), int64(18), int64(19), int64(20), int64(100),
				int64(101)),
			Entry("and one that the gap added to their segment", telem.Megabyte,
				telem.TimeStamp(16), telem.TimeStamp(19), int64(10), int64(11),
				int64(12), int64(13), int64(14), int64(15), int64(19), int64(20),
				int64(100), int64(101)),
			Entry("and each one that the gap made", 32*telem.Byte, telem.TimeStamp(11),
				telem.TimeStamp(20), int64(10), int64(20), int64(100), int64(101)),
			Entry("after its next Commit", 32*telem.Byte, telem.TimeStamp(20),
				later+1, int64(10), int64(11), int64(12), int64(13), int64(14),
				int64(15), int64(16), int64(17), int64(18), int64(19), int64(101)),
		)

		// Each entry loses a commit of both channels in its first gap or none of them,
		// then the Creates of their second segments with the first commit of those.
		DescribeTable("Should place the samples of a second gap",
			func(ctx SpecContext, size int, write func(
				ctx context.Context,
				db *cesium.DB,
			), n, m int,
			) {
				capped = append(capped, cesium.WithFileSizeCap(telem.Size(size)))
				session(ctx, func(db *cesium.DB) { write(ctx, db) })
				Expect(segmentIDs(idx)).To(HaveLen(2))
				breakCommits(n, m)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(2))
				Expect(rep.Unplaced).To(BeEmpty())
				stamps, values := read(ctx)
				Expect(stamps).To(Equal(seconds(numbers(10, len(stamps))...)))
				Expect(values).To(Equal(numbers(10, len(stamps))))
				Expect(len(stamps)).To(BeNumerically(">=", 7))
			},
			Entry("when the first one lost no sample of its clock", 32,
				func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 2))
					commitOn(ctx, db, GenerateChannelKey(),
						func(next telem.TimeStamp) bool { return next > 3 })
					commitEach(ctx, db, keys, stretch(12, 2))
					commitEach(ctx, db, keys, stretch(14, 2), stretch(16, 1))
				}, 2, 5),
			Entry("and those of the first one", 48,
				func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 2), stretch(12, 2),
						stretch(14, 2))
					commitEach(ctx, db, keys, stretch(16, 2), stretch(18, 1))
				}, 1, 3),
		)

		DescribeTable(
			"Should not place it when it is of older stamps and in a new segment",
			func(ctx SpecContext, together bool) {
				// The sample at 100 seconds fills the first segment of data, so the one
				// at 12 seconds makes a new one.
				capped = append(capped, cesium.WithFileSizeCap(24))
				source := GenerateChannelKey()
				session(ctx, func(db *cesium.DB) {
					both := []cesium.ChannelKey{idx, source}
					commitEach(ctx, db, both, stretch(10, 4))
					commitEach(ctx, db, keys[1:], stretch(10, 2))
					w := live(ctx, db, later, idx)
					step(ctx, w, keys[:1], later)
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{later})
					step(ctx, w, keys[:1], later+1)
					Expect(w.Close(ctx)).To(Succeed())
					if together {
						commitEach(ctx, db, keys[1:], []telem.TimeStamp{12})
						commitEach(ctx, db, keys, []telem.TimeStamp{later + 2})
						return
					}
					timeOf := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:  dataTypes,
						Groups: []cesium.Group{{TimeOf: source, Keys: keys[1:]}},
						Start:  12 * telem.SecondTS,
					}))
					step(ctx, timeOf, keys, 12)
					commitEach(ctx, db, both, []telem.TimeStamp{later + 2})
					step(ctx, timeOf, keys, later+2)
					Expect(timeOf.Close(ctx)).To(Succeed())
				}, source)
				breakBetween(4, 5)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(HaveExactElements(HaveField("Key", idx)))
				Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField("Samples", BeEquivalentTo(1)),
					HaveField("Reason", freeStamp),
				)))
				expectRead(
					ctx,
					seconds(10, 11, 12, 13, 100, 101, 102),
					[]int64{10, 11, 100, 102},
				)
			},
			Entry("that a writer of data alone goes on with", false),
			// The last frame names the segment of 12 seconds and the clock.
			Entry("that a writer of its clock goes on with", true),
		)

		It("Should not place a new segment of a key that starts after its clock", func(
			ctx SpecContext,
		) {
			// No sample of data has the stamp of 10 seconds. Its writer fills its first
			// segment at 14 seconds, so the frame of 15 seconds makes its second one.
			// Another writer can have made that one, with the sample of 10 seconds.
			capped = append(capped, cesium.WithFileSizeCap(24))
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys[:1], stretch(10, 1))
				commitEach(ctx, db, keys, stretch(12, 1), stretch(13, 1),
					stretch(14, 1), stretch(15, 1), stretch(16, 1), stretch(17, 1))
			})
			Expect(segmentIDs(data)).To(HaveLen(2))
			breakBetween(4, 4)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Rebuilt).To(HaveExactElements(HaveField("Key", idx)))
			Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", BeEquivalentTo(1)),
				HaveField("Reason", freeStamp),
			)))
			expectRead(
				ctx,
				seconds(append([]int64{10}, numbers(12, 6)...)...),
				[]int64{12, 13, 14, 16, 17},
			)
		})

		It(
			"Should not place it in a new segment when a later delete can have taken an "+
				"older stamp of its clock",
			func(ctx SpecContext) {
				// Both channels have a sample at 10 seconds. The log does not keep what
				// a delete took, so the delete of 9 to 11 seconds can have taken the
				// stamp of the sample in the new segment of data.
				capped = append(capped, cesium.WithFileSizeCap(24))
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 1))
					commitEach(ctx, db, keys, stretch(12, 1), stretch(13, 1),
						stretch(14, 1), stretch(15, 1), stretch(16, 1), stretch(17, 1))
					del(ctx, db, keys, 9, 11)
				})
				breakBetween(3, 3)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Rebuilt).To(HaveExactElements(HaveField("Key", idx)))
				Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField("Samples", BeEquivalentTo(1)),
					HaveField("Reason", doubted(data, 9, 11)),
				)))
				expectRead(ctx, seconds(numbers(12, 6)...), []int64{12, 13, 15, 16, 17})
			},
		)

		It("Should place it when a Commit of another clock names a segment that a "+
			"later Create makes, and a segment of data whose file is gone", func(
			ctx SpecContext,
		) {
			// The frames of 15 seconds of both clocks are bad. The other clock fills
			// its second segment at 15 seconds, so its frame of 16 seconds makes its
			// third one. That frame names it and the second segment of more, which the
			// bad frame made and whose file is gone.
			clock, more := GenerateChannelKey(), GenerateChannelKey()
			capped = append(capped, cesium.WithFileSizeCap(24))
			commit := func(w *cesium.Writer, fr cesium.Frame) {
				GinkgoHelper()
				MustSucceed2(w.Write(ctx, fr, nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
			}
			session(ctx, func(db *cesium.DB) {
				dataTypes[clock] = telem.TimestampT
				dataTypes[more] = telem.Int64T
				writer := func(
					start telem.TimeStamp,
					chs ...cesium.ChannelKey,
				) *cesium.Writer {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    dataTypes,
						Clock:    clock,
						Channels: chs,
						Start:    start * telem.SecondTS,
					}))
				}
				commitEach(ctx, db, keys, stretch(10, 1))
				w := writer(10, clock)
				commit(w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10, 11)))
				Expect(w.Close(ctx)).To(Succeed())
				a, b := live(ctx, db, 12, keys...), writer(12, clock, more)
				for s := telem.TimeStamp(12); s <= 17; s++ {
					step(ctx, a, keys, s)
					commit(b, telem.MultiFrame(
						[]cesium.ChannelKey{clock, more},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(s),
							telem.NewSeries([]int64{int64(s)}),
						},
					))
				}
				Expect(a.Close(ctx)).To(Succeed())
				Expect(b.Close(ctx)).To(Succeed())
			})
			Expect(segmentIDs(clock)).To(HaveLen(3))
			segs := segmentIDs(more)
			Expect(segs).To(HaveLen(2))
			Expect(fs.Remove(segmentPath(more, segs[1]))).To(Succeed())
			breakBetween(8, 9)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unplaced).To(BeEmpty())
			stamps, values := read(ctx)
			all := append([]int64{10}, numbers(12, 6)...)
			Expect(stamps).To(Equal(seconds(all...)))
			Expect(values).To(Equal(all))
		})

		It(
			"Should not place it when an earlier gap holds stamps that the repair "+
				"does not place",
			func(ctx SpecContext) {
				// The commit at 12 and 13 seconds fills the first segment of the clock,
				// so no later Commit names it.
				capped = append(capped, cesium.WithFileSizeCap(48))
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(8, 4))
					commitEach(ctx, db, keys[1:], stretch(9, 2))
					commitEach(ctx, db, keys[:1], stretch(12, 2))
					commitEach(ctx, db, keys[1:], stretch(11, 1))
					commitLost(ctx, db, stretch(12, 2)...)
				})
				clocks := segmentIDs(idx)
				Expect(clocks).To(HaveLen(2))
				name := segmentPath(idx, clocks[0])
				b := MustSucceed(xfs.ReadFile(fs, name))
				b[32] ^= 1
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				breakBetween(4, 5)
				breakCommits(2)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Segment", clocks[1]),
				)))
				Expect(rep.Unplaced).To(ContainElement(unplacedPair(freeStamp)))
			},
		)

		It("Should place it when it follows the stamps that an earlier gap holds",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					w := live(ctx, db, later, idx)
					step(ctx, w, keys[:1], later)
					b := behind(ctx, db, 10, idx)
					step(ctx, b, keys[:1], 10)
					step(ctx, w, keys[:1], later+1)
					step(ctx, b, keys[:1], 11)
					step(ctx, w, keys[:1], later+2)
					step(ctx, b, keys[:1], 12)
					Expect(b.Close(ctx)).To(Succeed())
					for s := later + 2; s < later+5; s++ {
						if s > later+2 {
							step(ctx, w, keys[:1], s)
						}
						commitEach(ctx, db, keys[1:], []telem.TimeStamp{s})
					}
					Expect(w.Close(ctx)).To(Succeed())
				})
				breakCommits(2, 3, 7, 8)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unplaced).To(HaveLen(2))
				Expect(rep.Unplaced).To(HaveEach(HaveField("Key", idx)))
				expectRead(
					ctx,
					seconds(10, 12, 100, 102, 103, 104),
					[]int64{102, 103, 104},
				)
			},
		)

		It(
			"Should not place it when a segment that lost stamps in an earlier gap is "+
				"gone",
			func(ctx SpecContext) {
				// The lost commit of the clock fills its first segment.
				capped = append(capped, cesium.WithFileSizeCap(40))
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(10, 3))
					commitEach(ctx, db, keys[1:], stretch(10, 1))
					commitEach(ctx, db, keys[:1], stretch(13, 2))
					commitEach(ctx, db, keys[1:], stretch(12, 1))
					commitLost(ctx, db, stretch(13, 2)...)
				})
				clocks := segmentIDs(idx)
				Expect(clocks).To(HaveLen(2))
				Expect(fs.Remove(segmentPath(idx, clocks[0]))).To(Succeed())
				breakBetween(4, 5)
				breakCommits(2)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).
					To(HaveExactElements(HaveField("Segment", clocks[0])))
				Expect(rep.Unplaced).To(ContainElement(unplacedPair(freeStamp)))
				expectRead(ctx, seconds(100, 101, 102), []int64{102})
			},
		)

		It(
			"Should not place it when an earlier delete took out a segment that is "+
				"gone, with stamps that it can have",
			func(ctx SpecContext) {
				// The first segment of the clock is full and holds 30 to 32 seconds,
				// which have no data. The first delete splits its range, so that the
				// commit at 25 seconds fits. The first gap loses the second delete, so
				// the repair skips the commits of 12 to 17 seconds. The last delete
				// cuts the data at 12 to 15 seconds, so the repair cuts the old data
				// at 10 and 18 seconds, whose clock is gone.
				capped = append(capped, cesium.WithFileSizeCap(48))
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys[:1],
						[]telem.TimeStamp{10, 18, 20, 30, 31, 32},
					)
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{10, 18})
					del(ctx, db, keys[:1], 20, 21)
					del(ctx, db, keys, 12, 19)
					commitEach(ctx, db, keys, stretch(12, 4))
					commitEach(ctx, db, keys[:1], stretch(16, 2))
					commitEach(ctx, db, keys, []telem.TimeStamp{25})
					del(ctx, db, keys[1:], 13, 15)
					commitLost(ctx, db, stretch(30, 2)...)
				})
				clocks := segmentIDs(idx)
				Expect(clocks).To(HaveLen(3))
				Expect(fs.Remove(segmentPath(idx, clocks[0]))).To(Succeed())
				breakBetween(5, 6)
				breakFrames("Tombstone", 1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).
					To(HaveExactElements(HaveField("Segment", clocks[0])))
				Expect(rep.Unplaced).To(ContainElement(unplacedPair(freeStamp)))
				expectRead(ctx, seconds(25, 100, 101, 102), []int64{25, 102})
			},
		)

		It("Should place it when its channel has the older stamps in other segments",
			func(ctx SpecContext) {
				// Each of the first two commits of data fills a segment.
				capped = append(capped, cesium.WithFileSizeCap(40))
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(8, 14))
					commitEach(ctx, db, keys[1:], stretch(12, 5))
					commitEach(ctx, db, keys[1:], stretch(17, 5))
					commitEach(ctx, db, keys[1:], stretch(10, 2))
					commitEach(ctx, db, keys, []telem.TimeStamp{later},
						[]telem.TimeStamp{later + 1})
				})
				breakCommits(4)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unplaced).To(BeEmpty())
				_, values := read(ctx)
				Expect(values).To(Equal(append(numbers(10, 12), 100, 101)))
			},
		)

		It("Should place it when only later stamps of its clock have no sample of it",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					w := live(ctx, db, later, idx)
					step(ctx, w, keys[:1], later)
					b := behind(ctx, db, 10, keys...)
					step(ctx, b, keys, 10, 11)
					step(ctx, b, keys, 12, 13)
					step(ctx, b, keys, 14)
					Expect(b.Close(ctx)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
				})
				breakCommits(2)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unplaced).To(BeEmpty())
				_, values := read(ctx)
				Expect(values).To(Equal(numbers(10, 5)))
			},
		)

		// Each entry loses one commit of both channels at 100 and 101 seconds, which
		// starts a stretch.
		DescribeTable(
			"Should place it when, of the stamps before it, its channel lacks",
			func(
				ctx SpecContext,
				write func(ctx context.Context, db *cesium.DB),
				n int,
				stamps, values []int64,
			) {
				session(ctx, func(db *cesium.DB) {
					write(ctx, db)
					commitEach(ctx, db, keys, []telem.TimeStamp{later, later + 1},
						[]telem.TimeStamp{later + 2})
				})
				breakCommits(n)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unplaced).To(BeEmpty())
				placed := func(key cesium.ChannelKey) OmegaMatcher {
					return SatisfyAll(
						HaveField("Key", key),
						HaveField("Samples", BeEquivalentTo(2)),
					)
				}
				Expect(rep.Rebuilt).To(ConsistOf(placed(idx), placed(data)))
				expectRead(ctx, seconds(stamps...), values)
			},
			Entry("none",
				func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys, []telem.TimeStamp{10, 11})
				}, 1, []int64{10, 11, 100, 101, 102}, []int64{10, 11, 100, 101, 102}),
			Entry("only those before its first sample",
				func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys[:1], stretch(10, 4))
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{13})
				}, 2, []int64{10, 11, 12, 13, 100, 101, 102},
				[]int64{13, 100, 101, 102}),
			Entry("only those that a delete took out",
				func(ctx context.Context, db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 4))
					del(ctx, db, keys[1:], 10, 13)
				}, 1, []int64{10, 11, 12, 13, 100, 101, 102},
				[]int64{13, 100, 101, 102}),
		)

		It("Should not place it when an earlier repair set aside a file of its clock",
			func(ctx SpecContext) {
				write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
					[]telem.TimeStamp{14})
				name := segmentPath(idx, 0xff) + ".unrecovered"
				Expect(xfs.WriteFile(fs, name, make([]byte, 70))).To(Succeed())
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(HaveExactElements(HaveField("Key", idx)))
				Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField("Reason", aside),
				)))
			})

		It("Should place it when the file of its clock that no record names is empty",
			func(ctx SpecContext) {
				write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
					[]telem.TimeStamp{14})
				Expect(xfs.WriteFile(fs, segmentPath(idx, 0xff), nil)).To(Succeed())
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unrecovered).To(BeEmpty())
				Expect(rep.Unplaced).To(BeEmpty())
				expectRead(ctx, seconds(10, 11, 12, 13, 14), numbers(10, 5))
			})

		// In each entry, two lost commits have as many samples: one of both channels in
		// the first segment of the clock, and one of the clock alone in its second. The
		// next Commit of the data is of the second.
		DescribeTable("Should not place it when its clock has another segment that "+
			"the repair cannot read",
			func(ctx SpecContext, ended bool, harm func(clock string)) {
				session(ctx, func(db *cesium.DB) {
					b := behind(ctx, db, 10, keys...)
					step(ctx, b, keys, 10, 11)
					w := live(ctx, db, later, idx)
					step(ctx, w, keys[:1], later, later+1)
					step(ctx, b, keys, 12, 13)
					step(ctx, w, keys[:1], later+2)
					Expect(b.Close(ctx)).To(Succeed())
					if ended {
						// w holds the second segment, so this writer takes the first.
						b = behind(ctx, db, 14, idx)
						step(ctx, b, keys[:1], 14)
						Expect(b.Close(ctx)).To(Succeed())
					}
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{later + 2})
				})
				clocks, datas := segmentIDs(idx), segmentIDs(data)
				Expect(clocks).To(HaveLen(2))
				Expect(datas).To(HaveLen(1))
				breakBetween(1, 2)
				harm(segmentPath(idx, clocks[0]))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Segment", clocks[1]),
					HaveField("Samples", BeEquivalentTo(2)),
				)))
				Expect(rep.Unplaced).To(ContainElement(Equal(cesium.RepairExtent{
					Key:     data,
					Segment: datas[0],
					Bytes:   16,
					Samples: 2,
					Reason: "another segment of its clock, which the repair cannot " +
						"read, can hold its stamps",
				})))
				db := MustSucceed(open(ctx))
				stop := StartRun(db.Run)
				f := MustSucceed(db.Read(
					ctx,
					(later * telem.SecondTS).Range(telem.TimeStampMax),
					keys...,
				))
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				Expect(samplesOf(f, idx)).To(Equal(seconds(100, 101, 102)))
				Expect(samplesOf(f, data)).To(Equal([]int64{102}))
			},
			Entry("as no later record ends it", false, func(string) {}),
			Entry("as its file is gone", false, func(clock string) {
				Expect(fs.Remove(clock)).To(Succeed())
			}),
			Entry("as its last block fails its check", true, func(clock string) {
				b := MustSucceed(xfs.ReadFile(fs, clock))
				b[0] ^= 0xFF
				Expect(xfs.WriteFile(fs, clock, b)).To(Succeed())
			}),
		)
	})

	Describe("A gap whose clock segment file is gone", func() {
		var other cesium.ChannelKey
		BeforeEach(func() { other = GenerateChannelKey() })

		// gone waits until the file of segment id of key is gone.
		gone := func(key cesium.ChannelKey, id uint64) {
			GinkgoHelper()
			Eventually(func() []uint64 { return segmentIDs(key) }).
				ShouldNot(ContainElement(id))
		}
		// shape is what a spec does around the writes of copied.
		type shape struct {
			// deleted is true to delete 12 and 13 seconds of the data after the writes.
			deleted bool
			// before runs after the delete of the data and before the delete that makes
			// a Replace copy the clock segment, and after runs after that Replace.
			before, after func(ctx context.Context, db *cesium.DB)
		}
		// copied writes the index from 6 seconds and the data from 10 seconds, each in
		// a write of its own, in commits of two seconds, so the first segment of the
		// index holds 6 to 13 seconds and is full. Commits 3 and 4, of 12 and 13
		// seconds, are the gap. It then deletes 6 to 9 seconds of both, so a Replace
		// copies the segment of the index and its file goes. It returns the samples of
		// the data before it damages the log.
		copied := func(ctx context.Context, sh shape) []int64 {
			GinkgoHelper()
			capped = []cesium.Option{
				cesium.WithFileSizeCap(extra + 64),
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.25}),
			}
			session(ctx, func(db *cesium.DB) {
				w, d := live(ctx, db, 6, idx), live(ctx, db, 10, data)
				stepFrame(ctx, w, frameAt(keys[:1], dense(6, 7, 8, 9)))
				for _, at := range []telem.TimeStamp{10, 12, 14} {
					step(ctx, w, keys[:1], at, at+1)
					step(ctx, d, keys[1:], at, at+1)
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(d.Close(ctx)).To(Succeed())
				clock := segmentIDs(idx)[0]
				if sh.deleted {
					del(ctx, db, keys[1:], 12, 14)
				}
				if sh.before != nil {
					sh.before(ctx, db)
				}
				del(ctx, db, keys, 6, 10)
				gone(idx, clock)
				if sh.after != nil {
					sh.after(ctx, db)
				}
			})
			_, values := read(ctx)
			breakBetween(3, 4)
			return values
		}
		// overwrite writes the data again at 12 and 13 seconds, with the values 112 and
		// 113.
		overwrite := func(ctx context.Context, db *cesium.DB) {
			GinkgoHelper()
			w := live(ctx, db, 12, data)
			MustSucceed2(w.Write(
				ctx,
				telem.UnaryFrame(data, telem.NewSeries([]int64{112, 113})),
				nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		}
		// paired returns the value of each sample of data in f with the second of its
		// stamp, in read order.
		paired := func(f cesium.Frame) (values, at []int64) {
			GinkgoHelper()
			stamps := make(map[telem.Alignment]int64)
			for _, s := range f.Get(idx).Series {
				for i := range int(s.Len()) {
					stamps[s.Alignment.AddSamples(uint32(i))] = MustSucceed(
						telem.ValueAs[int64](s, i),
					) / int64(telem.SecondTS)
				}
			}
			for _, s := range f.Get(data).Series {
				for i := range int(s.Len()) {
					a := s.Alignment.AddSamples(uint32(i))
					stamp, ok := stamps[a]
					Expect(ok).To(BeTrue(), "no stamp at alignment %v", a)
					values = append(values, MustSucceed(telem.ValueAs[int64](s, i)))
					at = append(at, stamp)
				}
			}
			return values, at
		}
		// listed returns the number of samples of data that rep lists.
		listed := func(rep cesium.Report) (n int64) {
			for _, r := range slices.Concat(rep.Unplaced, rep.Untimed) {
				if r.Key == data {
					n += r.Samples
				}
			}
			return n
		}
		// crashes are the crashes of each step of a repair: one that keeps nothing that
		// is not durable, one that keeps all of it, and 32 keyed crashes that each keep
		// a part.
		crashes := make([]fault.CrashConfig, 0, 34)
		crashes = append(
			crashes,
			fault.CrashConfig{},
			fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
		)
		for key := range uint64(32) {
			cfg := fault.CrashConfig{RunKey: key}
			switch key % 4 {
			case 0:
				cfg.EntrySurvivalRate, cfg.DataSurvivalRate, cfg.TornRate = 0.5, 0.5, 0.2
			case 1:
				cfg.EntrySurvivalRate, cfg.DataSurvivalRate = 0.5, 0.5
				cfg.EntriesOrdered = true
			case 2:
				cfg.EntrySurvivalRate, cfg.DataSurvivalRate, cfg.TornRate = 1, 0.3, 0.5
			case 3:
				cfg.EntrySurvivalRate, cfg.DataSurvivalRate, cfg.TornRate = 0.2, 0.8, 0.1
			}
			crashes = append(crashes, cfg)
		}

		It("Should place the data of the gap at the stamps that the copy of its clock "+
			"holds", func(ctx SpecContext) {
			before := copied(ctx, shape{})
			Expect(before).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unplaced).To(BeEmpty())
			stamps, values := read(ctx)
			Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14, 15)))
			Expect(values).To(Equal(before), "report: %+v", rep)
		})

		DescribeTable("Should rebuild a gap from the progressions of a clock copy",
			func(ctx SpecContext, before int) {
				from := telem.TimeStamp(before + 1)
				session(ctx, func(db *cesium.DB) {
					w := live(ctx, db, 1, keys...)
					step(ctx, w, keys, stretch(1, before)...)
					old := segmentIDs(idx)[0]
					step(ctx, w, keys, from, from+1)
					step(ctx, w, keys, stretch(from+2, 16_384-before-2)...)
					Expect(w.Close(ctx)).To(Succeed())
					commitEach(ctx, db, keys, []telem.TimeStamp{1 << 22})
					gone(idx, old)
				})
				breakCommits(1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Unplaced).To(BeEmpty())
				Expect(rep.Untimed).To(BeEmpty())
				tr := (from * telem.SecondTS).Range((from + 2) * telem.SecondTS)
				values, at := paired(readRange(ctx, tr, keys...))
				Expect(values).To(Equal([]int64{int64(from), int64(from + 1)}))
				Expect(at).To(Equal(values))
			},
			Entry("when the raw offset lies inside the encoded file", 2),
			Entry("when the raw offset reaches the end of the encoded file", 8_192),
		)

		DescribeTable("Should not bring back the samples of the gap that a later "+
			"delete took out",
			func(ctx SpecContext, sh shape, want []int64) {
				sh.deleted = true
				before := copied(ctx, sh)
				Expect(before).To(Equal(want))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Unplaced).To(BeEmpty())
				stamps, values := read(ctx)
				Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14, 15)))
				Expect(values).To(Equal(want), "report: %+v", rep)
			},
			Entry("with no later write at their stamps", shape{},
				[]int64{10, 11, 14, 15}),
			Entry("with a later write at their stamps before the copy of the clock",
				shape{before: overwrite}, []int64{10, 11, 112, 113, 14, 15}),
			Entry("with a later write at their stamps after the copy of the clock",
				shape{after: overwrite}, []int64{10, 11, 112, 113, 14, 15}),
		)

		It("Should list the data of the gap, and keep a later write, when the copy of "+
			"its clock lacks an alignment of the gap", func(ctx SpecContext) {
			// The delete of 13 seconds takes its stamp out of the clock segment before
			// the Replace copies it.
			before := copied(
				ctx,
				shape{before: func(ctx context.Context, db *cesium.DB) {
					del(ctx, db, keys, 13, 14)
					w := live(ctx, db, 13, keys...)
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(13),
						telem.NewSeries([]int64{113}),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				}},
			)
			Expect(before).To(Equal([]int64{10, 11, 12, 113, 14, 15}))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(2)),
				HaveField(
					"Reason",
					"it holds another number of samples than its clock",
				),
			)))
			stamps, values := read(ctx)
			Expect(stamps).To(Equal(seconds(10, 11, 12, 13, 14, 15)))
			Expect(values).To(Equal([]int64{10, 11, 113, 14, 15}), "report: %+v", rep)
		})

		DescribeTable("Should change nothing on a second repair",
			func(ctx SpecContext, sh shape) {
				copied(ctx, sh)
				MustSucceed(repair(ctx, yes))
				snap := snapshotFS(fs)
				rep := MustSucceed(repair(ctx, func(r cesium.Report) bool {
					Fail(fmt.Sprintf("confirm called on a repaired root: %+v", r))
					return false
				}))
				Expect(rep.BadFrames).To(BeEmpty())
				Expect(rep.Repaired).To(BeFalse())
				Expect(snapshotFS(fs)).To(Equal(snap))
			},
			Entry("after it places the gap", shape{}),
			Entry("after it keeps a later write at the stamps of the gap",
				shape{deleted: true, after: overwrite}),
		)

		It("Should place the data of two channels of the gap", func(ctx SpecContext) {
			capped = []cesium.Option{
				cesium.WithFileSizeCap(extra + 64),
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.25}),
			}
			session(ctx, func(db *cesium.DB) {
				w := live(ctx, db, 6, idx)
				d, o := live(ctx, db, 10, data), live(ctx, db, 10, other)
				stepFrame(ctx, w, frameAt(keys[:1], dense(6, 7, 8, 9)))
				for _, at := range []telem.TimeStamp{10, 12, 14} {
					step(ctx, w, keys[:1], at, at+1)
					step(ctx, d, keys[1:], at, at+1)
					step(ctx, o, []cesium.ChannelKey{other}, at, at+1)
				}
				for _, wr := range []*cesium.Writer{w, d, o} {
					Expect(wr.Close(ctx)).To(Succeed())
				}
				clock := segmentIDs(idx)[0]
				del(ctx, db, []cesium.ChannelKey{idx, data, other}, 6, 10)
				gone(idx, clock)
			}, other)
			// Commits 4 to 6 hold 12 and 13 seconds of the three channels.
			breakBetween(4, 6)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unplaced).To(BeEmpty(), "report: %+v", rep)
			f := readKeys(ctx, idx, data, other)
			Expect(samplesOf(f, idx)).To(Equal(seconds(10, 11, 12, 13, 14, 15)))
			Expect(samplesOf(f, data)).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
			Expect(samplesOf(f, other)).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
		})

		It("Should place the data of the gap from the nearest copy when two Replaces "+
			"copied its clock segment", func(ctx SpecContext) {
			capped = []cesium.Option{cesium.WithFileSizeCap(2*extra + 64)}
			session(ctx, func(db *cesium.DB) {
				w, d := live(ctx, db, 6, idx), live(ctx, db, 10, data)
				stepFrame(ctx, w, frameAt(keys[:1],
					append(dense(6, 7), dense(8, 9)...)))
				for _, at := range []telem.TimeStamp{10, 12, 14} {
					step(ctx, w, keys[:1], at, at+1)
					step(ctx, d, keys[1:], at, at+1)
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(d.Close(ctx)).To(Succeed())
				ids := segmentIDs(idx)
				del(ctx, db, keys, 6, 8)
				gone(idx, ids[0])
				// first is the copy that the first Replace made.
				first := slices.DeleteFunc(segmentIDs(idx), func(id uint64) bool {
					return slices.Contains(ids, id)
				})[0]
				del(ctx, db, keys, 8, 10)
				gone(idx, first)
			})
			_, before := read(ctx)
			Expect(before).To(Equal([]int64{10, 11, 12, 13, 14, 15}))
			breakBetween(3, 4)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Untimed).To(BeEmpty())
			stamps, values := read(ctx)
			Expect(
				stamps,
			).To(Equal(seconds(10, 11, 12, 13, 14, 15)), "report: %+v", rep)
			Expect(values).To(Equal(before), "report: %+v", rep)
		})

		It("Should place the data of a later gap, when an earlier gap lists the span "+
			"of its clock that a copy holds up to the next Commit of the segment",
			func(ctx SpecContext) {
				capped = []cesium.Option{
					cesium.WithFileSizeCap(extra + 64),
					cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.25}),
				}
				session(ctx, func(db *cesium.DB) {
					// A bounded writer writes behind a live one on its own segment
					// of the clock, so the first gap has bytes in two segments of
					// the clock.
					w := live(ctx, db, 100, idx)
					stepFrame(ctx, w, frameAt(keys[:1], dense(100, 101, 102, 103)))
					clock := segmentIDs(idx)[0]
					b := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:    dataTypes,
						Clock:    idx,
						Channels: keys[:1],
						Start:    10 * telem.SecondTS,
						Bounded:  true,
					}))
					step(ctx, b, keys[:1], 10, 11)
					step(ctx, w, keys[:1], 104, 105)
					step(ctx, b, keys[:1], 12, 13)
					step(ctx, w, keys[:1], 106, 107)
					step(ctx, b, keys[:1], 14, 15)
					Expect(b.Close(ctx)).To(Succeed())
					d := live(ctx, db, 108, data)
					for _, at := range []telem.TimeStamp{108, 110, 112} {
						step(ctx, w, keys[:1], at, at+1)
						step(ctx, d, keys[1:], at, at+1)
					}
					Expect(w.Close(ctx)).To(Succeed())
					Expect(d.Close(ctx)).To(Succeed())
					del(ctx, db, keys[:1], 100, 104)
					gone(idx, clock)
				})
				// Commits 8 and 9, of 110 and 111 seconds, are the second gap. Commits
				// 2 and 3, of 104, 105, 12, and 13 seconds, are the first, and the
				// commit of 106 seconds ends the span that the copy of the clock holds.
				breakBetween(8, 9)
				breakBetween(2, 3)
				rep := MustSucceed(repair(ctx, yes))
				twoClocks := SatisfyAll(
					HaveField("Key", idx),
					HaveField(
						"Reason",
						"its clock has more than one segment with bytes in the gap",
					),
				)
				Expect(rep.Unplaced).To(HaveExactElements(twoClocks, twoClocks))
				_, values := read(ctx)
				Expect(values).To(Equal([]int64{108, 109, 110, 111, 112, 113}))
			},
		)

		It("Should list the data of the gap once, from the copy of its segment, when "+
			"a Replace copied the data segment", func(ctx SpecContext) {
			capped = []cesium.Option{
				cesium.WithFileSizeCap(extra + 64),
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.25}),
			}
			var seg uint64
			session(ctx, func(db *cesium.DB) {
				w, d := live(ctx, db, 6, idx), live(ctx, db, 6, data)
				stepFrame(ctx, w, frameAt(keys[:1], dense(6, 7)))
				stepFrame(ctx, d, frameAt(keys[1:], dense(6, 7)))
				for _, at := range []telem.TimeStamp{8, 10, 12, 14} {
					step(ctx, w, keys[:1], at, at+1)
					step(ctx, d, keys[1:], at, at+1)
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(d.Close(ctx)).To(Succeed())
				seg = segmentIDs(data)[0]
				del(ctx, db, keys[1:], 6, 10)
				gone(data, seg)
			})
			// Commits 6 and 7, of 12 and 13 seconds, are the gap, and they end both
			// segments. Nothing checks the stamps of the gap, so the repair lists the
			// data of the gap from its copy, once, as data with no stamps.
			breakBetween(6, 7)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Untimed).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(2)),
			)))
			Expect(rep.Removed).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Segment", seg),
			)))
			expectRead(ctx, dense(6, 7, 8, 9, 10, 11, 14, 15), []int64{10, 11, 14, 15})
		})

		It("Should leave each crash of the repair to the next repair, or in the state",
			func(ctx SpecContext) {
				before := MustSucceed(fault.New(fault.Config{}))
				fs = before
				copied(ctx, shape{})
				// Each change before the repair is durable, so each image differs from
				// it only by the writes of the repair.
				disk := MustSucceed(before.Crash(
					fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
				))
				m := &createImager{disk: disk, crashes: crashes}
				fs = afterSteps(disk, m.take)
				m.armed.Store(true)
				want := MustSucceed(repair(ctx, yes))
				m.armed.Store(false)
				Expect(m.err).ToNot(HaveOccurred())
				Expect(m.images).ToNot(BeEmpty())
				Expect(want.Unplaced).To(BeEmpty())
				var refused, opened int
				for i, image := range m.images {
					By(image.step)
					fs = image.disk
					// Each image grows when it opens, so the loop lets go of the last
					// one.
					m.images[i].disk = nil
					db, err := open(ctx)
					if err == nil {
						Expect(db.Close(ctx)).To(Succeed())
						opened++
					} else {
						refused++
						Expect(err).To(MatchError(place.ErrCorrupt), image.step)
						Expect(repair(ctx, yes)).To(sameRepair(want), image.step)
					}
					stamps, values := read(ctx)
					Expect(
						stamps,
					).To(Equal(seconds(10, 11, 12, 13, 14, 15)), image.step)
					Expect(
						values,
					).To(Equal([]int64{10, 11, 12, 13, 14, 15}), image.step)
				}
				Expect(refused).To(BeNumerically(">", 0))
				Expect(opened).To(BeNumerically(">", 0))
			})

		It(
			"Should place or list each sample of data when its file is cut short in the "+
				"gap",
			func(ctx SpecContext) {
				copied(ctx, shape{})
				name := segmentPath(data, segmentIDs(data)[0])
				b := MustSucceed(xfs.ReadFile(fs, name))
				// The file keeps 10 and 11 seconds, and half of 12 seconds.
				Expect(xfs.WriteFile(fs, name, b[:20])).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				// The repair lists 12 to 15 seconds, and the data segment stays in the
				// state, so a read of the data fails on what the file lacks.
				Expect(listed(rep)).To(BeNumerically(">=", 4), "report: %+v", rep)
				Expect(readError(ctx, data)).To(MatchError(place.ErrCorrupt))
				Expect(readError(ctx, idx)).To(Succeed())
			},
		)

		It("Should place or list each sample of data after each crash before the "+
			"repair", func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			fs = disk
			copied(ctx, shape{})
			for i, cfg := range crashes {
				By(fmt.Sprintf("crash %d", i))
				fs = MustSucceed(disk.Crash(cfg))
				rep := MustSucceed(repair(ctx, yes))
				values, at := paired(readKeys(ctx, idx, data))
				Expect(values).To(Equal(at), "crash %d: report %+v", i, rep)
				Expect(int64(len(values))+listed(rep)).
					To(BeNumerically(">=", 6), "crash %d: report %+v", i, rep)
				Expect(values).To(HaveLen(len(slices.Compact(slices.Clone(values)))))
			}
		})
	})

	Describe("A later delete whose stamps are gone", func() {
		// deleted writes four commits of both channels and then a delete of data from
		// 14 to 17 seconds, whose left cut names an alignment of the lost second
		// commit.
		deleted := func(ctx context.Context) {
			GinkgoHelper()
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12},
					[]telem.TimeStamp{13, 14, 15}, []telem.TimeStamp{16, 17},
					[]telem.TimeStamp{18})
				del(ctx, db, keys[1:], 14, 17)
			})
			breakCommits(1)
		}

		It(
			"Should take the data out with its clock, when the file of the clock is "+
				"gone",
			func(ctx SpecContext) {
				deleted(ctx)
				clock, seg := segmentIDs(idx)[0], segmentIDs(data)[0]
				Expect(fs.Remove(segmentPath(idx, clock))).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Segment", clock),
				)))
				Expect(rep.Unrecovered).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField("Segment", seg),
				)))
				stamps, values := read(ctx)
				Expect(stamps).To(BeEmpty())
				Expect(values).To(BeEmpty())
			},
		)

		It("Should take the data out with its clock, when the delete cuts stamps that "+
			"a lost delete replaced and their file is gone",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 4))
					del(ctx, db, keys, 11, 13)
					commitEach(ctx, db, keys[:1], []telem.TimeStamp{11, 12})
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{11, 12})
					del(ctx, db, keys[1:], 12, 13)
				})
				breakFrames("Tombstone", 0)
				clocks := segmentIDs(idx)
				Expect(clocks).To(HaveLen(2))
				Expect(fs.Remove(segmentPath(idx, clocks[0]))).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Segment", clocks[0]),
				)))
				stamps, values := read(ctx)
				Expect(stamps).To(BeEmpty())
				Expect(values).To(BeEmpty())
			},
		)

		It("Should take out a text segment whose file is gone too, when the delete "+
			"cuts stamps that a lost delete replaced and their file is gone",
			func(ctx SpecContext) {
				// The first commit fills a segment of the clock, so the one range of
				// the text has stamps in two.
				capped = []cesium.Option{cesium.WithFileSizeCap(40)}
				text := GenerateChannelKey()
				all := append(slices.Clone(keys), text)
				wide := func(secs ...telem.TimeStamp) cesium.Frame {
					f := frame(keys, secs...)
					return telem.MultiFrame(all, []telem.Series{
						f.Get(idx).Series[0],
						f.Get(data).Series[0],
						telem.NewSeriesV(make([]string, len(secs))...),
					})
				}
				session(ctx, func(db *cesium.DB) {
					dataTypes[text] = telem.StringT
					commitFrames(ctx, db, all, 5*telem.SecondTS,
						wide(stretch(5, 5)...), wide(stretch(10, 4)...))
					del(ctx, db, all, 11, 13)
					commitEach(ctx, db, keys[:1], []telem.TimeStamp{11, 12})
					commitEach(ctx, db, keys[1:], []telem.TimeStamp{11, 12})
					del(ctx, db, keys[1:], 12, 13)
				})
				breakFrames("Tombstone", 0)
				clocks, texts := segmentIDs(idx), segmentIDs(text)
				Expect(clocks).To(HaveLen(3))
				Expect(texts).To(HaveLen(1))
				Expect(fs.Remove(segmentPath(idx, clocks[1]))).To(Succeed())
				Expect(fs.Remove(segmentPath(text, texts[0]))).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).To(ConsistOf(
					SatisfyAll(HaveField("Key", idx), HaveField("Segment", clocks[1])),
					SatisfyAll(HaveField("Key", text), HaveField("Segment", texts[0])),
				))
				expectRead(ctx, seconds(numbers(5, 5)...), numbers(5, 5))
			},
		)

		It("Should skip the delete when the block of its stamps fails its check", func(
			ctx SpecContext,
		) {
			deleted(ctx)
			// The file holds the lost stamps and those of the third commit, and not all
			// bytes of the fourth.
			cut(idx, 68)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveLen(2))
			Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
				HaveField("Kind", "Tombstone"),
				HaveField("Key", data),
				HaveField(
					"TimeRange",
					(14*telem.SecondTS).Range(17*telem.SecondTS),
				),
			)))
			Expect(readError(ctx, idx)).To(MatchError(place.ErrCorrupt))
			Expect(samplesOf(readKeys(ctx, data), data)).To(Equal(numbers(10, 9)))
		})

		// rewritten writes 12 to 14 seconds of both channels, deletes the samples of
		// lost at 13 and 14 seconds, writes them again, and deletes the data at 14
		// seconds. The data writes go in one segment, so the left cut of the last
		// delete lies in the second write, whose alignments the first write also
		// holds. clockOnly first writes stamps of the clock that no data uses. hold
		// runs before the last delete, and the function that it returns runs after
		// it.
		rewritten := func(
			ctx context.Context,
			clockOnly bool,
			lost []cesium.ChannelKey,
			hold func(*cesium.DB) func(),
		) {
			GinkgoHelper()
			session(ctx, func(db *cesium.DB) {
				if clockOnly {
					commitFrames(ctx, db, keys[:1], telem.SecondTS,
						frameAt(keys[:1], dense(1, 2, 3, 4, 5, 6, 7, 8)),
						frame(keys[:1], 12, 13, 14))
				} else {
					commitEach(ctx, db, keys[:1], stretch(12, 3))
				}
				commitEach(ctx, db, keys[1:], stretch(12, 3))
				del(ctx, db, lost, 13, 15)
				for i := range lost {
					commitEach(ctx, db, lost[i:i+1], stretch(13, 2))
				}
				release := hold(db)
				del(ctx, db, keys[1:], 14, 15)
				release()
			})
			Expect(segmentIDs(data)).To(HaveLen(1))
			_, values := read(ctx)
			Expect(values).To(Equal([]int64{12, 13}))
		}

		// clockRewrite caps segments and paces their rewrites on a fake clock. It
		// returns a hold for rewritten, and the clock segment that the hold reads. The
		// hold deletes the stamps of the clock that no data uses, which makes the clock
		// segment a candidate for a rewrite, holds the rewrite until the last delete,
		// and then waits for it.
		clockRewrite := func(ctx context.Context) (func(*cesium.DB) func(), *uint64) {
			fake := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			// The clock fills its segment. The segment of the data stays open, so only
			// the clock is rewritten.
			capped = []cesium.Option{
				cesium.WithFileSizeCap(extra + 88),
				cesium.WithClock(fake),
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.25, Rate: 1 << 20}),
			}
			var clock uint64
			return func(db *cesium.DB) func() {
				clock = segmentIDs(idx)[0]
				base := fake.Pending()
				del(ctx, db, keys[:1], 1, 9)
				Eventually(fake.Pending).Should(Equal(base + 1))
				return func() {
					fake.Advance(time.Second)
					Eventually(func() []uint64 { return segmentIDs(idx) }).
						ShouldNot(ContainElement(clock))
				}
			}, &clock
		}

		// kept checks the repair of rewritten when the first delete is lost: the state
		// refuses the second write, and the last delete cuts the first write by time.
		// removed matches the segments that leave the state.
		kept := func(ctx context.Context, removed types.GomegaMatcher) {
			GinkgoHelper()
			breakFrames("Tombstone", 0)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(2)),
				HaveField("Reason", ContainSubstring("refused by the state")),
			)))
			Expect(rep.Skipped).To(HaveLen(1))
			Expect(rep.Removed).To(removed)
			expectRead(ctx, seconds(12, 13, 14), []int64{12, 13})
		}

		It(
			"Should cut a later delete again by time, when its cut lies in a write of the "+
				"same segment that the state refuses",
			func(ctx SpecContext) {
				rewritten(
					ctx,
					false,
					keys[1:],
					func(*cesium.DB) func() { return func() {} },
				)
				kept(ctx, BeEmpty())
			},
		)

		It(
			"Should read the stamps of a later delete that it cuts again from the copy of "+
				"its clock, when a later Replace copied the clock",
			func(ctx SpecContext) {
				hold, clock := clockRewrite(ctx)
				rewritten(ctx, true, keys[1:], hold)
				// The copy takes the place of the clock segment.
				kept(ctx, HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Segment", *clock),
				)))
			},
		)

		It(
			"Should take out a clock segment whose file is gone, and the data that it "+
				"times, when its copy lacks stamps that a lost delete took out",
			func(ctx SpecContext) {
				hold, clock := clockRewrite(ctx)
				rewritten(ctx, true, keys, hold)
				breakFrames("Tombstone", 0)
				rep := MustSucceed(repair(ctx, yes))
				// The state keeps the stamps that the lost delete took out, and a cut
				// of the last delete searches them, so the repair takes out the clock
				// segment as when no copy exists. The writes at those stamps overlap
				// it.
				Expect(rep.Removed).To(HaveExactElements(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Segment", *clock),
				)))
				unplaced := func(key cesium.ChannelKey, reason string) types.GomegaMatcher {
					return SatisfyAll(
						HaveField("Key", key),
						HaveField("Samples", int64(2)),
						HaveField("Reason", ContainSubstring(reason)),
					)
				}
				Expect(rep.Unplaced).To(ConsistOf(
					unplaced(idx, "refused by the state"),
					unplaced(data, "no pointer of its clock holds its stamps"),
				))
				stamps, values := read(ctx)
				Expect(stamps).To(Equal(seconds(12)))
				Expect(values).To(BeEmpty())
			},
		)

		It("Should keep the data that a clock segment whose file is gone times, when "+
			"its copy holds its stamps and a cut takes out another clock segment",
			func(ctx SpecContext) {
				fake := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				capped = []cesium.Option{
					cesium.WithFileSizeCap(extra + 88),
					cesium.WithClock(fake),
					cesium.WithGCConfig(
						rewrite.GCConfig{Threshold: 0.25, Rate: 1 << 20},
					),
				}
				var kept, lost uint64
				session(ctx, func(db *cesium.DB) {
					// The data has stamps in both clock segments.
					commitFrames(ctx, db, keys[:1], telem.SecondTS,
						frameAt(keys[:1], dense(1, 2, 3, 4, 5, 6, 7, 8)))
					commitEach(ctx, db, keys, stretch(9, 3))
					kept = segmentIDs(idx)[0]
					commitFrames(ctx, db, keys[:1], 21*telem.SecondTS,
						frameAt(keys[:1], dense(21, 22, 23, 24, 25, 26, 27, 28)),
						frame(keys[:1], 32, 33, 34))
					commitEach(ctx, db, keys[1:], stretch(32, 3))
					lost = segmentIDs(idx)[1]
					// The delete makes the first segment a candidate for a rewrite, and
					// the clock holds the rewrite until the end.
					base := fake.Pending()
					del(ctx, db, keys[:1], 1, 9)
					Eventually(fake.Pending).Should(Equal(base + 1))
					del(ctx, db, keys, 33, 35)
					commitEach(ctx, db, keys[:1], stretch(33, 2))
					commitEach(ctx, db, keys[1:], stretch(33, 2))
					del(ctx, db, keys[:1], 21, 29)
					del(ctx, db, keys[1:], 34, 35)
					Eventually(func() []uint64 {
						fake.Advance(time.Second)
						return segmentIDs(idx)
					}).ShouldNot(Or(ContainElement(kept), ContainElement(lost)))
				})
				// The delete of 33 and 34 seconds is lost. The copy of the first
				// segment holds its stamps, so the data at them stays, and the cut of
				// the last delete takes out the second segment with the data that it
				// times.
				breakFrames("Tombstone", 1)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).To(ConsistOf(
					SatisfyAll(HaveField("Key", idx), HaveField("Segment", kept)),
					SatisfyAll(HaveField("Key", idx), HaveField("Segment", lost)),
				))
				Expect(rep.Untimed).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField(
						"TimeRange",
						(32*telem.SecondTS).Range(34*telem.SecondTS+1),
					),
				)))
				expectRead(ctx, seconds(9, 10, 11, 32), []int64{9, 10, 11})
			},
		)

		It("Should list a lost write that a lost delete leaves over a pointer of the "+
			"state, with the rule of the state", func(ctx SpecContext) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, stretch(10, 2))
				del(ctx, db, keys, 10, 12)
				w := live(ctx, db, 10, keys...)
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeries([]int64{110, 111}),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				step(ctx, w, keys, 20)
				Expect(w.Close(ctx)).To(Succeed())
			})
			stamps, values := read(ctx)
			Expect(stamps).To(Equal(seconds(10, 11, 20)))
			Expect(values).To(Equal([]int64{110, 111, 20}))
			// The delete and the write after it are lost, so the old pointer of the
			// index is still in the state where the gap writes.
			breakFrames("Tombstone", 0)
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(BeEmpty())
			Expect(rep.Unplaced).To(ContainElement(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Samples", int64(2)),
				HaveField("Reason", fmt.Sprintf(
					"piece of key %d from %d to %d overlaps its pointer from %d to %d: "+
						"refused by the state",
					idx,
					10*telem.SecondTS,
					11*telem.SecondTS,
					10*telem.SecondTS,
					11*telem.SecondTS,
				)),
			)))
			Expect(rep.Unplaced).To(ContainElement(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(2)),
			)))
			expectRead(ctx, seconds(20), []int64{20})
		})
	})

	It("Should skip a later commit of data on stored stamps whose block fails its "+
		"check", func(ctx SpecContext) {
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys[:1], []telem.TimeStamp{10, 11, 12},
				[]telem.TimeStamp{13, 14, 15}, []telem.TimeStamp{16},
				[]telem.TimeStamp{17})
			commitEach(ctx, db, keys[1:], []telem.TimeStamp{13, 14, 15})
		})
		cut(idx, 60)
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Rebuilt).To(HaveLen(1))
		Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
			HaveField("Kind", "Commit"),
			HaveField("TimeRange", (13*telem.SecondTS).Range(15*telem.SecondTS+1)),
		)))
		Expect(rep.Unplaced).To(ContainElement(SatisfyAll(
			HaveField("Key", data),
			HaveField("Samples", BeEquivalentTo(3)),
		)))
	})

	It("Should list a Tombstone of a bad frame as lost", func(ctx SpecContext) {
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys, []telem.TimeStamp{10, 11, 12})
			del(ctx, db, keys, 11, 12)
			commitEach(ctx, db, keys, []telem.TimeStamp{20, 21})
		})
		breakLast("Tombstone")
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.BadFrames).To(HaveLen(1))
		Expect(rep.Lost).To(ContainElement(And(
			HaveField("Kind", "Tombstone"),
			HaveField("Reason", "from a bad frame, so it may be wrong"),
		)))
		Expect(rep.Skipped).To(BeEmpty())
	})

	It("Should place a lost segment of a data writer against stored stamps through "+
		"the index in the channel file of its key", func(ctx SpecContext) {
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, []cesium.ChannelKey{idx}, stretch(10, 9000))
			commitEach(
				ctx,
				db,
				[]cesium.ChannelKey{data},
				stretch(10, 8600),
				stretch(8610, 100),
			)
		})
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(rep.Skipped).To(BeEmpty())
		Expect(rep.Unplaced).To(ContainElement(And(
			HaveField("Key", data),
			HaveField("Samples", int64(8600)),
		)))
		_, values := read(ctx)
		Expect(values).To(HaveLen(100))
		Expect(values[0]).To(Equal(int64(8610)))
	})

	Describe("The channel file of a key whose index lost every segment", func() {
		var disk *Interceptor
		// Only the channel file, which the conversion writes, still names the index of
		// data after this.
		BeforeEach(func(ctx SpecContext) {
			Expect(oldlayout.Write(fs,
				oldlayout.Key{Channel: oldlayout.Channel{
					Name:     "time",
					DataType: telem.TimestampT,
					Key:      idx,
					Index:    idx,
					IsIndex:  true,
					Version:  3,
				}},
				oldlayout.Key{Channel: oldlayout.Channel{
					Name:     "data",
					DataType: telem.Int64T,
					Key:      data,
					Index:    idx,
					Version:  3,
				}},
			)).To(Succeed())
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, []cesium.ChannelKey{idx}, stretch(10, 9000))
				commitEach(
					ctx,
					db,
					[]cesium.ChannelKey{data},
					stretch(10, 8600),
					stretch(8610, 100),
				)
			})
			breakCommits(0, 1)
			Expect(fs.Remove(segmentPath(idx, segmentIDs(idx)[0]))).To(Succeed())
			disk = Intercept(fs)
			fs = disk
		})

		It("Should be read again when its first read is wrong", func(ctx SpecContext) {
			file := at("/"+names.Channel, OpRead, OpReadAt)
			flipReads(disk, file, 0xFF)
			// The repair knows the clock of the segment, but finds none of its stamps.
			Expect(MustSucceed(repair(ctx, yes)).Unrecovered).To(ConsistOf(SatisfyAll(
				HaveField("Key", data),
				HaveField("Reason", "the repair places none of its samples"),
			)))
		})

		It("Should fail the repair when it cannot be opened", func(ctx SpecContext) {
			disk.Add(
				at("/"+names.Channel, OpOpen),
				func(*Call, func() error) error { return syscall.EIO },
			)
			Expect(repair(ctx, yes)).Error().To(MatchError(syscall.EIO))
		})
	})

	It("Should write nothing when confirm refuses or the context ends", func(
		ctx SpecContext,
	) {
		write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13})
		breakCommits(0)
		before := snapshotFS(fs)
		rep := MustSucceed(repair(ctx, func(cesium.Report) bool { return false }))
		Expect(rep.BadFrames).To(HaveLen(1))
		Expect(rep.Repaired).To(BeFalse())
		Expect(rep.Generation).To(BeZero())
		Expect(snapshotFS(fs)).To(Equal(before))
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(repair(canceled, yes)).Error().To(MatchError(context.Canceled))
		Expect(snapshotFS(fs)).To(Equal(before))
	})

	Describe("A log after the head is missing", func() {
		// damage makes head g fail its checks.
		damage := func(g uint64) {
			GinkgoHelper()
			f := MustSucceed(fs.Open(checkpoint.Name(g), os.O_RDWR))
			MustSucceed(f.WriteAt([]byte{0xFF}, 40))
			Expect(f.Close()).To(Succeed())
		}
		// missing is the report of the lost log.
		missing := cesium.BadFile{File: log.Name(2), Reason: "the log is missing"}

		DescribeTable(
			"Should set aside each segment file that only the lost log named",
			func(
				ctx SpecContext,
				change func(),
			) {
				capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{10},
						[]telem.TimeStamp{11},
					)
					commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{20},
						[]telem.TimeStamp{21},
					)
				})
				lost := make(map[string]cesium.RepairFile)
				for _, key := range keys {
					id := segmentIDs(key)[1]
					lost[segmentPath(key, id)] = cesium.RepairFile{
						Key:     key,
						Segment: id,
						Bytes:   16,
						Reason:  "no record names it",
						Name:    segmentPath(key, id) + ".unrecovered",
					}
				}
				change()
				Expect(fs.Remove(log.Name(2))).To(Succeed())
				Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Repaired).To(BeTrue())
				Expect(rep.BadFiles).To(ConsistOf(missing))
				for _, f := range lost {
					Expect(rep.Unrecovered).To(ContainElement(f))
				}
				expectRead(ctx, seconds(10, 11), []int64{10, 11})
				for _, f := range lost {
					Expect(fs.Exists(f.Name)).To(BeTrue())
				}
			},
			Entry("when the head of the log is damaged", func() { damage(2) }),
			Entry("when the head of the log passes", func() {}),
			Entry("when no log follows it", func() {
				Expect(fs.Remove(log.Name(3))).To(Succeed())
			}),
		)

		// switchOnce commits 10 and 11, switches to log 2, and leaves head 1 as the
		// only good head, so that a repair walks log 1 and then log 2.
		switchOnce := func(ctx context.Context) {
			GinkgoHelper()
			older := make(map[string][]byte)
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10}, []telem.TimeStamp{11})
				commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
				for _, name := range []string{checkpoint.Name(1), log.Name(1)} {
					older[name] = MustSucceed(xfs.ReadFile(fs, name))
				}
			})
			for name, b := range older {
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
			}
			damage(2)
		}

		It("Should stop when the context ends between two logs", func(ctx SpecContext) {
			switchOnce(ctx)
			// With no entry in log 2, only the step to it can see the end.
			b := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
			clear(b[log.FramesStart:])
			Expect(xfs.WriteFile(fs, log.Name(2), b)).To(Succeed())
			before := snapshotFS(fs)
			ending, end := context.WithCancel(ctx)
			DeferCleanup(end)
			disk := Intercept(fs)
			fs = disk
			var walked atomic.Bool
			disk.Add(readsOf(log.Name(1)), func(c *Call, next func() error) error {
				err := next()
				if len(c.Data) > log.FramesStart {
					walked.Store(true)
				}
				return err
			})
			disk.Add(func(c *Call) bool {
				return c.Op == OpOpen && c.Path == log.Name(2)
			}, func(_ *Call, next func() error) error {
				if walked.Load() {
					end()
				}
				return next()
			})
			Expect(repair(ending, func(cesium.Report) bool { return false })).Error().
				To(MatchError(context.Canceled))
			Expect(snapshotFS(fs)).To(Equal(before))
		})

		It("Should list the log as missing when a directory has its name", func(
			ctx SpecContext,
		) {
			switchOnce(ctx)
			Expect(fs.Remove(log.Name(2))).To(Succeed())
			MustSucceed(fs.Sub(log.Name(2)))
			rep := MustSucceed(repair(ctx, yes))
			lost := missing
			lost.Name = lost.File + ".damaged"
			Expect(rep.BadFiles).To(ConsistOf(lost))
			expectRead(ctx, seconds(10, 11), []int64{10, 11})
		})

		// loseMiddle commits 10 and 11, then 30 and 31 two switches later, and leaves
		// head 1, log 1, and log 3 as the only good files of the three switches.
		loseMiddle := func(ctx context.Context) {
			GinkgoHelper()
			older := make(map[string][]byte)
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10}, []telem.TimeStamp{11})
				commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
				for _, name := range []string{checkpoint.Name(1), log.Name(1)} {
					older[name] = MustSucceed(xfs.ReadFile(fs, name))
				}
				commitOn(ctx, db, GenerateChannelKey(), switchedTo(3))
				commitEach(ctx, db, keys, []telem.TimeStamp{30}, []telem.TimeStamp{31})
			})
			for name, b := range older {
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
			}
			damage(2)
			damage(3)
			Expect(fs.Remove(log.Name(2))).To(Succeed())
		}

		It("Should apply the entries of the log after the lost one", func(
			ctx SpecContext,
		) {
			loseMiddle(ctx)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFiles).To(ConsistOf(missing))
			Expect(rep.Unrecovered).ToNot(ContainElement(
				HaveField("Key", BeElementOf(idx, data)),
			))
			expectRead(ctx, seconds(10, 11, 30, 31), []int64{10, 11, 30, 31})
		})

		// The first bad reads of the log give zeros for its header, and each later read
		// fails.
		DescribeTable("Should refuse, and write nothing, when a read of a log fails",
			func(ctx SpecContext, g uint64, bad int64) {
				loseMiddle(ctx)
				before := snapshotFS(fs)
				disk := Intercept(fs)
				fs = disk
				var reads atomic.Int64
				// The option before this one reads the header for the identity.
				capped = []cesium.Option{lateOption(func() cesium.Option {
					disk.Add(
						readsOf(log.Name(g)),
						func(c *Call, next func() error) error {
							if reads.Add(1) > bad {
								return ErrFault
							}
							err := next()
							clear(c.Data[:min(len(c.Data), log.FramesStart)])
							return err
						},
					)
					return cesium.WithLogFileSize(minLogFileSize)
				})}
				Expect(repair(ctx, func(cesium.Report) bool {
					Fail("confirm called after a failed read")
					return false
				})).Error().To(MatchError(ErrFault))
				Expect(reads.Load()).To(Equal(bad + 1))
				Expect(snapshotFS(disk.FS)).To(Equal(before))
			},
			Entry("the log of the head", uint64(1), int64(0)),
			Entry("the log of the head, after a bad read", uint64(1), int64(1)),
			Entry("the log after a lost one", uint64(3), int64(0)),
			Entry("the log after a lost one, after a bad read", uint64(3), int64(1)),
		)

		// zero writes zeros over n bytes at off of log g.
		zero := func(g uint64, off, n int64) {
			GinkgoHelper()
			f := MustSucceed(fs.Open(log.Name(g), os.O_RDWR))
			MustSucceed(f.WriteAt(make([]byte, n), off))
			Expect(f.Close()).To(Succeed())
		}
		// headerless returns the line of log g with no header that passes, which a
		// repair read from offset at, or not at all when at is 0.
		headerless := func(g uint64, at int64) cesium.BadFile {
			reason := "no header of the log passes its check"
			if at > 0 {
				reason += fmt.Sprintf(
					", so the repair read its entries from offset %d",
					at,
				)
			}
			return cesium.BadFile{
				File:   log.Name(g),
				Reason: reason,
				Name:   log.Name(g) + ".damaged",
			}
		}

		DescribeTable(
			"Should list the missing logs before a stray log far ahead as one run",
			func(ctx SpecContext, stray uint64) {
				write(ctx, []telem.TimeStamp{10}, []telem.TimeStamp{11})
				Expect(fs.Remove(log.Name(2))).To(Succeed())
				Expect(xfs.WriteFile(
					fs,
					log.Name(stray),
					slices.Repeat([]byte{0xa5}, minLogFileSize),
				)).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(ConsistOf(
					cesium.BadFile{
						File: log.Name(2),
						Reason: "the log is missing, and so is each log after it up " +
							"to " + log.Name(stray-1),
					},
					headerless(stray, 0),
				))
			},
			Entry("at generation 2^20", uint64(1<<20)),
			Entry("at generation 2^40", uint64(1<<40)),
		)

		DescribeTable(
			"Should refuse a root that names the last generation",
			func(ctx SpecContext, name string) {
				write(ctx, []telem.TimeStamp{10}, []telem.TimeStamp{11})
				Expect(fs.Remove(log.Name(2))).To(Succeed())
				Expect(xfs.WriteFile(
					fs,
					name,
					slices.Repeat([]byte{0xa5}, minLogFileSize),
				)).To(Succeed())
				Expect(repair(ctx, yes)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(
						"the root holds %s of generation %d, which leaves no "+
							"generation for the repair to write",
						name,
						uint64(math.MaxUint64),
					)),
				))
			},
			Entry(
				"when a log names it",
				log.Name(math.MaxUint64),
				SpecTimeout(time.Minute),
			),
			Entry(
				"when a head names it",
				checkpoint.Name(math.MaxUint64),
				SpecTimeout(time.Minute),
			),
		)

		It("Should apply the entries of a log after the lost one with no header", func(
			ctx SpecContext,
		) {
			loseMiddle(ctx)
			zero(3, 0, log.FramesStart)
			rep := MustSucceed(repair(ctx, yes))
			Expect(
				rep.BadFiles,
			).To(ConsistOf(missing, headerless(3, log.FramesStart)))
			expectRead(ctx, seconds(10, 11, 30, 31), []int64{10, 11, 30, 31})
		})

		It(
			"Should lose no entry of the log of the head when only its headers fail",
			func(
				ctx SpecContext,
			) {
				session(ctx, func(db *cesium.DB) {
					commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{20},
						[]telem.TimeStamp{21},
					)
				})
				zero(2, 0, log.FramesStart)
				Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(ConsistOf(headerless(2, log.FramesStart)))
				Expect(rep.BadFrames).To(BeEmpty())
				Expect(rep.Rebuilt).To(BeEmpty())
				Expect(rep.Unrecovered).To(BeEmpty())
				expectRead(ctx, seconds(20, 21), []int64{20, 21})
			},
		)

		// Each entry gives an offset. The first valid frame of the log comes after it.
		DescribeTable(
			"Should list the first frame of a log with no header when it fails too",
			func(ctx SpecContext, past int64) {
				session(ctx, func(db *cesium.DB) {
					commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{20},
						[]telem.TimeStamp{21},
					)
				})
				damage(2)
				offsets, _, _ := frames()
				i := slices.IndexFunc(offsets, func(at int64) bool { return at > past })
				Expect(i).To(BeNumerically(">", 0))
				b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
				valid := MustSucceed(log.DecodeFrame(
					b[offsets[i]:],
					logDB(),
					1,
					uint64(offsets[i]),
				))
				zero(1, 0, offsets[i-1]+log.FrameHeaderSize)
				Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(ConsistOf(headerless(1, offsets[i])))
				Expect(rep.BadFrames).To(ConsistOf(cesium.BadFrame{
					Generation:    1,
					Offset:        log.FramesStart,
					FirstSequence: 1,
					LastSequence:  valid.Sequence - 1,
					Name:          log.Name(1) + ".damaged",
				}))
				Expect(rep.Lost).To(BeEmpty())
				expectRead(ctx, seconds(20, 21), []int64{20, 21})
			},
			Entry("alone", int64(log.FramesStart)),
			Entry("with each frame of the first windows of reads", int64(1<<20)),
		)

		It(
			"Should list the last log when it held a frame and nothing in it passes",
			func(
				ctx SpecContext,
			) {
				older := make(map[string][]byte)
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{10},
						[]telem.TimeStamp{11},
					)
					commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
					for _, name := range []string{checkpoint.Name(1), log.Name(1)} {
						older[name] = MustSucceed(xfs.ReadFile(fs, name))
					}
				})
				for name, b := range older {
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				}
				Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
				Expect(fs.Remove(log.Name(3))).To(Succeed())
				b := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
				clear(b[:log.FramesStart])
				for off := log.FramesStart; off < len(b); off += 8 {
					if _, ok := log.FrameSize(b[off:]); ok {
						clear(b[off+4 : off+log.FrameHeaderSize])
					}
				}
				Expect(xfs.WriteFile(fs, log.Name(2), b)).To(Succeed())
				Expect(open(ctx)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("no header of log 2 passes")),
				))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(ConsistOf(headerless(2, 0)))
				_, values := read(ctx)
				Expect(values).To(Equal([]int64{10, 11}))
			},
		)

		It(
			"Should list the last frame of a log when it fails and a later log is there",
			func(
				ctx SpecContext,
			) {
				older := make(map[string][]byte)
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{10},
						[]telem.TimeStamp{11},
					)
					commitOn(ctx, db, GenerateChannelKey(), switchedTo(2))
					for _, name := range []string{checkpoint.Name(1), log.Name(1)} {
						older[name] = MustSucceed(xfs.ReadFile(fs, name))
					}
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{20},
						[]telem.TimeStamp{21},
					)
				})
				for name, b := range older {
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				}
				damage(2)
				offsets, ends, _ := frames()
				last := len(offsets) - 1
				flip(ends[last] - 1)
				Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(BeEmpty())
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.BadFrames[0].Generation).To(Equal(uint64(1)))
				Expect(rep.BadFrames[0].Name).To(Equal(log.Name(1) + ".damaged"))
				expectRead(ctx, seconds(10, 11, 20, 21), []int64{10, 11, 20, 21})
			},
		)
	})

	Describe("No head passes", func() {
		// breakHeads changes a byte of the header sector of each head of the root, and
		// returns their names.
		breakHeads := func() []string {
			GinkgoHelper()
			var names []string
			for _, info := range MustSucceed(fs.List("")) {
				if !strings.HasSuffix(info.Name(), ".head") {
					continue
				}
				names = append(names, info.Name())
				f := MustSucceed(fs.Open(info.Name(), os.O_RDWR))
				b := make([]byte, 1)
				MustSucceed(f.ReadAt(b, 40))
				b[0] ^= 0xFF
				MustSucceed(f.WriteAt(b, 40))
				Expect(f.Close()).To(Succeed())
			}
			return names
		}
		// badFile matches the line of a repair for the file name that it set aside,
		// with reason.
		badFile := func(name, reason string) OmegaMatcher {
			return SatisfyAll(
				HaveField("File", name),
				HaveField("Reason", ContainSubstring(reason)),
				HaveField("Name", name+".damaged"),
			)
		}
		// lostHeads returns a matcher of the line of a repair for each head of names.
		lostHeads := func(names ...string) []any {
			out := make([]any, len(names))
			for i, n := range names {
				out[i] = badFile(n, "header sector fails its check")
			}
			return out
		}
		// writeHead writes s as the head of the switch at of database db in target,
		// with its sealed segments in parts from the part limit of s up.
		writeHead := func(target xfs.FS, db, at uint64, s state.Snapshot) {
			GinkgoHelper()
			failed := make(chan error, 1)
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         target,
				DB:         db,
				LogSize:    log.FileSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   func(_ uint64, err error) { failed <- err },
				Executor:   func(f func()) { f() },
				PartSize:   1,
			}))
			c.Head(at, &s)
			// The owner writes the queued head, then stops, once its context is done.
			done, cancel := context.WithCancel(context.Background())
			cancel()
			c.Run(done)
			Expect(failed).ToNot(Receive())
		}
		// writePart writes the sealed segments of s as the part id of database db at
		// the switch at, in the root, and returns its name.
		writePart := func(db, id, at uint64, s state.Snapshot) string {
			GinkgoHelper()
			scratch := xfs.NewMem()
			s.Limits.Parts = id
			writeHead(scratch, db, at, s)
			name := fmt.Sprintf("%016x.part", id)
			src := MustSucceed(scratch.Open(name, os.O_RDONLY))
			b := make([]byte, MustSucceed(src.Stat()).Size())
			MustSucceed(src.ReadAt(b, 0))
			Expect(src.Close()).To(Succeed())
			dst := MustSucceed(fs.Open(name, os.O_RDWR|os.O_CREATE))
			MustSucceed(dst.WriteAt(b, 0))
			Expect(dst.Close()).To(Succeed())
			return name
		}
		// writeSealed commits 10, 11, and 12 of both channels, each on its own, in
		// segments of two samples, then switches to log 2, and returns head 2.
		writeSealed := func(ctx context.Context) (checkpoint.Header, state.Snapshot) {
			GinkgoHelper()
			capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10}, []telem.TimeStamp{11},
					[]telem.TimeStamp{12})
				commitOn(ctx, db, other, switched)
			})
			h, s := MustSucceed2(checkpoint.Read(fs, 2))
			Expect(s.Channels).To(ContainElement(WithTransform(
				func(ch *state.Channel) bool {
					for seg := range ch.All() {
						if ch.Key == data && seg.Sealed {
							return true
						}
					}
					return false
				},
				BeTrue(),
			)))
			return h, *s
		}
		// expectAll expects the root to open with 10, 11, and 12 of both channels.
		expectAll := func(ctx context.Context) {
			GinkgoHelper()
			expectRead(ctx, seconds(10, 11, 12), []int64{10, 11, 12})
		}

		DescribeTable(
			"Should give the same report when any one read of a log header is bad",
			func(ctx SpecContext, write func(ctx context.Context)) {
				write(ctx)
				breakHeads()
				no := func(cesium.Report) bool { return false }
				want := MustSucceed(repair(ctx, no))
				root, reads := fs, 0
				eachReadBad(root, func(c *Call) bool {
					return c.Op == OpReadAt && c.Offset == 0 &&
						strings.HasSuffix(c.Path, ".log")
				}, func(disk xfs.FS) {
					reads++
					fs = disk
					rep, err := repair(ctx, no)
					Expect(err).ToNot(HaveOccurred(), "read %d", reads)
					Expect(rep).To(Equal(want), "read %d", reads)
				})
				Expect(reads).To(BeNumerically(">", 1))
				fs = root
				Expect(MustSucceed(repair(ctx, yes)).Repaired).To(BeTrue())
				expectAll(ctx)
			},
			Entry("of two logs", func(ctx context.Context) { writeSealed(ctx) }),
			Entry("of the only log", func(ctx context.Context) {
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{10},
						[]telem.TimeStamp{11},
						[]telem.TimeStamp{12},
					)
				})
			}),
		)

		DescribeTable("Should rebuild the state from the logs, and list each lost head",
			func(ctx SpecContext, lose func() (heads []string, bad []any)) {
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, []telem.TimeStamp{10, 11},
						[]telem.TimeStamp{12})
					commitOn(ctx, db, GenerateChannelKey(), switched)
				})
				heads, bad := lose()
				Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(HaveExactElements(bad...))
				Expect(rep.BadFrames).To(BeEmpty())
				Expect(rep.Skipped).To(BeEmpty())
				Expect(rep.Unrecovered).To(BeEmpty())
				Expect(rep.Repaired).To(BeTrue())
				for _, name := range heads {
					Expect(fs.Exists(name)).To(BeFalse())
					Expect(fs.Exists(name + ".damaged")).To(BeTrue())
				}
				expectAll(ctx)
			},
			Entry("when no head passes its checks", func() ([]string, []any) {
				GinkgoHelper()
				heads := breakHeads()
				Expect(heads).To(HaveLen(2))
				return heads, lostHeads(heads...)
			}),
			Entry("when no head file is left", func() ([]string, []any) {
				GinkgoHelper()
				for _, g := range []uint64{1, 2} {
					Expect(fs.Remove(checkpoint.Name(g))).To(Succeed())
				}
				return nil, []any{cesium.BadFile{
					File:   checkpoint.Name(1),
					Reason: "the head is missing",
				}}
			}),
		)

		DescribeTable(
			"Should refuse logs of a database other than the held one, and "+
				"write nothing",
			func(ctx SpecContext, other func(uint64) uint64) {
				write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12})
				breakHeads()
				before := snapshotFS(fs)
				capped = []cesium.Option{cesium.WithIdentity(other(held))}
				Expect(repair(ctx, yes)).Error().To(MatchError(cesium.ErrIdentity))
				Expect(snapshotFS(fs)).To(Equal(before))
			},
			Entry("when the caller holds another identity", func(id uint64) uint64 {
				return id + 1
			}),
			Entry(
				"when the caller holds no identity",
				func(uint64) uint64 { return 0 },
			),
		)

		It(
			"Should take the sealed segments of a part, and skip their records in older "+
				"logs",
			func(ctx SpecContext) {
				h, s := writeSealed(ctx)
				writePart(h.DB, 7, 2, s)
				heads := breakHeads()
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(HaveExactElements(lostHeads(heads...)...))
				Expect(rep.Skipped).To(BeEmpty())
				Expect(rep.Revived).To(BeEmpty())
				expectAll(ctx)
			},
		)

		It("Should keep a part that a crash in an earlier repair left", func(
			ctx SpecContext,
		) {
			h, s := writeSealed(ctx)
			// The sealed segments of head 2 move to part 1.
			writePart(h.DB, 1, 2, s)
			scratch := xfs.NewMem()
			s.Limits.Parts = 1
			writeHead(scratch, h.DB, 2, s)
			head := checkpoint.Name(2)
			Expect(xfs.WriteFile(fs, head, MustSucceed(xfs.ReadFile(scratch, head)))).
				To(Succeed())
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			// The delete cuts a segment of part 1, so a switch writes it again.
			del(ctx, db, keys, 10, 11)
			commitEach(ctx, db, keys, []telem.TimeStamp{13}, []telem.TimeStamp{14})
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			breakFramesOf(2, "Commit", -2)
			left := []byte("left by a crash")
			Expect(xfs.WriteFile(fs, "0000000000000002.part", left)).To(Succeed())
			Expect(MustSucceed(repair(ctx, yes)).Repaired).To(BeTrue())
			Expect(xfs.ReadFile(fs, "0000000000000002.part")).To(Equal(left))
			_, values := read(ctx)
			Expect(values).To(Equal([]int64{11, 12, 13, 14}))
		})

		It("Should take a segment in two parts from the part of the newer switch", func(
			ctx SpecContext,
		) {
			h, s := writeSealed(ctx)
			var older state.Segment
			for _, ch := range s.Channels {
				for seg := range ch.All() {
					if ch.Key == data && seg.Sealed && seg.Pointers.At(0).Samples == 2 {
						older = *seg
					}
				}
			}
			Expect(older.ID).ToNot(BeZero())
			p := older.Pointers.At(0)
			p.Samples, p.Length, p.Last = 1, p.Length/2, p.First
			older.Pointers = state.NewPointers(p)
			writePart(h.DB, 6, 1, state.Snapshot{
				Limits:   s.Limits,
				Channels: []*state.Channel{state.NewChannel(data, older)},
			})
			writePart(h.DB, 7, 2, s)
			breakHeads()
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(BeEmpty())
			expectAll(ctx)
		})

		It(
			"Should offer nothing for a segment of a format version that it does not know",
			func(ctx SpecContext) {
				write(ctx, []telem.TimeStamp{10, 11})
				testutil.AppendRecord(fs, 1, unknown)
				breakHeads()
				expectUnknown(ctx)
			},
		)

		// breakPart changes a byte of the header sector of part.
		breakPart := func(part string) {
			GinkgoHelper()
			f := MustSucceed(fs.Open(part, os.O_RDWR))
			MustSucceed(f.WriteAt([]byte{0xFF}, 40))
			Expect(f.Close()).To(Succeed())
		}

		DescribeTable("Should not load a part",
			func(
				ctx SpecContext,
				foreign uint64,
				harm func(part string),
				reason func(db uint64) string,
			) {
				h, s := writeSealed(ctx)
				part := writePart(h.DB+foreign, 7, 3, s)
				harm(part)
				heads := breakHeads()
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(HaveExactElements(append(
					lostHeads(heads...),
					badFile(part, reason(h.DB+foreign)),
				)...))
				Expect(rep.Skipped).To(BeEmpty())
				_, repaired := MustSucceed2(checkpoint.Read(fs, 3))
				Expect(repaired.Limits.Parts).To(BeNumerically(">", 7))
				expectAll(ctx)
			},
			Entry(
				"that another database wrote",
				uint64(1),
				func(string) {},
				func(db uint64) string { return fmt.Sprintf("database %d wrote it", db) },
			),
			Entry("that fails its checks", uint64(0), breakPart,
				func(uint64) string { return "header sector fails its check" }),
		)

		It("Should set a part that fails its checks aside before its commit point, so "+
			"a failed set aside of the heads after it keeps the part", func(
			ctx SpecContext,
		) {
			h, s := writeSealed(ctx)
			part := writePart(h.DB, 7, 3, s)
			breakPart(part)
			b := MustSucceed(xfs.ReadFile(fs, part))
			heads := breakHeads()
			disk := fs
			fs = asideFS{FS: disk, ext: ".head"}
			Expect(repair(ctx, yes)).Error().To(And(
				MatchError(errAside),
				MatchError(ContainSubstring("the repair committed")),
				MatchError(func(err error) bool {
					committed, ok := errors.AsType[cesium.CommittedError](err)
					return ok && committed.Report.Repaired
				}, "a cesium.CommittedError of a committed repair"),
				MatchError(ContainSubstring("copy "+heads[len(heads)-1])),
				Not(MatchError(ContainSubstring(part))),
			))
			fs = disk
			Expect(MustSucceed(fs.Exists(part))).To(BeFalse())
			Expect(xfs.ReadFile(fs, part+".damaged")).To(Equal(b))
			expectAll(ctx)
			Expect(MustSucceed(fs.Exists(part))).To(BeFalse())
			Expect(xfs.ReadFile(fs, part+".damaged")).To(Equal(b))
		})

		It("Should refuse a root whose part names the last switch", func(
			ctx SpecContext,
		) {
			h, s := writeSealed(ctx)
			writePart(h.DB, 7, math.MaxUint64, s)
			breakHeads()
			Expect(repair(ctx, yes)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(
					"the root holds a part of generation %d, which leaves no "+
						"generation for the repair to write",
					uint64(math.MaxUint64),
				)),
			))
		})

		It("Should rebuild a lost commit, and set its damaged log aside", func(
			ctx SpecContext,
		) {
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10}, []telem.TimeStamp{11},
					[]telem.TimeStamp{12})
				commitOn(ctx, db, other, switched)
			})
			breakCommits(1)
			heads := breakHeads()
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFiles).To(HaveExactElements(lostHeads(heads...)...))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.BadFrames[0].Name).To(Equal(log.Name(1) + ".damaged"))
			Expect(MustSucceed(fs.Exists(log.Name(1) + ".damaged"))).To(BeTrue())
			Expect(rep.Repaired).To(BeTrue())
			expectAll(ctx)
		})

		It("Should rebuild a lost commit before the switch of a part by the samples "+
			"that the part holds, when a later record names a segment of the part", func(
			ctx SpecContext,
		) {
			capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				// One writer keeps the Commit of 13 in the alignment domain of 12.
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    dataTypes,
					Clock:    idx,
					Channels: keys,
					Start:    10 * telem.SecondTS,
				}))
				for _, s := range []telem.TimeStamp{10, 11, 12} {
					step(ctx, w, keys, s)
				}
				commitOn(ctx, db, other, switched)
				step(ctx, w, keys, 13)
				Expect(w.Close(ctx)).To(Succeed())
				del(ctx, db, keys, 10, 11)
			})
			h, s := MustSucceed2(checkpoint.Read(fs, 2))
			writePart(h.DB, 7, 2, *s)
			breakCommits(2)
			breakHeads()
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Rebuilt).To(ContainElement(SatisfyAll(
				HaveField("Key", data),
				HaveField("Samples", int64(1)),
			)))
			expectRead(ctx, seconds(11, 12, 13), []int64{11, 12, 13})
		})

		It("Should list a missing part of a head that passes as a bad part, not "+
			"rebuild from the logs", func(ctx SpecContext) {
			h, s := writeSealed(ctx)
			s.Limits.Parts = 7
			writeHead(fs, h.DB, 3, s)
			Expect(fs.Remove(fmt.Sprintf("%016x.part", 7))).To(Succeed())
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadParts).To(ConsistOf(HaveField("ID", uint64(7))))
			Expect(rep.BadFiles).ToNot(ContainElement(
				HaveField("File", HaveSuffix(".head")),
			))
			Expect(rep.Repaired).To(BeTrue())
		})

		It("Should return the error of recovery when no head and no log header passes",
			func(ctx SpecContext) {
				write(ctx, []telem.TimeStamp{10, 11, 12})
				breakHeads()
				flip(32)
				flip(log.HeaderCopy + 32)
				before := snapshotFS(fs)
				Expect(repair(ctx, yes)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("no head of the database passes")),
				))
				Expect(snapshotFS(fs)).To(Equal(before))
			})

		// Each entry writes one stamp at a time from 10 s, deletes some of them, and
		// writes those again.
		DescribeTable(
			"Should keep samples written again after an older log's delete of",
			func(ctx SpecContext, count int, from telem.TimeStamp, again int) {
				capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
				singles := func(first telem.TimeStamp, n int) [][]telem.TimeStamp {
					return slices.Collect(slices.Chunk(stretch(first, n), 1))
				}
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, singles(10, count)...)
					del(ctx, db, keys, from, from+telem.TimeStamp(again))
					commitEach(ctx, db, keys, singles(from, again)...)
					commitOn(ctx, db, GenerateChannelKey(), switched)
				})
				h, s := MustSucceed2(checkpoint.Read(fs, 2))
				writePart(h.DB, 7, 2, *s)
				breakHeads()
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Skipped).To(BeEmpty())
				want := numbers(10, count)
				expectRead(ctx, seconds(want...), want)
			},
			Entry("samples in the middle", 5, telem.TimeStamp(11), 2),
			Entry("every sample", 3, telem.TimeStamp(10), 3),
		)

		It(
			"Should keep the data of a commit whose clock segment a later part holds",
			func(
				ctx SpecContext,
			) {
				h, s := writeSealed(ctx)
				s.Channels = slices.DeleteFunc(
					slices.Clone(s.Channels),
					func(ch *state.Channel) bool { return ch.Key != idx },
				)
				writePart(h.DB, 7, 2, s)
				breakHeads()
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Skipped).To(BeEmpty())
				expectAll(ctx)
			},
		)

		It(
			"Should leave unplaced the data of a lost Commit when only a part holds the "+
				"segments of its clock",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys,
						stretch(1, 2),
						stretch(10, 10),
						stretch(20, 10),
					)
					del(ctx, db, keys, 14, 17)
					commitEach(ctx, db, []cesium.ChannelKey{idx}, stretch(14, 3))
					del(ctx, db, []cesium.ChannelKey{data}, 17, 19)
				})
				capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
				within(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(40, 2))
					commitOn(ctx, db, GenerateChannelKey(), switched)
				})
				seg := segmentIDs(data)[0]
				h, s := MustSucceed2(checkpoint.Read(fs, 2))
				s.Channels = slices.Clone(s.Channels)
				for i, ch := range s.Channels {
					var segs []state.Segment
					for seg := range ch.All() {
						if ch.Key == idx {
							segs = append(segs, *seg)
						}
					}
					s.Channels[i] = state.NewChannel(ch.Key, segs...)
				}
				writePart(h.DB, 7, 2, *s)
				breakHeads()
				// The Commit of the samples from 10 seconds.
				breakCommits(1)
				// The delete of the clock and the data from 14 seconds.
				breakFrames("Tombstone", 0)
				rep := MustSucceed(repair(ctx, yes))
				// The clock wrote 14 to 16 seconds again with no data, so a place by
				// its stamps would bring back the deleted samples of the data there.
				Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data),
					HaveField("Segment", seg),
					HaveField("Samples", BeEquivalentTo(10)),
					HaveField("Reason", "its clock has no bytes in the gap"),
				)))
				f := readKeys(ctx, idx, data)
				Expect(samplesOf(f, idx)).To(Equal(seconds(
					1, 2, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
					20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 40, 41,
				)))
				Expect(samplesOf(f, data)).To(Equal([]int64{
					1, 2, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 40, 41,
				}))
			},
		)

		It("Should apply a delete in the log of the switch of a part to the part", func(
			ctx SpecContext,
		) {
			capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10}, []telem.TimeStamp{11},
					[]telem.TimeStamp{12})
				commitOn(ctx, db, other, switched)
				del(ctx, db, keys, 11, 12)
			})
			h, s := MustSucceed2(checkpoint.Read(fs, 2))
			writePart(h.DB, 7, 2, *s)
			breakHeads()
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(BeEmpty())
			_, values := read(ctx)
			Expect(values).To(Equal([]int64{10, 12}))
		})

		It("Should not list a delete of a key whose segments a later part holds", func(
			ctx SpecContext,
		) {
			capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
			first, second := GenerateChannelKey(), GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10}, []telem.TimeStamp{11},
					[]telem.TimeStamp{12})
				commitOn(ctx, db, first, switched)
				del(ctx, db, keys, 11, 12)
				commitOn(ctx, db, second, switchedTo(3))
			})
			Expect(fs.Exists(log.Name(1))).To(BeFalse())
			h, s := MustSucceed2(checkpoint.Read(fs, 3))
			writePart(h.DB, 7, 3, *s)
			breakHeads()
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(BeEmpty())
			_, values := read(ctx)
			Expect(values).To(Equal([]int64{10, 12}))
		})

		// each holds 10 to 13, each in its own commit, so two segments hold them.
		each := [][]telem.TimeStamp{{10}, {11}, {12}, {13}}
		// writeAgain commits first on both channels and switches to log 2, deletes tr
		// of chs, commits batches on chs, and switches to log 4. Part 7 holds what
		// switch 2 left, and part 8 what switch 3 left in the segments that kept
		// accepts. writeAgain returns the bytes of each segment file that the delete
		// removed, by name.
		writeAgain := func(
			ctx context.Context,
			first [][]telem.TimeStamp,
			chs []cesium.ChannelKey,
			tr telem.TimeRange,
			kept func(older *state.Snapshot, id uint64) bool,
			batches ...[]telem.TimeStamp,
		) map[string][]byte {
			GinkgoHelper()
			capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
			var (
				db     uint64
				s2, s3 *state.Snapshot
				files  = make(map[string][]byte)
			)
			session(ctx, func(d *cesium.DB) {
				commitEach(ctx, d, keys, first...)
				commitOn(ctx, d, GenerateChannelKey(), switched)
				var h checkpoint.Header
				h, s2 = MustSucceed2(checkpoint.Read(fs, 2))
				db = h.DB
				for _, key := range chs {
					for _, id := range segmentIDs(key) {
						name := segmentPath(key, id)
						files[name] = MustSucceed(xfs.ReadFile(fs, name))
					}
				}
				Expect(d.DeleteTimeRange(ctx, chs, nil, tr)).To(Succeed())
				if len(batches) > 0 {
					commitEach(ctx, d, chs, batches...)
				}
				commitOn(ctx, d, GenerateChannelKey(), switchedTo(3))
				_, s3 = MustSucceed2(checkpoint.Read(fs, 3))
				commitOn(ctx, d, GenerateChannelKey(), switchedTo(4))
			})
			Expect(fs.Exists(log.Name(2))).To(BeFalse())
			for name := range files {
				if MustSucceed(fs.Exists(name)) {
					delete(files, name)
				}
			}
			writePart(db, 7, 2, *s2)
			s3.Channels = slices.Clone(s3.Channels)
			for i, ch := range s3.Channels {
				var segs []state.Segment
				for seg := range ch.All() {
					if kept(s2, seg.ID) {
						segs = append(segs, *seg)
					}
				}
				s3.Channels[i] = state.NewChannel(ch.Key, segs...)
			}
			writePart(db, 8, 3, *s3)
			breakHeads()
			return files
		}
		// every accepts each segment.
		every := func(*state.Snapshot, uint64) bool { return true }
		// written accepts each segment that older does not hold.
		written := func(older *state.Snapshot, id uint64) bool {
			for _, ch := range older.Channels {
				for seg := range ch.All() {
					if seg.ID == id {
						return false
					}
				}
			}
			return true
		}
		all := (10 * telem.SecondTS).Range(14 * telem.SecondTS)
		// expectFour expects the root to open with 10 to 13 of both channels.
		expectFour := func(ctx context.Context) {
			GinkgoHelper()
			expectRead(ctx, seconds(10, 11, 12, 13), []int64{10, 11, 12, 13})
		}

		// expectNoneLost expects rep to list no segment of either channel as lost.
		expectNoneLost := func(rep cesium.Report) {
			GinkgoHelper()
			ofKeys := HaveField("Key", BeElementOf(idx, data))
			Expect(rep.Unplaced).ToNot(ContainElement(ofKeys))
			Expect(rep.Unrecovered).ToNot(ContainElement(ofKeys))
			Expect(rep.Skipped).ToNot(ContainElement(ofKeys))
		}

		It(
			"Should repair a root whose parts hold a range deleted and written again",
			func(
				ctx SpecContext,
			) {
				files := writeAgain(ctx, each, keys, all, every, each...)
				Expect(files).To(HaveLen(4))
				rep := MustSucceed(repair(ctx, yes))
				removed := make([]string, 0, len(rep.Removed))
				for _, r := range rep.Removed {
					removed = append(removed, segmentPath(r.Key, r.Segment))
				}
				Expect(removed).To(ConsistOf(slices.Collect(maps.Keys(files))))
				Expect(rep.Revived).To(BeEmpty())
				expectNoneLost(rep)
				expectFour(ctx)
			},
		)

		It(
			"Should take the newer of two segments of a key at the same alignments",
			func(
				ctx SpecContext,
			) {
				files := writeAgain(
					ctx,
					each,
					[]cesium.ChannelKey{data},
					all,
					every,
					each...,
				)
				Expect(files).To(HaveLen(2))
				for name, b := range files {
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				}
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).To(BeEmpty())
				expectNoneLost(rep)
				expectFour(ctx)
				for name := range files {
					Expect(fs.Exists(name)).To(BeFalse())
				}
			},
		)

		DescribeTable(
			"Should refuse parts that hold two segments of a key in one range",
			func(
				ctx SpecContext,
				chs func() []cesium.ChannelKey,
				tr telem.TimeRange,
				kept func(*state.Snapshot, uint64) bool,
				batches [][]telem.TimeStamp,
			) {
				files := writeAgain(ctx, each, chs(), tr, kept, batches...)
				for name, b := range files {
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				}
				key := chs()[0]
				ids := segmentIDs(key)
				before := snapshotFS(fs)
				Expect(repair(ctx, yes)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(segmentPath(key, ids[0])+" and ")),
					MatchError(ContainSubstring(fmt.Sprintf(
						"%s both hold samples of key %d from ",
						segmentPath(key, ids[2]),
						key,
					))),
				))
				Expect(snapshotFS(fs)).To(Equal(before))
			},
			Entry(
				"when they hold other alignments",
				func() []cesium.ChannelKey { return keys },
				all,
				every,
				[][]telem.TimeStamp{{10}, {11}, {12}, {13}},
			),
			Entry(
				"when the newer one holds samples of two older ones",
				func() []cesium.ChannelKey { return []cesium.ChannelKey{data} },
				(11*telem.SecondTS).Range(13*telem.SecondTS),
				written,
				[][]telem.TimeStamp{{11}, {12}},
			),
		)

		// switchAfter appends an entry of records to log g, then makes log g+1, which
		// holds no frame.
		switchAfter := func(g uint64, records ...log.Record) {
			GinkgoHelper()
			b := MustSucceed(xfs.ReadFile(fs, log.Name(g)))
			db := MustBeOK(log.HeaderDB(b))
			h := MustSucceed(log.DecodeHeader(b, db, g, 0))
			end, next, prev := uint64(log.FramesStart), h.Sequence, h.CRC()
			for off := end; off+log.FrameHeaderSize <= uint64(len(b)); off += 8 {
				if _, ok := log.FrameSize(b[off:]); !ok {
					continue
				}
				fr := MustSucceed(log.DecodeFrame(b[off:], db, g, off))
				next, prev = fr.Sequence+uint64(fr.Count), fr.CRC
				end = off + uint64(fr.Size())
			}
			end = (end + log.BlockSize - 1) / log.BlockSize * log.BlockSize
			var e log.Entry
			for _, r := range records {
				e.Add(r)
			}
			fr := log.Frame{Count: 1, Sequence: next, PrevCRC: prev, Entries: e.Bytes()}
			copy(b[end:], fr.Append(nil, db, g, end))
			Expect(xfs.WriteFile(fs, log.Name(g), b)).To(Succeed())
			Expect(log.Prepare(fs, g+1, int64(len(b)))).To(Succeed())
			f := MustSucceed(fs.Open(log.Name(g+1), os.O_RDWR))
			Expect(log.WriteHeader(f, log.Header{
				DB:         db,
				Generation: g + 1,
				Sequence:   next + 1,
				Size:       uint64(len(b)),
				PrevCRC:    fr.CRC,
			})).To(Succeed())
			Expect(f.Close()).To(Succeed())
		}

		DescribeTable(
			"Should set aside a segment when a newer one holds some of its samples",
			func(
				ctx SpecContext,
				tr telem.TimeRange,
				again []telem.TimeStamp,
				left []int64,
			) {
				files := writeAgain(
					ctx,
					[][]telem.TimeStamp{{10, 11, 12, 13}},
					[]cesium.ChannelKey{data},
					tr,
					written,
					again,
				)
				for name, b := range files {
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				}
				ids := segmentIDs(data)
				older := segmentPath(data, ids[0])
				b := MustSucceed(xfs.ReadFile(fs, older))
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unrecovered).To(ContainElement(cesium.RepairFile{
					Key:     data,
					Segment: ids[0],
					Bytes:   telem.Size(len(b)),
					Reason: segmentPath(
						data,
						ids[1],
					) + " holds only some of its samples",
					Name: older + ".unrecovered",
				}))
				expectRead(ctx, seconds(10, 11, 12, 13), left)
				Expect(MustSucceed(xfs.ReadFile(fs, older+".unrecovered"))).To(Equal(b))
			},
			// The newer segment is what a rewrite leaves after a delete of 12 and 13.
			Entry(
				"when a delete took the others",
				all,
				[]telem.TimeStamp{10, 11},
				[]int64{10, 11},
			),
			// The part that held the older segment cut to 10 and 11 is lost.
			Entry(
				"when the others were live",
				(12*telem.SecondTS).Range(14*telem.SecondTS),
				[]telem.TimeStamp{12, 13},
				[]int64{12, 13},
			),
		)

		It(
			"Should list a converted segment that gives way to a newer one, and keep its "+
				"old file in place",
			func(ctx SpecContext) {
				stamps := []telem.TimeStamp{10, 11, 12, 13}
				ptr := oldlayout.Pointer{
					TimeRange: all,
					File:      1,
					Size:      uint32(len(stamps) * 8),
				}
				Expect(oldlayout.Write(fs,
					oldlayout.Key{
						Channel: oldlayout.Channel{
							Name:     "time",
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
							Version:  3,
						},
						Counter:  1,
						Pointers: []oldlayout.Pointer{ptr},
						Files: map[uint16][]byte{
							1: telem.NewSeriesSecondsTSV(stamps...).Data,
						},
					},
					oldlayout.Key{
						Channel: oldlayout.Channel{
							Name:     "data",
							Key:      data,
							Index:    idx,
							DataType: telem.Int64T,
							Version:  3,
						},
						Counter:  1,
						Pointers: []oldlayout.Pointer{ptr},
						// The old file holds bytes past the segment, as of another
						// segment that shares it.
						Files: map[uint16][]byte{
							1: append(
								telem.NewSeries([]int64{10, 11, 12, 13}).Data,
								make([]byte, 8)...,
							),
						},
					},
				)).To(Succeed())
				old := fmt.Sprintf("%d/1.domain", data)
				b := MustSucceed(xfs.ReadFile(fs, old))
				capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
				var (
					db     uint64
					s2, s3 *state.Snapshot
				)
				within(ctx, func(d *cesium.DB) {
					commitOn(ctx, d, GenerateChannelKey(), switched)
					var h checkpoint.Header
					h, s2 = MustSucceed2(checkpoint.Read(fs, 2))
					db = h.DB
					Expect(d.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data},
						nil,
						all,
					)).To(Succeed())
					commitEach(
						ctx,
						d,
						[]cesium.ChannelKey{data},
						[]telem.TimeStamp{10, 11},
					)
					commitOn(ctx, d, GenerateChannelKey(), switchedTo(3))
					_, s3 = MustSucceed2(checkpoint.Read(fs, 3))
					commitOn(ctx, d, GenerateChannelKey(), switchedTo(4))
				})
				if !MustSucceed(fs.Exists(old)) {
					Expect(xfs.WriteFile(fs, old, b)).To(Succeed())
				}
				// segmentOf returns the segment of data in s that File selects.
				segmentOf := func(s *state.Snapshot, converted bool) state.Segment {
					GinkgoHelper()
					for _, ch := range s.Channels {
						if ch.Key != data {
							continue
						}
						for seg := range ch.All() {
							if (seg.File != 0) == converted {
								return *seg
							}
						}
					}
					Fail("no segment of data in the snapshot")
					return state.Segment{}
				}
				older := segmentOf(s2, true)
				newer := segmentOf(s3, false)
				writePart(db, 7, 2, *s2)
				s3.Channels = slices.Clone(s3.Channels)
				for i, ch := range s3.Channels {
					var segs []state.Segment
					for seg := range ch.All() {
						if written(s2, seg.ID) {
							segs = append(segs, *seg)
						}
					}
					s3.Channels[i] = state.NewChannel(ch.Key, segs...)
				}
				writePart(db, 8, 3, *s3)
				breakHeads()
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unrecovered).To(ContainElement(SatisfyAll(
					HaveField("Key", data),
					HaveField("Segment", older.ID),
					HaveField("Filename()", old),
					HaveField("Bytes", telem.Size(older.Length)),
					HaveField(
						"Reason",
						segmentPath(data, newer.ID)+" holds only some of its samples",
					),
					HaveField("Name", ""),
				)))
				Expect(MustSucceed(xfs.ReadFile(fs, old))).To(Equal(b))
				Expect(MustSucceed(fs.Exists(old + ".unrecovered"))).To(BeFalse())
				expectRead(ctx, seconds(10, 11, 12, 13), []int64{10, 11})
			},
		)

		It(
			"Should take the new segment of a replace in an older log from its part",
			func(
				ctx SpecContext,
			) {
				files := writeAgain(
					ctx,
					each,
					[]cesium.ChannelKey{data},
					all,
					every,
					each...,
				)
				for name, b := range files {
					Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				}
				// The segments that the delete removed stay live until log 4 replaces
				// them,
				// and the part of switch 5 holds the new ones.
				p := MustSucceed(checkpoint.ReadPart(fs, 8))
				Expect(fs.Remove(fmt.Sprintf("%016x.part", 8))).To(Succeed())
				var records []log.Record
				s := state.Snapshot{Channels: p.Channels()}
				ids := segmentIDs(data)
				for _, ch := range s.Channels {
					for seg := range ch.All() {
						if ch.Key != data {
							continue
						}
						records = append(
							records,
							&log.Create{
								Segment:  seg.ID,
								Key:      ch.Key,
								Clock:    seg.Clock,
								Version:  seg.Version,
								DataType: seg.DataType,
							},
							&log.Replace{
								Old:     ids[len(records)/2],
								New:     seg.ID,
								Length:  seg.Length,
								TailCRC: seg.TailCRC,
							},
						)
					}
				}
				switchAfter(4, records...)
				s.Limits = state.Limits{Segments: 1 << 20, Alignments: 1 << 20}
				writePart(p.DB, 8, 5, s)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Removed).To(BeEmpty())
				expectNoneLost(rep)
				expectFour(ctx)
				for name := range files {
					Expect(fs.Exists(name)).To(BeFalse())
				}
			},
		)

		It(
			"Should list each key that it loads from a part older than its oldest log",
			func(
				ctx SpecContext,
			) {
				writeAgain(
					ctx,
					each,
					keys,
					(11 * telem.SecondTS).Range(12*telem.SecondTS),
					written,
				)
				rep := MustSucceed(repair(ctx, yes))
				line := func(key cesium.ChannelKey) cesium.Revived {
					return cesium.Revived{
						Key:      key,
						Segments: 2,
						TimeRange: telem.TimeRange{
							Start: 10 * telem.SecondTS,
							End:   13*telem.SecondTS + 1,
						},
					}
				}
				Expect(rep.Revived).To(ContainElements(line(idx), line(data)))
				// Only a lost head held the delete of 11.
				expectFour(ctx)
			},
		)

		It(
			"Should set a log aside that is older than its start",
			func(ctx SpecContext) {
				h, s := writeSealed(ctx)
				writePart(h.DB, 7, 2, s)
				heads := breakHeads()
				flip(32)
				flip(log.HeaderCopy + 32)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(ConsistOf(append(
					lostHeads(heads...),
					badFile(log.Name(1), "no header of the log passes its check"),
				)...))
				Expect(fs.Exists(log.Name(1) + ".damaged")).To(BeTrue())
				// Only log 1 and the heads held the open segments with 12. The stamps
				// of the clock prove its samples, and nothing proves those of the data.
				Expect(rep.Rebuilt).To(ContainElement(HaveField("Key", idx)))
				Expect(rep.Unrecovered).To(ContainElement(HaveField("Key", data)))
				_, values := read(ctx)
				Expect(values).To(Equal([]int64{10, 11}))
			},
		)

		DescribeTable(
			"Should go on past a log that is missing, and list it",
			func(ctx SpecContext, lose func(db uint64, s state.Snapshot)) {
				h, s := writeSealed(ctx)
				lose(h.DB, s)
				heads := breakHeads()
				Expect(fs.Remove(log.Name(2))).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.BadFiles).To(ConsistOf(append(
					lostHeads(heads...),
					Equal(cesium.BadFile{
						File:   log.Name(2),
						Reason: "the log is missing",
					}),
				)...))
				expectNoneLost(rep)
				expectAll(ctx)
			},
			Entry(
				"when a head of its switch is there",
				func(uint64, state.Snapshot) {},
			),
			Entry(
				"when a part of its switch is there",
				func(db uint64, s state.Snapshot) {
					writePart(db, 7, 2, s)
					Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
				},
			),
			Entry("when a later log is there", func(uint64, state.Snapshot) {
				switchAfter(2, &log.Reserve{Segments: 1 << 20, Alignments: 1 << 20})
				Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
			}),
		)

		It("Should place a segment that only a head created, by a later commit", func(
			ctx SpecContext,
		) {
			first, second := GenerateChannelKey(), GenerateChannelKey()
			lost := stretch(10, 9000)
			session(ctx, func(db *cesium.DB) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    dataTypes,
					Clock:    idx,
					Channels: keys,
					Start:    10 * telem.SecondTS,
				}))
				for i, b := range [][]telem.TimeStamp{lost, {9010}} {
					MustSucceed2(w.Write(ctx, frame(keys, b...), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Sync(ctx)).To(Succeed())
					if i == 0 {
						commitOn(ctx, db, first, switched)
						commitOn(ctx, db, second, switchedTo(3))
					}
				}
				Expect(w.Close(ctx)).To(Succeed())
			})
			Expect(fs.Exists(log.Name(1))).To(BeFalse())
			heads := breakHeads()
			Expect(heads).To(HaveLen(2))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFiles).To(HaveExactElements(lostHeads(heads...)...))
			for _, key := range keys {
				Expect(rep.Rebuilt).To(ContainElement(SatisfyAll(
					HaveField("Key", key),
					HaveField("Samples", BeEquivalentTo(9000)),
				)))
			}
			stamps, values := read(ctx)
			Expect(values).To(HaveLen(9001))
			Expect(values[:3]).To(Equal([]int64{10, 11, 12}))
			Expect(stamps[9000]).To(Equal(seconds(9010)[0]))
		})
	})

	It("Should list the unchecked last block of a lost last commit as a tail, and "+
		"place its clock up to the last checked block", func(ctx SpecContext) {
		other := GenerateChannelKey()
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys, []telem.TimeStamp{10, 11}, stretch(12, 9000))
			commitOn(ctx, db, other, func(s telem.TimeStamp) bool { return s > 1 })
		})
		breakCommits(1)
		rep := MustSucceed(repair(ctx, yes))
		segs := [2]uint64{segmentIDs(idx)[0], segmentIDs(data)[0]}
		// The lost commit ends 6480 bytes into block 1, which only its Commit checks.
		tail := "the last block of a lost commit, whose checksum was in the bad frame"
		Expect(rep.Tails).To(ConsistOf(
			cesium.RepairExtent{
				Key:     idx,
				Segment: segs[0],
				Bytes:   6480,
				Open:    true,
				Reason:  tail,
			},
			cesium.RepairExtent{
				Key:     data,
				Segment: segs[1],
				Bytes:   6480,
				Open:    true,
				Reason:  tail,
			},
		))
		Expect(rep.Rebuilt).To(Equal([]cesium.RepairExtent{{
			Key:       idx,
			Segment:   segs[0],
			Bytes:     65_520,
			Samples:   8190,
			TimeRange: (12 * telem.SecondTS).Range(8201*telem.SecondTS + 1),
			Open:      true,
		}}))
		Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
			Key:     data,
			Segment: segs[1],
			Bytes:   65_520,
			Samples: 8190,
			Open:    true,
			Reason:  "no later record ends it, so its count is not known",
		}}))
		expectRead(
			ctx,
			seconds(append([]int64{10, 11}, numbers(12, 8190)...)...),
			[]int64{10, 11},
		)
	})

	It("Should start a rebuilt range at the committed length, so a delete of the "+
		"samples before it stays", func(ctx SpecContext) {
		other := GenerateChannelKey()
		session(ctx, func(db *cesium.DB) {
			commitEach(ctx, db, keys, stretch(1, 5), stretch(6, 5))
			// The full first block of these samples reaches the files, and no record
			// names them.
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    dataTypes,
				Clock:    idx,
				Channels: keys,
				Start:    11 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, frame(keys, stretch(11, 10_000)...), nil))
			Expect(w.Close(ctx)).To(Succeed())
			del(ctx, db, keys, 9, 11)
			commitOn(ctx, db, other, func(s telem.TimeStamp) bool { return s > 3 })
		})
		// The second Commit of other.
		breakCommits(3)
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Rebuilt).To(ContainElement(cesium.RepairExtent{
			Key:       idx,
			Segment:   segmentIDs(idx)[0],
			Bytes:     65_456,
			Samples:   8182,
			TimeRange: (11 * telem.SecondTS).Range(8192*telem.SecondTS + 1),
			Open:      true,
		}))
		Expect(rep.Unplaced).To(ContainElement(cesium.RepairExtent{
			Key:     data,
			Segment: segmentIDs(data)[0],
			Bytes:   65_456,
			Samples: 8182,
			Open:    true,
			Reason:  "no later record ends it, so its count is not known",
		}))
		expectRead(
			ctx,
			seconds(append(numbers(1, 8), numbers(11, 8182)...)...),
			numbers(1, 8),
		)
	})

	Describe("A later Commit with a slot that breaks a rule", func() {
		var other cesium.ChannelKey
		BeforeEach(func() { other = GenerateChannelKey() })
		// span is the time range of the samples at seconds from first to last.
		span := func(first, last telem.TimeStamp) telem.TimeRange {
			return (first * telem.SecondTS).Range(last*telem.SecondTS + 1)
		}
		// uneven returns a frame of chs at 10, 11.5, 12.5, and 13 seconds, which has
		// the ends and the count of the frame at 10, 11, 12, and 13 seconds. Each value
		// of a data channel is ten times its second.
		uneven := func(chs []cesium.ChannelKey) cesium.Frame {
			series := make([]telem.Series, len(chs))
			for i, ch := range chs {
				series[i] = telem.NewSeriesV[int64](100, 115, 125, 130)
				if ch == idx {
					series[i] = telem.NewSeriesV(
						10*telem.SecondTS,
						11_500*telem.MillisecondTS,
						12_500*telem.MillisecondTS,
						13*telem.SecondTS,
					)
				}
			}
			return telem.MultiFrame(chs, series)
		}

		It(
			"Should leave out the channel whose delete was lost, and read its next "+
				"Commit at its own stamps",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 4))
					commitEach(
						ctx,
						db,
						[]cesium.ChannelKey{idx},
						[]telem.TimeStamp{14, 15},
					)
					del(ctx, db, []cesium.ChannelKey{data}, 10, 12)
					chs := []cesium.ChannelKey{data, other}
					commitEach(ctx, db, chs, []telem.TimeStamp{10, 11})
					commitEach(ctx, db, chs, []telem.TimeStamp{14, 15})
				}, other)
				segs := segmentIDs(data)
				Expect(segs).To(HaveLen(2))
				breakFrames("Tombstone", 0)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", "Commit"),
					HaveField("Reason", ContainSubstring("overlaps its pointer")),
				)))
				Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
					Key:       data,
					Segment:   segs[1],
					Bytes:     16,
					Samples:   2,
					TimeRange: span(10, 11),
					Reason:    rep.Skipped[0].Reason,
				}}))
				f := readKeys(ctx, data, other)
				Expect(samplesOf(f, data)).To(Equal(numbers(10, 6)))
				Expect(samplesOf(f, other)).To(Equal([]int64{10, 11, 14, 15}))
			},
		)

		It("Should not list the bytes that it leaves out when a later delete removed "+
			"their file",
			func(ctx SpecContext) {
				chs := []cesium.ChannelKey{data, other}
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 4))
					del(ctx, db, []cesium.ChannelKey{data}, 10, 12)
					commitEach(ctx, db, chs, []telem.TimeStamp{10, 11})
					del(ctx, db, []cesium.ChannelKey{data}, 10, 14)
				}, other)
				within(ctx, func(*cesium.DB) {})
				Expect(segmentIDs(data)).To(BeEmpty())
				breakFrames("Tombstone", 0)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Skipped).To(ContainElement(SatisfyAll(
					HaveField("Kind", "Commit"),
					HaveField("Reason", ContainSubstring("overlaps its pointer")),
				)))
				Expect(rep.Unplaced).To(BeEmpty())
				f := readKeys(ctx, chs...)
				Expect(samplesOf(f, data)).To(BeEmpty())
				Expect(samplesOf(f, other)).To(Equal(numbers(10, 2)))
			},
		)

		It(
			"Should leave out every channel when the delete of the index was lost, "+
				"and read the next Commit at its own stamps",
			func(ctx SpecContext) {
				chs := []cesium.ChannelKey{idx, other}
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, stretch(10, 4))
					del(ctx, db, keys, 10, 12)
					commitEach(ctx, db, chs, []telem.TimeStamp{10, 11})
					commitEach(ctx, db, chs, []telem.TimeStamp{16, 17})
				}, other)
				breakFrames("Tombstone", 0)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", "Commit"),
					HaveField("Reason", ContainSubstring("overlaps its pointer")),
				)))
				Expect(rep.Unplaced).To(HaveLen(2))
				Expect(rep.Unplaced).To(HaveEach(SatisfyAll(
					HaveField("Bytes", Equal(16*telem.Byte)),
					HaveField("Samples", BeEquivalentTo(2)),
					HaveField("TimeRange", span(10, 11)),
					HaveField("Reason", rep.Skipped[0].Reason),
				)))
				f := readKeys(ctx, chs...)
				Expect(samplesOf(f, idx)).To(Equal(seconds(10, 11, 12, 13, 16, 17)))
				Expect(samplesOf(f, other)).To(Equal([]int64{16, 17}))
			},
		)

		It(
			"Should not place the data of an index segment that it cannot place on "+
				"older stamps with the same ends",
			func(ctx SpecContext) {
				chs := []cesium.ChannelKey{idx, other}
				session(ctx, func(db *cesium.DB) {
					commitEach(
						ctx,
						db,
						keys,
						[]telem.TimeStamp{1, 2},
						stretch(10, 4),
						[]telem.TimeStamp{20, 21},
					)
					commitEach(
						ctx,
						db,
						[]cesium.ChannelKey{other},
						[]telem.TimeStamp{1, 2},
					)
					del(ctx, db, keys, 10, 14)
					commitFrames(
						ctx,
						db,
						chs,
						5*telem.SecondTS,
						frame(chs, 5, 6),
						uneven(chs),
					)
				}, other)
				breakFrames("Tombstone", 0)
				breakCommits(4)
				segs := segmentIDs(idx)
				Expect(segs).To(HaveLen(2))
				name := segmentPath(idx, segs[1])
				b := MustSucceed(xfs.ReadFile(fs, name))
				b[4] ^= 0xFF
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Unrecovered).To(HaveExactElements(HaveField("Key", idx)))
				Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", "Commit"),
					HaveField("Reason", ContainSubstring("that no pointer holds")),
				)))
				Expect(rep.Unplaced).To(ContainElement(cesium.RepairExtent{
					Key:       other,
					Segment:   segmentIDs(other)[0],
					Bytes:     32,
					Samples:   4,
					TimeRange: span(10, 13),
					Reason:    rep.Skipped[0].Reason,
				}))
				f := readKeys(ctx, chs...)
				Expect(
					samplesOf(f, idx),
				).To(Equal(seconds(1, 2, 10, 11, 12, 13, 20, 21)))
				Expect(samplesOf(f, other)).To(Equal([]int64{1, 2}))
			},
		)

		It(
			"Should not place data on the stamps of a lost delete that have the same "+
				"ends",
			func(ctx SpecContext) {
				session(ctx, func(db *cesium.DB) {
					commitEach(ctx, db, keys, []telem.TimeStamp{1, 2}, stretch(10, 4))
					del(ctx, db, keys, 10, 14)
					start := 10 * telem.SecondTS
					clock := []cesium.ChannelKey{idx}
					commitFrames(ctx, db, clock, start, uneven(clock))
					stored := []cesium.ChannelKey{other}
					commitFrames(ctx, db, stored, start, uneven(stored))
				}, other)
				breakFrames("Tombstone", 0)
				breakCommits(2)
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(BeEmpty())
				Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
					HaveField("Kind", "Commit"),
					HaveField("Reason", ContainSubstring("that no pointer holds")),
				)))
				f := readKeys(ctx, idx, other)
				Expect(samplesOf(f, idx)).To(Equal(seconds(1, 2, 10, 11, 12, 13)))
				Expect(samplesOf(f, other)).To(BeEmpty())
			},
		)

		It("Should apply a Commit of data on stored stamps that two segments of its "+
			"clock hold", func(ctx SpecContext) {
			capped = []cesium.Option{cesium.WithFileSizeCap(16 * telem.Byte)}
			session(ctx, func(db *cesium.DB) {
				commitOn(ctx, db, GenerateChannelKey(), func(s telem.TimeStamp) bool {
					return s > 2
				})
				commitEach(
					ctx,
					db,
					[]cesium.ChannelKey{idx},
					[]telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13},
				)
				commitEach(
					ctx,
					db,
					[]cesium.ChannelKey{data},
					[]telem.TimeStamp{11, 12},
				)
			})
			Expect(segmentIDs(idx)).To(HaveLen(2))
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Skipped).To(BeEmpty())
			expectRead(ctx, seconds(10, 11, 12, 13), []int64{11, 12})
		})
	})

	Describe("A segment that ends with no sample", func() {
		// kept opens the repaired root twice, as the first open seals a segment and the
		// next removes the file of one with no sample, and expects name set aside with
		// its bytes b.
		kept := func(ctx context.Context, name string, b []byte) {
			GinkgoHelper()
			for range 2 {
				readKeys(ctx, idx)
			}
			Expect(fs.Exists(name)).To(BeFalse())
			Expect(xfs.ReadFile(fs, name+".unrecovered")).To(Equal(b))
		}

		It("Should set its file aside when a later Seal ends its unplaced range", func(
			ctx SpecContext,
		) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, []cesium.ChannelKey{idx}, stretch(10, 9000))
				commitEach(ctx, db, []cesium.ChannelKey{data}, stretch(10, 9000))
				commitOn(ctx, db, GenerateChannelKey(), switched)
			})
			breakCommits(1)
			Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
			seg := segmentIDs(data)[0]
			name := segmentPath(data, seg)
			b := MustSucceed(xfs.ReadFile(fs, name))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:     data,
				Segment: seg,
				Bytes:   72_000,
				Samples: 9000,
				Reason:  "its clock has no bytes in the gap",
			}}))
			Expect(rep.Unplaced[0].Filename()).To(Equal(name))
			Expect(rep.Unrecovered).To(Equal([]cesium.RepairFile{{
				Key:     data,
				Segment: seg,
				Bytes:   telem.Size(len(b)),
				Reason:  "the repair places none of its samples",
				Name:    name + ".unrecovered",
			}}))
			// No sample keeps the unknown unit of the segment.
			Expect(rep.LostUnits).To(BeEmpty())
			kept(ctx, name, b)
		})

		It("Should set its file aside when nothing checks its samples", func(
			ctx SpecContext,
		) {
			emptied(ctx, nil)
			name := segmentPath(data, segmentIDs(data)[0])
			b := MustSucceed(xfs.ReadFile(fs, name))
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Unplaced).To(BeEmpty())
			Expect(rep.Tails).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Bytes", Equal(16*telem.Byte)),
			)))
			Expect(rep.Unrecovered).To(HaveExactElements(SatisfyAll(
				HaveField("Key", data),
				HaveField("Reason", "the repair places none of its samples"),
			)))
			kept(ctx, name, b)
		})
	})

	Describe("A segment file that no record names", func() {
		// gone waits until dir is gone from the root.
		gone := func(dir string) {
			GinkgoHelper()
			Eventually(func() (bool, error) { return fs.Exists(dir) }).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
		}
		// drop deletes key in db, and waits until its directory is gone, which comes
		// after its Drop is durable.
		drop := func(db *cesium.DB, key cesium.ChannelKey) {
			GinkgoHelper()
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			gone(strconv.FormatUint(uint64(key), 10))
		}
		// putBack writes b to the segment file name, and makes its directory.
		putBack := func(name string, b []byte) {
			GinkgoHelper()
			dir := MustSucceed(fs.Sub(path.Dir(name)))
			Expect(xfs.WriteFile(dir, path.Base(name), b)).To(Succeed())
		}
		// reopen opens the database, and waits until the next open removed dir.
		reopen := func(ctx context.Context, dir string) {
			GinkgoHelper()
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			gone(dir)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}

		It("Should leave out the file of a segment that a Drop before the bad frame "+
			"drops, for the next open to remove", func(ctx SpecContext) {
			other := GenerateChannelKey()
			var (
				name string
				kept []byte
			)
			session(ctx, func(db *cesium.DB) {
				commitOn(ctx, db, other, func(s telem.TimeStamp) bool { return s > 2 })
				name = segmentPath(other, segmentIDs(other)[0])
				kept = MustSucceed(xfs.ReadFile(fs, name))
				drop(db, other)
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13}, []telem.TimeStamp{14})
			})
			putBack(name, kept)
			// The two Commits of other come first.
			breakCommits(3)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unrecovered).To(BeEmpty())
			expectRead(ctx, seconds(10, 11, 12, 13, 14), []int64{10, 11, 12, 13, 14})
			reopen(ctx, path.Dir(name))
		})

		It("Should leave out a file that no record names of a key that a Drop after "+
			"the bad frame drops, for the next open to remove", func(ctx SpecContext) {
			other := GenerateChannelKey()
			session(ctx, func(db *cesium.DB) {
				commitOn(ctx, db, other, func(s telem.TimeStamp) bool { return s > 2 })
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13}, []telem.TimeStamp{14})
				drop(db, other)
			})
			name := segmentPath(other, 0xff)
			putBack(name, make([]byte, 70))
			// The two Commits of other come first.
			breakCommits(3)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.BadFrames).To(HaveLen(1))
			Expect(rep.Unrecovered).To(BeEmpty())
			expectRead(ctx, seconds(10, 11, 12, 13, 14), []int64{10, 11, 12, 13, 14})
			reopen(ctx, path.Dir(name))
		})
	})

	It("Should leave the emptied segment of a key that a later Drop drops to the next "+
		"open", func(ctx SpecContext) {
		dir := strconv.FormatUint(uint64(data), 10)
		var name string
		var b []byte
		emptied(ctx, func(db *cesium.DB) {
			name = segmentPath(data, segmentIDs(data)[0])
			b = MustSucceed(xfs.ReadFile(fs, name))
			Expect(db.Delete(keys[1:])).To(Succeed())
			Eventually(func() (bool, error) { return fs.Exists(dir) }).Should(BeFalse())
		})
		Expect(
			xfs.WriteFile(MustSucceed(fs.Sub(dir)), path.Base(name), b),
		).To(Succeed())
		rep := MustSucceed(repair(ctx, yes))
		Expect(rep.Tails).To(HaveExactElements(HaveField("Key", data)))
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(fs.Exists(name)).To(BeTrue())
		db := MustSucceed(open(ctx))
		stop := StartRun(db.Run)
		Eventually(func() (bool, error) { return fs.Exists(dir) }).Should(BeFalse())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	})

	Describe("A range that the repair does not place", func() {
		// writeWords commits 2, 100, and 1 words of 1000 letters on a new text channel
		// timed by idx, from 10 s on, breaks the frame of the second commit, and
		// returns the key of the channel. Each word takes 1004 stream bytes. When
		// sealed is true, a Seal in a newer log takes the place of the third commit.
		writeWords := func(ctx context.Context, sealed bool) cesium.ChannelKey {
			GinkgoHelper()
			text := GenerateChannelKey()
			chs := []cesium.ChannelKey{idx, text}
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			dataTypes[idx] = telem.TimestampT
			dataTypes[text] = telem.StringT
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    dataTypes,
				Clock:    idx,
				Channels: chs,
				Start:    10 * telem.SecondTS,
			}))
			commits := []struct {
				from telem.TimeStamp
				n    int
			}{{10, 2}, {12, 100}, {112, 1}}
			if sealed {
				commits = commits[:2]
			}
			for _, c := range commits {
				words := make([]string, c.n)
				for i := range words {
					words[i] = strings.Repeat("w", 1000)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(chs, []telem.Series{
					telem.NewSeriesSecondsTSV(stretch(c.from, c.n)...),
					telem.NewSeries(words),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
			}
			Expect(w.Close(ctx)).To(Succeed())
			if sealed {
				commitOn(ctx, db, GenerateChannelKey(), switched)
			}
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			breakCommits(1)
			if sealed {
				Expect(fs.Remove(checkpoint.Name(2))).To(Succeed())
			}
			return text
		}

		It("Should list data whose clock has no bytes in the gap", func(
			ctx SpecContext,
		) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, []cesium.ChannelKey{idx}, stretch(10, 6))
				commitEach(
					ctx,
					db,
					[]cesium.ChannelKey{data},
					[]telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13},
					[]telem.TimeStamp{14, 15},
				)
			})
			breakCommits(2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(BeEmpty())
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:     data,
				Segment: segmentIDs(data)[0],
				Bytes:   16,
				Samples: 2,
				Reason:  "its clock has no bytes in the gap",
			}}))
			expectRead(ctx, seconds(10, 11, 12, 13, 14, 15), []int64{10, 11, 14, 15})
		})

		It("Should list closed data that holds another number of samples than its "+
			"clock, and place the clock alone", func(ctx SpecContext) {
			session(ctx, func(db *cesium.DB) {
				commitEach(ctx, db, keys, []telem.TimeStamp{10, 11},
					[]telem.TimeStamp{12, 13, 14})
				commitEach(ctx, db, []cesium.ChannelKey{idx}, []telem.TimeStamp{15, 16},
					[]telem.TimeStamp{17})
				commitEach(ctx, db, []cesium.ChannelKey{data}, []telem.TimeStamp{15})
			})
			// The lost Commits give the clock five stamps, and the data three samples.
			breakCommits(1, 2)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(Equal([]cesium.RepairExtent{{
				Key:       idx,
				Segment:   segmentIDs(idx)[0],
				Bytes:     40,
				Samples:   5,
				TimeRange: (12 * telem.SecondTS).Range(16*telem.SecondTS + 1),
			}}))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:     data,
				Segment: segmentIDs(data)[0],
				Bytes:   24,
				Samples: 3,
				Reason:  "it holds another number of samples than its clock",
			}}))
			expectRead(
				ctx,
				seconds(10, 11, 12, 13, 14, 15, 16, 17),
				[]int64{10, 11, 15},
			)
		})

		DescribeTable(
			"Should list a clock write whose stamps do not rise inside the "+
				"pointers around them",
			func(ctx SpecContext, at int) {
				write(ctx, []telem.TimeStamp{10, 11}, stretch(12, 9000),
					[]telem.TimeStamp{9012})
				breakCommits(1)
				// The stamp at stream offset at goes to 5 s, and block 0 of the clock
				// gets the checksum of its new bytes, so that only the order of the
				// stamps is wrong.
				segs := [2]uint64{segmentIDs(idx)[0], segmentIDs(data)[0]}
				name := segmentPath(idx, segs[0])
				b := MustSucceed(xfs.ReadFile(fs, name))
				binary.LittleEndian.PutUint64(b[at:], uint64(5*telem.SecondTS))
				block := place.Segment(
					logDB(),
					segs[0],
					0,
					1,
					uint8(telem.DataTypeCodeTimestamp),
					idx,
				)
				binary.LittleEndian.PutUint32(
					b[segment.BlockSize:],
					block.Sum(b[:segment.BlockSize]),
				)
				Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
				rep := MustSucceed(repair(ctx, yes))
				Expect(rep.Rebuilt).To(BeEmpty())
				rise := "the stamps of its clock do not rise inside the pointers " +
					"around them"
				Expect(rep.Unplaced).To(ConsistOf(
					cesium.RepairExtent{
						Key:     idx,
						Segment: segs[0],
						Bytes:   72_000,
						Samples: 9000,
						Reason:  rise,
					},
					cesium.RepairExtent{
						Key:     data,
						Segment: segs[1],
						Bytes:   72_000,
						Samples: 9000,
						Reason:  rise,
					},
				))
				expectRead(ctx, seconds(10, 11, 9012), []int64{10, 11, 9012})
			},
			Entry(
				"a first stamp at the last stamp of the pointer before it or below",
				16,
			),
			Entry("a stamp that falls", 16+8*100),
		)

		It(
			"Should list the bytes of a closed range from a block that fails its "+
				"check, and place the samples before it",
			func(ctx SpecContext) {
				write(ctx, []telem.TimeStamp{10, 11}, stretch(12, 20_000),
					[]telem.TimeStamp{20_012})
				breakCommits(1)
				// A byte of block 1 of each segment, after the trailer of block 0.
				flipSegment(idx, 65_540+100)
				flipSegment(data, 65_540+100)
				rep := MustSucceed(repair(ctx, yes))
				segs := [2]uint64{segmentIDs(idx)[0], segmentIDs(data)[0]}
				placed := (12 * telem.SecondTS).Range(8201*telem.SecondTS + 1)
				Expect(rep.Rebuilt).To(ConsistOf(
					cesium.RepairExtent{
						Key:       idx,
						Segment:   segs[0],
						Bytes:     65_520,
						Samples:   8190,
						TimeRange: placed,
					},
					cesium.RepairExtent{
						Key:       data,
						Segment:   segs[1],
						Bytes:     65_520,
						Samples:   8190,
						TimeRange: placed,
					},
				))
				cut := "from a block that fails its check"
				Expect(rep.Unplaced).To(ConsistOf(
					cesium.RepairExtent{
						Key:     idx,
						Segment: segs[0],
						Bytes:   94_480,
						Samples: 11_810,
						Reason:  cut,
					},
					cesium.RepairExtent{
						Key:     data,
						Segment: segs[1],
						Bytes:   94_480,
						Samples: 11_810,
						Reason:  cut,
					},
				))
				want := append(append([]int64{10, 11}, numbers(12, 8190)...), 20_012)
				expectRead(ctx, seconds(want...), want)
			},
		)

		It("Should list the rest of a longer range of a clock write past its shortest "+
			"range in checked blocks", func(ctx SpecContext) {
			write(ctx, []telem.TimeStamp{10, 11}, stretch(12, 20_000),
				[]telem.TimeStamp{20_012})
			breakCommits(1)
			// A byte of block 1 of the data segment, after the trailer of block 0.
			flipSegment(data, 65_540+100)
			rep := MustSucceed(repair(ctx, yes))
			segs := [2]uint64{segmentIDs(idx)[0], segmentIDs(data)[0]}
			Expect(rep.Rebuilt).To(HaveLen(2))
			Expect(rep.Rebuilt).To(HaveEach(SatisfyAll(
				HaveField("Bytes", BeEquivalentTo(65_520)),
				HaveField("Samples", BeEquivalentTo(8190)),
			)))
			Expect(rep.Unplaced).To(ConsistOf(
				cesium.RepairExtent{
					Key:     idx,
					Segment: segs[0],
					Bytes:   94_480,
					Samples: 11_810,
					Reason: "past the end of the samples that every range of its " +
						"clock write holds in checked blocks",
				},
				cesium.RepairExtent{
					Key:     data,
					Segment: segs[1],
					Bytes:   94_480,
					Samples: 11_810,
					Reason:  "from a block that fails its check",
				},
			))
			want := append(append([]int64{10, 11}, numbers(12, 8190)...), 20_012)
			expectRead(ctx, seconds(want...), want)
		})

		It("Should list variable-density samples that do not end at the length of the "+
			"later Commit", func(ctx SpecContext) {
			text := writeWords(ctx, false)
			chs := []cesium.ChannelKey{idx, text}
			// The length of word 70 of the lost commit, at stream offset 72288 in block
			// 1, goes from 1000 to 791, so that a walk of the words passes the length
			// of the later Commit.
			flipSegment(text, 72_288+16)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(Equal([]cesium.RepairExtent{{
				Key:       idx,
				Segment:   segmentIDs(idx)[0],
				Bytes:     800,
				Samples:   100,
				TimeRange: (12 * telem.SecondTS).Range(111*telem.SecondTS + 1),
			}}))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:     text,
				Segment: segmentIDs(text)[0],
				Bytes:   101_404,
				Reason:  "its samples do not end where a later record ends it",
			}}))
			// The text segment ends at the length of the later Commit, so the slot of
			// text breaks a rule.
			Expect(rep.Skipped).To(HaveExactElements(SatisfyAll(
				HaveField("Kind", "Commit"),
				HaveField(
					"TimeRange",
					(112*telem.SecondTS).Range(112*telem.SecondTS+1),
				),
			)))
			db := MustSucceed(open(ctx))
			stop := StartRun(db.Run)
			f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, chs...))
			var stamps []int64
			for _, s := range f.Get(idx).Series {
				for i := range int(s.Len()) {
					stamps = append(stamps, MustSucceed(telem.ValueAs[int64](s, i)))
				}
			}
			got := make([]string, 0, 2)
			for _, s := range f.Get(text).Series {
				got = append(got, s.Unmarshal[string]()...)
			}
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(stamps).To(Equal(seconds(numbers(10, 103)...)))
			Expect(got).To(Equal([]string{
				strings.Repeat("w", 1000),
				strings.Repeat("w", 1000),
			}))
		})

		It("Should list variable-density samples that do not end at the length of the "+
			"later Seal", func(ctx SpecContext) {
			text := writeWords(ctx, true)
			// The same length of word 70 as for a later Commit.
			flipSegment(text, 72_288+16)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Samples", BeEquivalentTo(100)),
			)))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{{
				Key:     text,
				Segment: segmentIDs(text)[0],
				Bytes:   100_400,
				Reason:  "its samples do not end where a later record ends it",
			}}))
			Expect(rep.Skipped).To(BeEmpty())
		})

		It("Should list variable-density samples whose file is cut short", func(
			ctx SpecContext,
		) {
			text := writeWords(ctx, false)
			seg := segmentIDs(text)[0]
			name := segmentPath(text, seg)
			b := MustSucceed(xfs.ReadFile(fs, name))
			Expect(xfs.WriteFile(fs, name, b[:50_000])).To(Succeed())
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(HaveExactElements(SatisfyAll(
				HaveField("Key", idx),
				HaveField("Samples", BeEquivalentTo(100)),
			)))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{
				{
					Key:     text,
					Segment: seg,
					Bytes:   101_404,
					Reason:  "its samples do not end where a later record ends it",
				},
				{
					Key:     text,
					Segment: seg,
					Bytes:   53_412,
					Reason:  "its file holds 50000 of its 103412 committed bytes",
				},
			}))
		})

		It("Should list a range that a later record ends before its length before the "+
			"bad frame", func(ctx SpecContext) {
			write(ctx, []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13},
				[]telem.TimeStamp{14})
			segs := [2]uint64{segmentIDs(idx)[0], segmentIDs(data)[0]}
			// No writer logs a length below an earlier one, so the spec writes the
			// later Commit again with a length of 8 for the data segment, below the 16
			// of the Commit before the bad frame. Each frame from it on is written
			// again, so that each passes its check and links to the frame before it.
			offsets, ends, kinds := frames()
			var commits []int
			for i, k := range kinds {
				if slices.Contains(k, "Commit") {
					commits = append(commits, i)
				}
			}
			db := logDB()
			f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
			var (
				d    log.Decoder
				prev uint32
			)
			for i := commits[2]; i < len(offsets); i++ {
				b := make([]byte, ends[i]-offsets[i])
				MustSucceed(f.ReadAt(b, offsets[i]))
				fr := MustSucceed(log.DecodeFrame(b, db, 1, uint64(offsets[i])))
				if i > commits[2] {
					fr.PrevCRC = prev
				} else {
					var entries []byte
					for rest := fr.Entries; len(rest) > 0; {
						n := MustSucceed(d.Reset(rest))
						var e log.Entry
						for {
							r, more := MustSucceed2(d.Next())
							if !more {
								break
							}
							r = log.Clone(r)
							if c, ok := r.(*log.Commit); ok {
								for k := range c.Slots {
									if c.Slots[k].Segment == segs[1] {
										c.Slots[k].Length = 8
									}
								}
							}
							e.Add(r)
						}
						entries, rest = append(entries, e.Bytes()...), rest[n:]
					}
					fr.Entries = entries
				}
				out := fr.Append(nil, db, 1, uint64(offsets[i]))
				Expect(out).To(HaveLen(len(b)))
				MustSucceed(f.WriteAt(out, offsets[i]))
				prev = fr.CRC
			}
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
			breakCommits(1)
			rep := MustSucceed(repair(ctx, yes))
			Expect(rep.Rebuilt).To(Equal([]cesium.RepairExtent{{
				Key:       idx,
				Segment:   segs[0],
				Bytes:     16,
				Samples:   2,
				TimeRange: (12 * telem.SecondTS).Range(13*telem.SecondTS + 1),
			}}))
			Expect(rep.Unplaced).To(Equal([]cesium.RepairExtent{
				{
					Key:     data,
					Segment: segs[1],
					Reason: "a later record ends it before its length before " +
						"the bad frame",
				},
			}))
			Expect(rep.Skipped).To(HaveExactElements(HaveField("Kind", "Commit")))
			expectRead(ctx, seconds(10, 11, 12, 13, 14), []int64{10, 11})
		})
	})
})

// sameRepair matches the report of a repair that a crash of the repair that made want
// left to it. Such a repair can write a newer log than want names.
func sameRepair(want cesium.Report) types.GomegaMatcher {
	return SatisfyAll(
		HaveField("Generation", BeNumerically(">=", want.Generation)),
		WithTransform(func(got cesium.Report) cesium.Report {
			got.Generation = want.Generation
			return got
		}, Equal(want)),
	)
}

// kindOf returns the name of the type of r, such as "Commit".
func kindOf(r log.Record) string {
	switch r.(type) {
	case *log.Check:
		return "Check"
	case *log.Commit:
		return "Commit"
	case *log.Create:
		return "Create"
	case *log.Seal:
		return "Seal"
	case *log.Tombstone:
		return "Tombstone"
	case *log.Reserve:
		return "Reserve"
	default:
		return "other"
	}
}

// snapshotFS returns the bytes of each file of fs by path.
func snapshotFS(fs xfs.FS) map[string]string {
	GinkgoHelper()
	out := make(map[string]string)
	var walk func(dir string)
	walk = func(dir string) {
		GinkgoHelper()
		for _, info := range MustSucceed(fs.List(dir)) {
			name := info.Name()
			if dir != "" {
				name = dir + "/" + name
			}
			if info.IsDir() {
				walk(name)
				continue
			}
			f := MustSucceed(fs.Open(name, os.O_RDONLY))
			b := make([]byte, info.Size())
			MustSucceed(f.ReadAt(b, 0))
			Expect(f.Close()).To(Succeed())
			out[name] = string(b)
		}
	}
	walk("")
	return out
}

// readBytes returns the bytes of each of keys that a read of db returns.
func readBytes(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
) map[cesium.ChannelKey][]byte {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
	data := make(map[cesium.ChannelKey][]byte, len(keys))
	for _, key := range keys {
		data[key] = []byte{}
		for _, s := range fr.Get(key).Series {
			data[key] = append(data[key], s.Data...)
		}
	}
	return data
}

// errAside is the error of asideFS.
var errAside = errors.New("failed to rename a file aside")

// asideFS fails each rename of a file whose name ends with ext to a name that ends with
// .damaged, as a disk that fails after the commit point of a repair.
type asideFS struct {
	xfs.FS
	ext string
}

func (f asideFS) Sub(name string) (xfs.FS, error) {
	if name == "" {
		return f, nil
	}
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return asideFS{FS: sub, ext: f.ext}, nil
}

func (f asideFS) Rename(from, to string) error {
	if strings.HasSuffix(from, f.ext) && strings.HasSuffix(to, ".damaged") {
		return errAside
	}
	return f.FS.Rename(from, to)
}
