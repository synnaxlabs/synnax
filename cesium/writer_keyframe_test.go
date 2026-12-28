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
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// videoFrame is a frame of the specs: its number, and whether it is a keyframe.
type videoFrame struct {
	n   int
	key bool
}

// encodeVideo returns the series bytes of frames, each with a body of size bytes.
func encodeVideo(size int, frames ...videoFrame) []byte {
	var data []byte
	for _, f := range frames {
		body := make([]byte, 8+size)
		binary.LittleEndian.PutUint64(body, uint64(f.n))
		sample := telem.EncodeVideoSample(telem.VideoSample{
			Codec: telem.VideoCodecH264, Keyframe: f.key, Data: body,
		})
		data = binary.LittleEndian.AppendUint32(data, uint32(len(sample)))
		data = append(data, sample...)
	}
	return data
}

// videoCrashEngine adapts Cesium to the crash harness, with the payload of a record as
// video. Each commit writes a keyframe after two other frames, so the commit after one
// that fills a file splits.
type videoCrashEngine struct{ *crashEngine }

// openVideoCrashEngine returns an Open function as openCrashEngine does, for files of
// 1 kB at most.
func openVideoCrashEngine(
	ack crash.Ack,
	opts ...func() cesium.Option,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	open := openCrashEngine(ack, append(opts, func() cesium.Option {
		return cesium.WithFileSizeCap(telem.Kilobyte)
	})...)
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		e, err := open(ctx, fs)
		if err != nil {
			return nil, err
		}
		inner, ok := e.(*crashEngine)
		if !ok {
			return nil, errors.Newf("%T is not a crash engine", e)
		}
		return videoCrashEngine{crashEngine: inner}, nil
	}
}

// videoOf returns payload as video of at most 16 frames, and the stamps of the record
// id for each of them.
func videoOf(id uint64, payload []byte) (stamps, video telem.Series) {
	var (
		data []byte
		n    int
	)
	for part := range slices.Chunk(payload, len(payload)/16+1) {
		sample := telem.EncodeVideoSample(telem.VideoSample{
			Codec: telem.VideoCodecH264, Keyframe: n == 2, Data: part,
		})
		data = binary.LittleEndian.AppendUint32(data, uint32(len(sample)))
		data = append(data, sample...)
		n++
	}
	return clock(id, n), telem.Series{DataType: telem.VideoT, Data: data}
}

func (e videoCrashEngine) Commit(
	ctx context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	stamps, video := videoOf(r.ID, r.Payload)
	if err := commitOn(
		ctx,
		e.db,
		crashClock,
		stamps.ValueAt[telem.TimeStamp](0),
		map[cesium.ChannelKey]telem.DataType{
			crashClock: telem.TimestampT, crashData: telem.VideoT,
		},
		telem.MultiFrame(
			[]cesium.ChannelKey{crashClock, crashData},
			[]telem.Series{stamps, video},
		),
	); err != nil {
		return 0, err
	}
	return e.ack, nil
}

// Recovered joins the parts of a commit that a split stored in two files. A commit
// whose video does not match its stamps comes back unreadable when Open named a segment
// of one of its keys as corrupt, and with no payload otherwise.
func (e videoCrashEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	fr, err := e.db.Read(ctx, telem.TimeRangeMax, crashClock, crashData)
	if err != nil {
		return nil, err
	}
	parts := make(map[uint64]map[cesium.ChannelKey][]byte)
	for i, key := range fr.KeysSlice() {
		s := SeriesAt(fr, i)
		id := uint64(s.TimeRange.Start / telem.SecondTS)
		if parts[id] == nil {
			parts[id] = make(map[cesium.ChannelKey][]byte)
		}
		parts[id][key] = append(parts[id][key], s.Data...)
	}
	records := make([]crash.Record, 0, len(parts))
	for _, id := range slices.Sorted(maps.Keys(parts)) {
		r := crash.Record{ID: id}
		for b := range (telem.Series{
			DataType: telem.VideoT, Data: parts[id][crashData],
		}).Samples() {
			v, err := telem.DecodeVideoSample(b)
			if err != nil {
				return nil, err
			}
			r.Payload = append(r.Payload, v.Data...)
		}
		stamps, video := videoOf(id, r.Payload)
		if !bytes.Equal(stamps.Data, parts[id][crashClock]) ||
			!bytes.Equal(video.Data, parts[id][crashData]) {
			r.Payload = nil
			r.Unreadable = e.torn.Contains(crashClock) || e.torn.Contains(crashData)
		}
		records = append(records, r)
	}
	return records, nil
}

var _ = DescribeTable("Crash harness, video",
	func(ctx SpecContext, profile crash.Profile) {
		runLogOn(ctx, openVideoCrashEngine, crash.Durable, profile, false)
	},
	Entry("Strict", crash.Strict),
	Entry("Partial", crash.Partial),
	Entry("OldCorruption", crash.OldCorruption),
	Entry("NewCorruption", crash.NewCorruption),
	Entry("RepeatedReadFaults", crash.RepeatedReadFaults),
	Entry("Mixed", crash.Mixed),
)

// decodeVideo returns the frames in data, and the byte offset of each, up to the zeros
// that a rewrite pads a file with.
func decodeVideo(data []byte) (frames []videoFrame, starts []int) {
	GinkgoHelper()
	for at := 0; at < len(data); {
		b, size := telem.UnmarshalVariableSample(data[at:])
		if len(b) == 0 {
			Expect(data[at:]).To(HaveEach(BeZero()), "from byte %d on", at)
			break
		}
		v := MustSucceed(telem.DecodeVideoSample(b))
		n := int(binary.LittleEndian.Uint64(v.Data))
		frames = append(frames, videoFrame{n: n, key: v.Keyframe})
		starts = append(starts, at)
		at += size
	}
	return frames, starts
}

// videoFiles returns the frames in each segment file of key on fs, oldest first, up to
// the first frame of the next file: a file keeps the bytes past its length that moved
// to the next one. It expects each full block to name the last keyframe up to its end.
func videoFiles(fs xfs.FS, key cesium.ChannelKey) [][]videoFrame {
	GinkgoHelper()
	const lastKeyAt = 8
	cfg := segment.Config{Version: segment.KeyframeVersion, Variable: true}
	dir := strconv.FormatUint(uint64(key), 10)
	var files [][]videoFrame
	for _, e := range MustSucceed(fs.List(dir)) {
		if !strings.HasSuffix(e.Name(), ".seg") {
			continue
		}
		b := MustSucceed(xfs.ReadFile(fs, dir+"/"+e.Name()))
		length := cfg.StreamLength(int64(len(b)))
		var (
			stream   []byte
			lastKeys []uint32
		)
		for lo := int64(0); lo < length; lo += segment.BlockSize {
			hi := min(lo+segment.BlockSize, length)
			at := cfg.FileOffset(lo)
			stream = append(stream, b[at:at+hi-lo]...)
			if hi-lo == segment.BlockSize {
				lastKeys = append(lastKeys, binary.LittleEndian.Uint32(
					b[at+segment.BlockSize+lastKeyAt:],
				))
			}
		}
		frames, starts := decodeVideo(stream)
		for blk, got := range lastKeys {
			want := uint32(math.MaxUint32)
			for i, f := range frames {
				if f.key && starts[i] < (blk+1)*segment.BlockSize {
					want = uint32(starts[i])
				}
			}
			Expect(got).To(
				Equal(want),
				"last keyframe of block %d of %s", blk, e.Name(),
			)
		}
		if last := len(files) - 1; last >= 0 {
			next := slices.IndexFunc(files[last], func(f videoFrame) bool {
				return f.n >= frames[0].n
			})
			if next > 0 {
				files[last] = files[last][:next]
			}
		}
		files = append(files, frames)
	}
	return files
}

var _ = Describe("Video files", func() {
	var (
		fs                xfs.FS
		idx, video, other cesium.ChannelKey
		// step is the time from one frame to the next.
		step telem.TimeStamp
	)
	BeforeEach(func() {
		fs, step = xfs.NewMem(), telem.SecondTS
		idx, video, other = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
	})
	stamp := func(n int) telem.TimeStamp { return telem.TimeStamp(n+1) * step }
	// open opens a database on fs, and returns it with a function that closes it.
	open := func(
		ctx context.Context,
		fs xfs.FS,
		maxSize telem.Size,
	) (*cesium.DB, func()) {
		GinkgoHelper()
		db := openDBOnFS(ctx, fs, cesium.WithFileSizeCap(maxSize))
		stop := GoRun(ctx, db.Run)
		return db, func() {
			GinkgoHelper()
			Expect(stop()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
		}
	}
	// openWriter opens a writer of keys on the clock idx from frame first on.
	openWriter := func(
		ctx context.Context,
		db *cesium.DB,
		first int,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		types := map[cesium.ChannelKey]telem.DataType{idx: telem.TimestampT}
		for _, k := range keys {
			if k != idx {
				types[k] = telem.VideoT
			}
		}
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys, Types: types, Clock: idx, Start: stamp(first),
		}))
	}
	stampsOf := func(frames []videoFrame) telem.Series {
		stamps := make([]telem.TimeStamp, len(frames))
		for i, f := range frames {
			stamps[i] = stamp(f.n)
		}
		return telem.NewSeries(stamps)
	}
	// write writes frames with bodies of size bytes to the clock and to video.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		size int,
		frames ...videoFrame,
	) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, video},
			[]telem.Series{
				stampsOf(frames),
				{DataType: telem.VideoT, Data: encodeVideo(size, frames...)},
			},
		), nil))
	}
	commit := func(ctx context.Context, w *cesium.Writer) {
		GinkgoHelper()
		MustSucceed2(w.Commit(ctx, nil))
	}
	// recording returns n frames from first on, of which each at a multiple of gop is a
	// keyframe.
	recording := func(first, n, gop int) []videoFrame {
		frames := make([]videoFrame, n)
		for i := range frames {
			frames[i] = videoFrame{n: first + i, key: (first+i)%gop == 0}
		}
		return frames
	}
	// stored returns the frames of key, and expects each at its stamp.
	stored := func(
		ctx context.Context,
		db *cesium.DB,
		key cesium.ChannelKey,
	) []videoFrame {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, key))
		at := make(map[telem.Alignment]telem.TimeStamp)
		for _, s := range fr.Get(idx).Series {
			for i, ts := range s.Unmarshal[telem.TimeStamp]() {
				at[s.Alignment.AddSamples(uint32(i))] = ts
			}
		}
		var frames []videoFrame
		for _, s := range fr.Get(key).Series {
			more, _ := decodeVideo(s.Data)
			for i, f := range more {
				Expect(at[s.Alignment.AddSamples(uint32(i))]).To(Equal(stamp(f.n)))
			}
			frames = append(frames, more...)
		}
		return frames
	}
	// expectFiles expects the files of key to hold frames in order, and each to start
	// with a keyframe. It returns them.
	expectFiles := func(key cesium.ChannelKey, frames []videoFrame) [][]videoFrame {
		GinkgoHelper()
		files := videoFiles(fs, key)
		Expect(slices.Concat(files...)).To(Equal(frames))
		for i, f := range files {
			Expect(f[0].key).To(BeTrue(), "file %d starts at frame %d", i, f[0].n)
		}
		return files
	}
	// startsOf returns the number of the first frame of each file.
	startsOf := func(files [][]videoFrame) []int {
		starts := make([]int, len(files))
		for i, f := range files {
			starts[i] = f[0].n
		}
		return starts
	}
	// Each frame below takes 114 bytes: a length, a header, and a body.
	const (
		size  = 100
		limit = 1000 * telem.Byte
	)

	DescribeTable("Should start a file at the first keyframe after a commit fills one",
		func(ctx SpecContext, batch, perCommit, gop int, first ...int) {
			db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(limit))
			w := openWriter(ctx, db, 0, idx, video)
			frames := recording(0, 60, gop)
			for i, b := range slices.Collect(slices.Chunk(frames, batch)) {
				write(ctx, w, size, b...)
				if (i+1)%perCommit == 0 {
					commit(ctx, w)
				}
			}
			commit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(startsOf(expectFiles(video, frames))).To(Equal(first))
			Expect(stored(ctx, db, video)).To(Equal(frames))
		},
		Entry("with a commit of each frame", 1, 1, 5, 0, 10, 20, 30, 40, 50),
		Entry("with a keyframe in the middle of each write", 7, 1, 10, 0, 20, 40, 50),
		Entry("with a keyframe in the middle of a commit of many writes", 2, 6, 5,
			0, 15, 25, 40),
		Entry("with a keyframe at the start of a write after others", 5, 3, 20,
			0, 20, 40),
		Entry("with every frame a keyframe", 1, 1, 1, 0, 9, 18, 27, 36, 45, 54),
	)

	It("Should start the files of each video channel at its own keyframes", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(limit))
		w := openWriter(ctx, db, 0, idx, video, other)
		var one, two []videoFrame
		for n := 0; n < 90; n += 6 {
			a, b := recording(n, 6, 5), recording(n, 6, 4)
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, video, other},
				[]telem.Series{
					stampsOf(a),
					{DataType: telem.VideoT, Data: encodeVideo(size, a...)},
					{DataType: telem.VideoT, Data: encodeVideo(size/2, b...)},
				},
			), nil))
			commit(ctx, w)
			one, two = append(one, a...), append(two, b...)
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(startsOf(expectFiles(video, one))).
			To(Equal([]int{0, 15, 25, 40, 55, 70, 85}))
		Expect(startsOf(expectFiles(other, two))).To(Equal([]int{0, 20, 36, 56, 72}))
		Expect(stored(ctx, db, video)).To(Equal(one))
		Expect(stored(ctx, db, other)).To(Equal(two))
	})

	It("Should split a write against the stored stamps of its clock", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(limit))
		clock := openWriter(ctx, db, 0, idx)
		frames := recording(0, 60, 10)
		MustSucceed2(clock.Write(ctx, telem.UnaryFrame(idx, stampsOf(frames)), nil))
		commit(ctx, clock)
		Expect(clock.Sync(ctx)).To(Succeed())
		w := openWriter(ctx, db, 0, video)
		for b := range slices.Chunk(frames, 7) {
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(video, telem.Series{
				DataType: telem.VideoT, Data: encodeVideo(size, b...),
			}), nil))
			commit(ctx, w)
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(expectFiles(video, frames)).To(HaveLen(4))
		Expect(stored(ctx, db, video)).To(Equal(frames))
	})

	It("Should end a file with no new keyframe at twice the limit", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(limit))
		w := openWriter(ctx, db, 0, idx, video)
		frames := recording(0, 60, 1000)
		for _, f := range frames {
			write(ctx, w, size, f)
			commit(ctx, w)
		}
		Expect(w.Close(ctx)).To(Succeed())
		files := videoFiles(fs, video)
		Expect(slices.Concat(files...)).To(Equal(frames))
		Expect(startsOf(files)).To(Equal([]int{0, 18, 36, 54}))
		Expect(stored(ctx, db, video)).To(Equal(frames))
	})

	It("Should start a file at the first keyframe after 7 days, and end one with none "+
		"after 14 days", func(ctx SpecContext) {
		const day = int(telem.Day / telem.Second)
		db := mustOpenDBOnFS(ctx, fs)
		w := openWriter(ctx, db, 0, idx, video)
		frames := make([]videoFrame, 30)
		for i := range frames {
			frames[i] = videoFrame{n: i * day, key: i == 0 || i == 9}
			write(ctx, w, size, frames[i])
			commit(ctx, w)
		}
		Expect(w.Close(ctx)).To(Succeed())
		files := videoFiles(fs, video)
		Expect(slices.Concat(files...)).To(Equal(frames))
		Expect(startsOf(files)).To(Equal([]int{0, 9 * day, 24 * day}))
	})

	It("Should store the frames on both sides of a split before a takeover", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(limit))
		w := openWriter(ctx, db, 0, idx, video)
		frames := recording(0, 15, 10)
		write(ctx, w, size, frames[:9]...)
		commit(ctx, w)
		write(ctx, w, size, frames[9:]...)
		clock := GenerateChannelKey()
		to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock, video},
			Types: map[cesium.ChannelKey]telem.DataType{
				clock: telem.TimestampT, video: telem.VideoT,
			},
			Clock:      clock,
			Start:      stamp(len(frames)),
			Inheriting: true,
		}))
		Expect(db.Takeover(ctx, w, to, video)).To(Succeed())
		Expect(stored(ctx, db, video)).To(Equal(frames))
		Expect(startsOf(expectFiles(video, frames))).To(Equal([]int{0, 10}))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(to.Close(ctx)).To(Succeed())
	})

	It("Should go on in a file past its limit after a reopen, up to the next keyframe",
		func(ctx SpecContext) {
			frames := recording(0, 40, 15)
			for _, part := range [][]videoFrame{frames[:12], frames[12:]} {
				db, closeDB := open(ctx, fs, limit)
				w := openWriter(ctx, db, part[0].n, idx, video)
				for _, f := range part {
					write(ctx, w, size, f)
					commit(ctx, w)
				}
				Expect(w.Close(ctx)).To(Succeed())
				closeDB()
			}
			Expect(expectFiles(video, frames)).To(HaveLen(3))
		})

	It("Should keep the frames from a split that a commit skips for the next commit",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(limit))
			w := openWriter(ctx, db, 0, idx, video)
			frames := recording(0, 30, 10)
			write(ctx, w, size, frames[:9]...)
			commit(ctx, w)
			write(ctx, w, size, frames[9:15]...)
			skip := func(k cesium.ChannelKey) bool { return k == video }
			_, skipped := MustSucceed2(w.Commit(ctx, skip))
			Expect(skipped).To(BeTrue())
			Expect(stored(ctx, db, video)).To(Equal(frames[:9]))
			write(ctx, w, size, frames[15:]...)
			commit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(expectFiles(video, frames)).To(HaveLen(2))
			Expect(stored(ctx, db, video)).To(Equal(frames))
		})

	It("Should keep the frames of a split that a commit skips when a delete takes the "+
		"file to twice the limit", func(ctx SpecContext) {
		// A file ends at 8,192 pointers with no keyframe since 4,096 of them, and a
		// delete inside a pointer makes two of it.
		const pointers = 8191
		frames := recording(0, pointers+4, pointers+3)
		// A delete ends only at a keyframe.
		frames[2].key = true
		old := frames[:pointers+2]
		// Each old domain of the clock starts a pointer in the one commit of the video.
		clock := oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: "time", DataType: telem.TimestampT, Key: idx, Index: idx,
				IsIndex: true, Version: 3,
			},
			Counter: 1,
			Pointers: []oldlayout.Pointer{
				{Start: stamp(0), End: stamp(2) + 1, File: 1, Size: 24},
			},
			Files: map[uint16][]byte{1: stampsOf(old).Data},
		}
		for _, f := range old[3:] {
			start := stamp(f.n)
			clock.Pointers = append(clock.Pointers, oldlayout.Pointer{
				Start: start, End: start + 1, File: 1, Offset: uint32(f.n * 8), Size: 8,
			})
		}
		Expect(oldlayout.Write(fs, clock)).To(Succeed())
		db := mustOpenDBOnFS(ctx, fs)
		first := openWriter(ctx, db, 0, video)
		MustSucceed2(first.Write(ctx, telem.UnaryFrame(video, telem.Series{
			DataType: telem.VideoT, Data: encodeVideo(0, old...),
		}), nil))
		commit(ctx, first)
		Expect(first.Close(ctx)).To(Succeed())
		w := openWriter(ctx, db, pointers+2, idx, video)
		write(ctx, w, 0, frames[pointers+2:]...)
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{video},
			nil,
			stamp(1).Range(stamp(2)),
		)).To(Succeed())
		skip := func(k cesium.ChannelKey) bool { return k == video }
		MustSucceed2(w.Commit(ctx, skip))
		commit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(stored(ctx, db, video)).To(Equal(slices.Delete(frames, 1, 2)))
		Expect(startsOf(videoFiles(fs, video))).To(Equal([]int{0, pointers + 2}))
	})

	It("Should let no other writer take the time of the frames after a split before "+
		"their commit", func(ctx SpecContext) {
		var refused error
		onCreate := func(string) {}
		db := mustOpenDBOnFS(
			ctx,
			createFS{FS: fs, onCreate: func(name string) { onCreate(name) }},
			cesium.WithFileSizeCap(limit),
		)
		// The clock holds two stretches, and the second commit of w ends in the second.
		first, second := recording(0, 20, 10), recording(30, 10, 10)
		clock := openWriter(ctx, db, 0, idx)
		for _, part := range [][]videoFrame{first, second} {
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(idx, stampsOf(part)), nil))
			MustSucceed(clock.EndDomain(ctx, nil))
		}
		Expect(clock.Close(ctx)).To(Succeed())
		w := openWriter(ctx, db, 0, video, other)
		writeBoth := func(frames ...videoFrame) {
			GinkgoHelper()
			s := telem.Series{
				DataType: telem.VideoT,
				Data:     encodeVideo(size, frames...),
			}
			small := telem.Series{
				DataType: telem.VideoT,
				Data:     encodeVideo(0, frames...),
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{video, other}, []telem.Series{s, small},
			), nil))
		}
		writeBoth(first[:9]...)
		commit(ctx, w)
		writeBoth(append(first[9:], second...)...)
		onCreate = func(name string) {
			if !strings.HasSuffix(name, ".seg") {
				return
			}
			onCreate = func(string) {}
			_, refused = db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{video},
				Types: map[cesium.ChannelKey]telem.DataType{
					idx: telem.TimestampT, video: telem.VideoT,
				},
				Clock:   idx,
				Start:   stamp(15),
				Bounded: true,
			})
		}
		commit(ctx, w)
		Expect(refused).To(MatchError(claim.ErrHeld))
		Expect(w.Close(ctx)).To(Succeed())
		all := append(first, second...)
		Expect(expectFiles(video, all)).To(HaveLen(2))
		Expect(stored(ctx, db, video)).To(Equal(all))
		Expect(stored(ctx, db, other)).To(Equal(all))
	})

	It("Should keep the frames before a split when the next file cannot start", func(
		ctx SpecContext,
	) {
		fail := false
		db := mustOpenDBOnFS(
			ctx,
			callFailFS{FS: fs, fails: func(method, name string) bool {
				return fail && method == "Open" && strings.HasSuffix(name, ".seg")
			}},
			cesium.WithFileSizeCap(limit),
		)
		frames := recording(0, 20, 10)
		w := openWriter(ctx, db, 0, idx, video)
		write(ctx, w, size, frames[:9]...)
		commit(ctx, w)
		write(ctx, w, size, frames[9:]...)
		fail = true
		Expect(w.Commit(ctx, nil)).Error().To(MatchError(errCall))
		fail = false
		Expect(w.Close(ctx)).To(MatchError(errCall))
		Expect(stored(ctx, db, video)).To(Equal(frames[:10]))
		w = openWriter(ctx, db, 20, idx, video)
		next := recording(20, 10, 10)
		write(ctx, w, size, next...)
		commit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(stored(ctx, db, video)).To(Equal(append(frames[:10:10], next...)))
		files := videoFiles(fs, video)
		Expect(files).To(HaveLen(2))
		Expect(files[1]).To(Equal(next))
	})

	It("Should name the last keyframe in each block of a long file", func(
		ctx SpecContext,
	) {
		frames := recording(0, 60, 11)
		for _, part := range [][]videoFrame{frames[:14], frames[14:]} {
			db, closeDB := open(ctx, fs, 300*telem.Kilobyte)
			w := openWriter(ctx, db, part[0].n, idx, video)
			for b := range slices.Chunk(part, 4) {
				write(ctx, w, 20_000, b...)
				commit(ctx, w)
			}
			Expect(w.Close(ctx)).To(Succeed())
			closeDB()
		}
		Expect(expectFiles(video, frames)).To(HaveLen(3))
	})

	It("Should name the last keyframe in each block of a file that a rewrite copies",
		func(ctx SpecContext) {
			watch, taken := watchHeads()
			clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
			db := mustOpenDBOnFS(
				ctx,
				fs,
				watch,
				cesium.WithClock(clock),
				cesium.WithFileSizeCap(300*telem.Kilobyte),
				cesium.WithGCConfig(rewrite.GCConfig{Threshold: 0.1, Rate: unpaced}),
			)
			awaitSwitchArmed(clock)
			w := openWriter(ctx, db, 0, idx, video)
			frames := recording(0, 60, 11)
			for b := range slices.Chunk(frames, 4) {
				write(ctx, w, 20_000, b...)
				commit(ctx, w)
			}
			Expect(w.Close(ctx)).To(Succeed())
			before := expectFiles(video, frames)
			Expect(len(before[0])).To(BeNumerically(">", 20))
			old := segments(fs, video)
			switchHead(clock, taken.logs)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{video},
				nil,
				stamp(3).Range(stamp(13)),
			)).To(Succeed())
			// The delete ends at the keyframe of the first frame that it leaves.
			left := slices.Delete(slices.Clone(frames), 3, 11)
			Expect(stored(ctx, db, video)).To(Equal(left))
			copied := slices.Delete(slices.Clone(before[0]), 3, 11)
			// The old file goes once its copy is complete.
			Eventually(func() []string {
				clock.Advance(48 * time.Hour)
				return segments(fs, video)
			}).Should(SatisfyAll(
				HaveLen(len(before)),
				Not(ContainElement(old[0])),
			))
			Expect(videoFiles(fs, video)).To(ContainElement(copied))
			Expect(stored(ctx, db, video)).To(Equal(left))
		})

	It("Should keep every frame over random writes, commits, skips, and reopens", func(
		ctx SpecContext,
	) {
		for runKey := range uint64(Sweep(12, 200)) {
			r := rand.New(rand.NewPCG(runKey, 4))
			fs = xfs.NewMem()
			maxSize := telem.Size(400 + r.IntN(4000))
			chance, bodies := 1+r.IntN(15), 1+r.IntN(400)
			db, closeDB := open(ctx, fs, maxSize)
			w := openWriter(ctx, db, 0, idx, video)
			var (
				frames, committed []videoFrame
				next              int
				dropped           bool
			)
			for range 80 {
				switch op := r.IntN(12); {
				case op < 7:
					batch := make([]videoFrame, 1+r.IntN(9))
					for i := range batch {
						batch[i] = videoFrame{
							n:   next,
							key: next == 0 || r.IntN(chance) == 0,
						}
						next++
					}
					write(ctx, w, r.IntN(bodies), batch...)
					frames = append(frames, batch...)
				case op < 10:
					commit(ctx, w)
					committed = slices.Clone(frames)
				case op == 10:
					MustSucceed2(w.Commit(ctx, func(k cesium.ChannelKey) bool {
						return k == video
					}))
				default:
					// A close drops the frames that no commit stored.
					if r.IntN(2) == 0 {
						commit(ctx, w)
						committed = slices.Clone(frames)
					}
					dropped = dropped || len(committed) < len(frames)
					frames = slices.Clone(committed)
					Expect(w.Close(ctx)).To(Succeed())
					if r.IntN(2) == 0 {
						closeDB()
						db, closeDB = open(ctx, fs, maxSize)
					}
					w = openWriter(ctx, db, next, idx, video)
				}
				Expect(stored(ctx, db, video)).
					To(Equal(committed), "run key %d", runKey)
			}
			commit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(stored(ctx, db, video)).To(Equal(frames), "run key %d", runKey)
			closeDB()
			if !dropped {
				Expect(slices.Concat(videoFiles(fs, video)...)).To(Equal(frames))
			}
		}
	})

	It("Should keep the synced frames, and whole commits past them, at a crash after "+
		"each change of the disk", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		type image struct {
			fs     xfs.FS
			synced int
		}
		var (
			images []image
			synced int
		)
		var mu sync.Mutex
		on := fstestutil.Intercept(disk)
		on.After(fstestutil.Changes, func() {
			mu.Lock()
			defer mu.Unlock()
			for _, cfg := range []fault.CrashConfig{
				{},
				{DataSurvivalRate: 1, EntrySurvivalRate: 1},
			} {
				images = append(images, image{
					fs: MustSucceed(disk.Crash(cfg)), synced: synced,
				})
			}
		})
		db, closeDB := open(ctx, on, limit)
		w := openWriter(ctx, db, 0, idx, video)
		frames := recording(0, 36, 10)
		const perCommit = 6
		for b := range slices.Chunk(frames, perCommit) {
			write(ctx, w, size, b...)
			commit(ctx, w)
			Expect(w.Sync(ctx)).To(Succeed())
			mu.Lock()
			synced = b[len(b)-1].n + 1
			mu.Unlock()
		}
		Expect(w.Close(ctx)).To(Succeed())
		closeDB()
		Expect(len(images)).To(BeNumerically(">", 40))
		for i, im := range images {
			db, closeDB := open(ctx, im.fs, limit)
			got := stored(ctx, db, video)
			Expect(len(got)).To(BeNumerically(">=", im.synced), "image %d", i)
			Expect(len(got)%perCommit).To(BeZero(), "image %d", i)
			Expect(got).To(HaveExactElements(frames[:len(got)]), "image %d", i)
			w := openWriter(ctx, db, len(frames), idx, video)
			next := videoFrame{n: len(frames), key: true}
			write(ctx, w, size, next)
			commit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(stored(ctx, db, video)).To(Equal(append(got, next)), "image %d", i)
			closeDB()
		}
	})

	Describe("Deletes", func() {
		// remove deletes the time from frame first to frame end from keys.
		remove := func(
			ctx context.Context,
			db *cesium.DB,
			first, end int,
			keys ...cesium.ChannelKey,
		) error {
			return db.DeleteTimeRange(ctx, keys, nil, stamp(first).Range(stamp(end)))
		}
		// record writes frames in commits of batch frames each.
		record := func(
			ctx context.Context,
			db *cesium.DB,
			batch int,
			frames []videoFrame,
		) {
			GinkgoHelper()
			w := openWriter(ctx, db, frames[0].n, idx, video)
			for b := range slices.Chunk(frames, batch) {
				write(ctx, w, size, b...)
				commit(ctx, w)
			}
			Expect(w.Close(ctx)).To(Succeed())
		}
		// filesOf returns the number of segment files of key.
		filesOf := func(key cesium.ChannelKey) (n int) {
			GinkgoHelper()
			for _, e := range MustSucceed(fs.List(strconv.FormatUint(uint64(key), 10))) {
				if strings.HasSuffix(e.Name(), ".seg") {
					n++
				}
			}
			return n
		}
		// without returns frames with those from first to before end left out.
		without := func(frames []videoFrame, first, end int) (left []videoFrame) {
			for _, f := range frames {
				if f.n < first || f.n >= end {
					left = append(left, f)
				}
			}
			return left
		}

		DescribeTable("Should keep the frames that the first frame after it needs",
			func(ctx SpecContext, first, end, until int) {
				db := mustOpenDBOnFS(ctx, fs)
				frames := recording(0, 60, 10)
				record(ctx, db, 7, frames)
				Expect(remove(ctx, db, first, end, video)).To(Succeed())
				Expect(stored(ctx, db, video)).To(Equal(without(frames, first, until)))
			},
			Entry("when it ends inside a group", 3, 25, 20),
			Entry("when it ends at the last frame of a group", 3, 29, 20),
			Entry("when it ends at a keyframe", 3, 20, 20),
			Entry("when it ends after a keyframe", 3, 21, 20),
			Entry("when it starts at a keyframe", 20, 47, 40),
			Entry("when it lies inside one group", 12, 18, 12),
			Entry("when it starts at the keyframe that it must keep", 20, 25, 20),
			Entry("when it ends inside the first group", 0, 5, 0),
			Entry("when no frame comes after it", 33, 60, 60),
			Entry("when it ends after the last frame", 33, 90, 60),
			Entry("when it takes every frame", 0, 60, 60),
		)

		It("Should keep them over the ends of domains", func(ctx SpecContext) {
			// Each end of a domain starts a pointer, so a group spans two or three.
			frames := recording(0, 40, 15)
			for end := 6; end < 40; end++ {
				fs = xfs.NewMem()
				db, closeDB := open(ctx, fs, telem.Megabyte)
				w := openWriter(ctx, db, 0, idx, video)
				for b := range slices.Chunk(frames, 7) {
					write(ctx, w, size, b...)
					MustSucceed(w.EndDomain(ctx, nil))
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(filesOf(video)).To(Equal(1))
				Expect(remove(ctx, db, 5, end, video)).To(Succeed())
				Expect(stored(ctx, db, video)).
					To(Equal(without(frames, 5, end/15*15)), "end %d", end)
				closeDB()
			}
		})

		It("Should keep them over new segments of the clock", func(ctx SpecContext) {
			// A segment holds seven days. The clock starts a new one inside a group,
			// and the video waits for the next keyframe.
			step = telem.DayTS
			frames := recording(0, 40, 15)
			for end := 6; end < 40; end++ {
				fs = xfs.NewMem()
				db, closeDB := open(ctx, fs, telem.Megabyte)
				record(ctx, db, 1, frames)
				Expect(filesOf(idx)).To(BeNumerically(">=", 5))
				Expect(filesOf(video)).To(Equal(3))
				Expect(remove(ctx, db, 5, end, video)).To(Succeed())
				Expect(stored(ctx, db, video)).
					To(Equal(without(frames, 5, end/15*15)), "end %d", end)
				closeDB()
			}
		})

		// goOn stores the first n frames of a recording, and returns the recording and
		// an open writer that committed the rest, with no sync.
		goOn := func(
			ctx context.Context,
			db *cesium.DB,
			n int,
			endDomain bool,
		) ([]videoFrame, *cesium.Writer) {
			GinkgoHelper()
			frames := recording(0, 40, 10)
			w := openWriter(ctx, db, 0, idx, video)
			write(ctx, w, size, frames[:n]...)
			commit(ctx, w)
			if endDomain {
				MustSucceed(w.EndDomain(ctx, nil))
			}
			Expect(w.Close(ctx)).To(Succeed())
			w = openWriter(ctx, db, n, idx, video)
			write(ctx, w, size, frames[n:]...)
			commit(ctx, w)
			return frames, w
		}

		DescribeTable("Should keep the keyframe that the first frame after each time "+
			"range needs",
			func(ctx SpecContext, times func() []telem.TimeRange, cut ...int) {
				db := mustOpenDBOnFS(ctx, fs)
				frames := recording(0, 60, 10)
				record(ctx, db, 60, frames)
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{video}, nil, times()...,
				)).To(Succeed())
				for bounds := range slices.Chunk(cut, 2) {
					frames = without(frames, bounds[0], bounds[1])
				}
				Expect(stored(ctx, db, video)).To(Equal(frames))
			},
			Entry("with frames between them", func() []telem.TimeRange {
				return []telem.TimeRange{
					stamp(3).Range(stamp(15)),
					stamp(23).Range(stamp(37)),
				}
			}, 3, 10, 23, 30),
			Entry("with one of them in a group", func() []telem.TimeRange {
				return []telem.TimeRange{
					stamp(3).Range(stamp(10)),
					stamp(22).Range(stamp(27)),
				}
			}, 3, 10),
			Entry("with no frame between them", func() []telem.TimeRange {
				return []telem.TimeRange{
					stamp(3).Range(stamp(14) + 1),
					(stamp(15) - 1).Range(stamp(23)),
				}
			}, 3, 20),
			Entry("with no frame between them and the keyframe in the older one",
				func() []telem.TimeRange {
					return []telem.TimeRange{
						stamp(3).Range(stamp(14) + 1),
						(stamp(15) - 1).Range(stamp(17)),
					}
				}, 3, 10),
		)

		DescribeTable("Should keep them for a frame that an open writer did not sync",
			func(ctx SpecContext, first, n, until int, endDomain bool) {
				db := mustOpenDBOnFS(ctx, fs)
				frames, w := goOn(ctx, db, n, endDomain)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{video},
					nil,
					stamp(first).Range(stamp(n-1)+1),
				)).To(Succeed())
				left := without(frames, first, until)
				Expect(stored(ctx, db, video)).To(Equal(left))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(stored(ctx, db, video)).To(Equal(left))
			},
			Entry("in the domain of the group", 3, 25, 20, false),
			Entry("in a new domain", 3, 25, 20, true),
			Entry("that is a keyframe in the same domain", 3, 20, 20, false),
			Entry("that is a keyframe in a new domain", 3, 20, 20, true),
			Entry("with a keyframe in the last frame before it", 3, 21, 20, false),
			// The time range starts at the stamp 0.
			Entry("in the domain of a delete from 0 on", -1, 25, 20, false),
			Entry("in a new domain after a delete from 0 on", -1, 25, 20, true),
		)

		Describe("Of most of an open file", func() {
			// Frames of big bytes fill enough blocks for a rewrite to free some.
			const big = 10_000
			var (
				db     *cesium.DB
				frames []videoFrame
			)
			BeforeEach(func(ctx SpecContext) {
				db, frames = mustOpenDBOnFS(ctx, fs), recording(0, 65, 10)
			})
			// free deletes the frames before 20, and syncs w when the delete asks for
			// it.
			free := func(ctx context.Context, w *cesium.Writer) {
				GinkgoHelper()
				Expect(w.Sync(ctx)).To(Succeed())
				Eventually(w.SyncDue()).ShouldNot(Receive())
				Expect(remove(ctx, db, 0, 20, idx, video)).To(Succeed())
				Eventually(w.SyncDue()).Should(Receive())
				Expect(w.Sync(ctx)).To(Succeed())
			}
			// sizes returns the bytes of each segment file of video, in rising order.
			sizes := func() []int64 {
				GinkgoHelper()
				var out []int64
				dir := strconv.FormatUint(uint64(video), 10)
				for _, e := range MustSucceed(fs.List(dir)) {
					if strings.HasSuffix(e.Name(), ".seg") {
						out = append(out, e.Size())
					}
				}
				slices.Sort(out)
				return out
			}
			// expectShrunk expects the files of video to lose the bytes of the deleted
			// frames, to hold left, and to start at the frames starts.
			expectShrunk := func(
				ctx context.Context,
				left []videoFrame,
				starts ...int,
			) {
				GinkgoHelper()
				Eventually(func() int64 { return lo.Sum(sizes()) }).
					Should(BeNumerically("<", (len(left)+15)*big))
				files := videoFiles(fs, video)
				slices.SortFunc(files, func(a, b []videoFrame) int {
					return a[0].n - b[0].n
				})
				Expect(startsOf(files)).To(Equal(starts))
				Expect(slices.Concat(files...)).To(Equal(left))
				Expect(stored(ctx, db, video)).To(Equal(left))
			}

			It("Should end the file at the next keyframe of its writer", func(
				ctx SpecContext,
			) {
				w := openWriter(ctx, db, 0, idx, video)
				write(ctx, w, big, frames[:45]...)
				commit(ctx, w)
				free(ctx, w)
				write(ctx, w, big, frames[45:49]...)
				commit(ctx, w)
				Expect(sizes()).To(HaveExactElements(BeNumerically(">", 49*big)))
				write(ctx, w, big, frames[49:]...)
				commit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				expectShrunk(ctx, frames[20:], 20, 50)
			})

			DescribeTable("Should end the file at the end of the domain",
				func(ctx SpecContext, deleteFirst bool) {
					w := openWriter(ctx, db, 0, idx, video)
					write(ctx, w, big, frames[:45]...)
					commit(ctx, w)
					if deleteFirst {
						free(ctx, w)
						Expect(
							sizes(),
						).To(HaveExactElements(BeNumerically(">", 45*big)))
					}
					MustSucceed(w.EndDomain(ctx, nil))
					if deleteFirst {
						Eventually(w.SyncDue()).Should(Receive())
						Expect(w.Sync(ctx)).To(Succeed())
					} else {
						free(ctx, w)
					}
					expectShrunk(ctx, frames[20:45], 20)
					write(ctx, w, big, frames[50:]...)
					commit(ctx, w)
					Expect(w.Close(ctx)).To(Succeed())
					expectShrunk(ctx, slices.Concat(frames[20:45], frames[50:]), 20, 50)
				},
				Entry("that comes after the delete", true),
				Entry("that comes before the delete", false),
			)

			DescribeTable("Should end the file when its writer closes in a group",
				func(ctx SpecContext, deleteFirst bool) {
					w := openWriter(ctx, db, 0, idx, video)
					write(ctx, w, big, frames[:45]...)
					commit(ctx, w)
					if deleteFirst {
						free(ctx, w)
					}
					Expect(w.Close(ctx)).To(Succeed())
					if !deleteFirst {
						Expect(remove(ctx, db, 0, 20, idx, video)).To(Succeed())
					}
					expectShrunk(ctx, frames[20:45], 20)
				},
				Entry("after the delete", true),
				Entry("before the delete", false),
			)

			DescribeTable("Should not end a file of stored stamps in a group",
				func(ctx SpecContext, endDomain bool) {
					clock := openWriter(ctx, db, 0, idx)
					MustSucceed2(clock.Write(
						ctx, telem.UnaryFrame(idx, stampsOf(frames)), nil,
					))
					commit(ctx, clock)
					Expect(clock.Sync(ctx)).To(Succeed())
					w := openWriter(ctx, db, 0, video)
					add := func(more []videoFrame) {
						GinkgoHelper()
						MustSucceed2(w.Write(ctx, telem.UnaryFrame(video, telem.Series{
							DataType: telem.VideoT, Data: encodeVideo(big, more...),
						}), nil))
						commit(ctx, w)
					}
					add(frames[:45])
					if endDomain {
						MustSucceed(w.EndDomain(ctx, nil))
					}
					Expect(w.Sync(ctx)).To(Succeed())
					Eventually(w.SyncDue()).ShouldNot(Receive())
					Expect(remove(ctx, db, 0, 20, video)).To(Succeed())
					Eventually(w.SyncDue()).Should(Receive())
					Expect(w.Sync(ctx)).To(Succeed())
					add(frames[45:])
					Expect(w.Close(ctx)).To(Succeed())
					Expect(clock.Close(ctx)).To(Succeed())
					expectShrunk(ctx, frames[20:], 20, 50)
				},
				Entry("while its writer goes on", false),
				Entry("after its writer ends the domain", true),
			)
		})

		It("Should end with its range when no keyframe leads to the next frame", func(
			ctx SpecContext,
		) {
			db := mustOpenDBOnFS(ctx, fs)
			// The backfill starts inside a group, in a file of its own.
			late, early := recording(20, 10, 10), recording(3, 7, 10)
			record(ctx, db, 10, late)
			record(ctx, db, 10, early)
			Expect(remove(ctx, db, 3, 6, video)).To(Succeed())
			Expect(stored(ctx, db, video)).To(Equal(slices.Concat(early[3:], late)))
		})

		It("Should leave each frame with its keyframe over random deletes", func(
			ctx SpecContext,
		) {
			for runKey := range uint64(Sweep(12, 200)) {
				r := rand.New(rand.NewPCG(runKey, 5))
				fs = xfs.NewMem()
				// A file holds at least two groups, so each file starts at a keyframe.
				gop, body := 1+r.IntN(30), r.IntN(200)
				maxSize := telem.Size(2*gop*(14+body) + r.IntN(4000))
				db, closeDB := open(ctx, fs, maxSize)
				frames := recording(0, 150, gop)
				w := openWriter(ctx, db, 0, idx, video)
				for b := range slices.Chunk(frames, 1+r.IntN(12)) {
					write(ctx, w, body, b...)
					commit(ctx, w)
					if r.IntN(4) == 0 {
						MustSucceed(w.EndDomain(ctx, nil))
					}
				}
				Expect(w.Close(ctx)).To(Succeed())
				for range 12 {
					first := r.IntN(150)
					end := first + 1 + r.IntN(60)
					until := end
					i := slices.IndexFunc(frames, func(f videoFrame) bool {
						return f.n >= end
					})
					if i >= 0 {
						until = min(end, frames[i].n/gop*gop)
					}
					frames = without(frames, first, until)
					Expect(remove(ctx, db, first, end, video)).To(Succeed())
					Expect(stored(ctx, db, video)).To(
						Equal(frames), "run key %d, from %d to %d", runKey, first, end,
					)
					if r.IntN(4) == 0 {
						closeDB()
						db, closeDB = open(ctx, fs, maxSize)
					}
				}
				closeDB()
			}
		})

		Describe("With other channels on the clock", func() {
			var (
				db     *cesium.DB
				sensor cesium.ChannelKey
				frames []videoFrame
			)
			// writeAll writes frames to the clock, to video, and to other, whose groups
			// have 4 frames, and the number of each to sensor.
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, fs)
				sensor = GenerateChannelKey()
				frames = recording(0, 60, 10)
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, video, other, sensor},
					Types: map[cesium.ChannelKey]telem.DataType{
						idx: telem.TimestampT, video: telem.VideoT,
						other: telem.VideoT, sensor: telem.Int64T,
					},
					Clock: idx, Start: stamp(0),
				}))
				values := make([]int64, len(frames))
				for i := range values {
					values[i] = int64(i)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, video, other, sensor},
					[]telem.Series{
						stampsOf(frames),
						{DataType: telem.VideoT, Data: encodeVideo(size, frames...)},
						{
							DataType: telem.VideoT,
							Data:     encodeVideo(size, recording(0, 60, 4)...),
						},
						telem.NewSeries(values),
					},
				), nil))
				commit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
			})
			// values returns the numbers that key holds, a channel of 64-bit samples.
			values := func(ctx context.Context, key cesium.ChannelKey) []int64 {
				GinkgoHelper()
				var out []int64
				for _, s := range MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, key),
				).Get(key).Series {
					if key == idx {
						for _, ts := range s.Unmarshal[telem.TimeStamp]() {
							out = append(out, int64(ts/telem.SecondTS)-1)
						}
						continue
					}
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			// numbers returns the numbers below 60 with those from first to before end
			// left out.
			numbers := func(first, end int) []int64 {
				frames := without(recording(0, 60, 10), first, end)
				return lo.Map(frames, func(f videoFrame, _ int) int64 {
					return int64(f.n)
				})
			}

			It("Should end the delete of each channel at its own keyframe", func(
				ctx SpecContext,
			) {
				var changes []cesium.HistoryChange
				DeferCleanup(db.OnHistoryChange(
					func(_ context.Context, c cesium.HistoryChange) {
						changes = append(changes, c)
					},
				))
				Expect(remove(ctx, db, 3, 27, video, other, sensor)).To(Succeed())
				Expect(stored(ctx, db, video)).To(Equal(without(frames, 3, 20)))
				Expect(stored(ctx, db, other)).
					To(Equal(without(recording(0, 60, 4), 3, 24)))
				Expect(values(ctx, sensor)).To(Equal(numbers(3, 27)))
				Expect(changes).To(ConsistOf(
					cesium.HistoryChange{
						Key: video, TimeRange: stamp(3).Range(stamp(20)),
						Kind: cesium.HistoryDeleted,
					},
					cesium.HistoryChange{
						Key: other, TimeRange: stamp(3).Range(stamp(24)),
						Kind: cesium.HistoryDeleted,
					},
					cesium.HistoryChange{
						Key: sensor, TimeRange: stamp(3).Range(stamp(27)),
						Kind: cesium.HistoryDeleted,
					},
				))
			})

			It("Should report no change of a channel that it takes nothing from", func(
				ctx SpecContext,
			) {
				var changes []cesium.HistoryChange
				DeferCleanup(db.OnHistoryChange(
					func(_ context.Context, c cesium.HistoryChange) {
						changes = append(changes, c)
					},
				))
				Expect(remove(ctx, db, 22, 27, video, sensor)).To(Succeed())
				Expect(stored(ctx, db, video)).To(Equal(frames))
				Expect(values(ctx, sensor)).To(Equal(numbers(22, 27)))
				Expect(changes).To(ConsistOf(cesium.HistoryChange{
					Key: sensor, TimeRange: stamp(22).Range(stamp(27)),
					Kind: cesium.HistoryDeleted,
				}))
			})

			It("Should keep the stamps of the frames that it keeps", func(
				ctx SpecContext,
			) {
				Expect(remove(ctx, db, 3, 27, idx, video, other, sensor)).To(Succeed())
				Expect(values(ctx, idx)).To(Equal(numbers(3, 20)))
				Expect(stored(ctx, db, video)).To(Equal(without(frames, 3, 20)))
				Expect(stored(ctx, db, other)).
					To(Equal(without(recording(0, 60, 4), 3, 24)))
			})

			It("Should keep the stamps of a channel that it takes nothing from", func(
				ctx SpecContext,
			) {
				Expect(remove(ctx, db, 22, 27, idx, video, other, sensor)).To(Succeed())
				Expect(values(ctx, idx)).To(Equal(numbers(22, 22)))
				Expect(stored(ctx, db, video)).To(Equal(frames))
				Expect(stored(ctx, db, other)).
					To(Equal(without(recording(0, 60, 4), 22, 24)))
				Expect(values(ctx, sensor)).To(Equal(numbers(22, 27)))
			})

			It("Should keep those stamps on a clock with no channel", func(
				ctx SpecContext,
			) {
				db.SetRecordedClocks([]cesium.ChannelKey{video, other, sensor})
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{video, other, sensor},
					[]cesium.ChannelKey{idx},
					stamp(3).Range(stamp(27)),
				)).To(Succeed())
				Expect(values(ctx, idx)).To(Equal(numbers(3, 20)))
				Expect(stored(ctx, db, video)).To(Equal(without(frames, 3, 20)))
			})

			It("Should keep the group of the newest frame of an open writer", func(
				ctx SpecContext,
			) {
				w := openWriter(ctx, db, 60, idx, video)
				Expect(remove(ctx, db, 3, 90, sensor, video)).To(Succeed())
				Expect(values(ctx, sensor)).To(Equal(numbers(3, 60)))
				Expect(stored(ctx, db, video)).To(Equal(without(frames, 3, 50)))
				Expect(w.Close(ctx)).To(Succeed())
			})
		})
	})
})
