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
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The keys and the sample count of the old root that writePassRoot writes.
const (
	passIdx cesium.ChannelKey = 1
	passI32 cesium.ChannelKey = 2
	passStr cesium.ChannelKey = 3
	passN                     = 40
)

// passKeys are the keys of the old root that writePassRoot writes.
var passKeys = []cesium.ChannelKey{passIdx, passI32, passStr}

// unpaced is a Rate at which no background work waits for the clock.
const unpaced telem.Size = 1 << 60

// The logs of the check pass that the specs wait on.
const (
	roundDone   = "finished a round of the check pass"
	staleCheck  = "dropped the check of a segment that changed during its pass"
	failedRead  = "segment failed its block reads and stays unchecked"
	riseCut     = "cut the samples of a converted segment whose stamps do not rise"
	heldCut     = "a claim holds a cut of the check pass"
	failedCheck = "check of a segment failed"
)

// passSamples are the samples of each key of the old root that writePassRoot writes.
type passSamples struct {
	stamps []telem.TimeStamp
	ints   []int32
	strs   []string
}

// writePassRoot writes the one-writer root of core/v0.62.0 to disk: passN samples of
// an index, an int32 key, and a string key timed by it, in files of 48 bytes, so that
// each key rolls over at its own commits. Sample i has the stamp i + 1 seconds, the
// int32 i + 1, and a string of i % 7 + 1 bytes. The channels are durable, but the old
// layout never syncs its data, so a crash can lose any sample before disk.Writeback.
func writePassRoot(disk *fault.FS) passSamples {
	GinkgoHelper()
	root := oldRootOf("one-writer")
	created := make([]oldlayout.Key, len(root))
	for i, k := range root {
		created[i] = oldlayout.Key{Channel: k.Channel}
	}
	Expect(oldlayout.Write(disk, created...)).To(Succeed())
	disk.Writeback()
	Expect(oldlayout.Write(disk, root...)).To(Succeed())
	o := passSamples{
		stamps: make([]telem.TimeStamp, passN),
		ints:   make([]int32, passN),
		strs:   make([]string, passN),
	}
	for i := range passN {
		o.stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		o.ints[i] = int32(i + 1)
		o.strs[i] = strings.Repeat("x", i%7+1)
	}
	return o
}

// without returns the bytes of each key of o but those of the samples at indexes.
func (o passSamples) without(indexes ...int) map[cesium.ChannelKey][]byte {
	var kept passSamples
	for i := range o.stamps {
		if !slices.Contains(indexes, i) {
			kept.stamps = append(kept.stamps, o.stamps[i])
			kept.ints = append(kept.ints, o.ints[i])
			kept.strs = append(kept.strs, o.strs[i])
		}
	}
	return map[cesium.ChannelKey][]byte{
		passIdx: telem.NewSeries(kept.stamps).Data,
		passI32: telem.NewSeries(kept.ints).Data,
		passStr: telem.NewSeries(kept.strs).Data,
	}
}

// indexPointer is a pointer of an old index.domain file.
type indexPointer struct {
	start        telem.TimeStamp
	file         uint16
	offset, size int64
}

// indexPointers returns the pointers of the index.domain file of key, in rising order
// of start.
func indexPointers(fs xfs.FS, key cesium.ChannelKey) []indexPointer {
	GinkgoHelper()
	b := MustSucceed(xfs.ReadFile(fs, fmt.Sprintf("%d/index.domain", key)))
	ptrs := make([]indexPointer, 0, len(b)/26)
	for i := 0; i+26 <= len(b); i += 26 {
		ptrs = append(ptrs, indexPointer{
			start:  telem.TimeStamp(binary.LittleEndian.Uint64(b[i:])),
			file:   binary.LittleEndian.Uint16(b[i+16:]),
			offset: int64(binary.LittleEndian.Uint32(b[i+18:])),
			size:   int64(binary.LittleEndian.Uint32(b[i+22:])),
		})
	}
	slices.SortFunc(
		ptrs,
		func(a, b indexPointer) int { return cmp.Compare(a.start, b.start) },
	)
	return ptrs
}

// oldFileName returns the name of the old data file of p in the directory of key.
func oldFileName(key cesium.ChannelKey, p indexPointer) string {
	return fmt.Sprintf("%d/%d.domain", key, p.file)
}

// segmentCounts returns the number of old data files that the pointers of each of keys
// name on fs. The conversion makes one version 0 segment of a file of a few pointers.
func segmentCounts(fs xfs.FS, keys ...cesium.ChannelKey) map[cesium.ChannelKey]int {
	GinkgoHelper()
	out := make(map[cesium.ChannelKey]int, len(keys))
	for _, key := range keys {
		files := make(set.Set[uint16])
		for _, p := range indexPointers(fs, key) {
			files.Add(p.file)
		}
		out[key] = len(files)
	}
	return out
}

// checkFiles returns the number of check files in the directory of each of keys on fs.
// A missing directory holds none.
func checkFiles(
	fs xfs.FS,
	keys ...cesium.ChannelKey,
) (map[cesium.ChannelKey]int, error) {
	out := make(map[cesium.ChannelKey]int, len(keys))
	for _, key := range keys {
		out[key] = 0
		infos, err := listDir(fs, channelKeyToPath(key))
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			if strings.HasSuffix(info.Name(), ".chk") {
				out[key]++
			}
		}
	}
	return out, nil
}

// counted returns the number of logs of message in logs.
func counted(logs *observer.ObservedLogs, message string) func() int {
	return func() int { return logs.FilterMessage(message).Len() }
}

// fallenRoot is an old root of an index and an int32 key that the index times. Each has
// one or two pointers.
type fallenRoot struct {
	index, data cesium.ChannelKey
	// stamps are the seconds of the samples of the index. Sample i of data is i + 1.
	stamps []int64
	// first is the number of samples of data in its first pointer.
	first int
	// from and to bound the samples in the second pointer of data. Zero stands for
	// the sample after the first pointer, and for the end of the stamps. Data has no
	// second pointer when it would hold no sample.
	from, to int
	// split, when not zero, is the first sample of the second pointer of the index.
	split int
}

// write writes r to fs on the old layout.
func (r fallenRoot) write(fs xfs.FS) {
	GinkgoHelper()
	n := len(r.stamps)
	index := [][2]int{{0, n}}
	if r.split > 0 {
		index = [][2]int{{0, r.split}, {r.split, n}}
	}
	data := [][2]int{{0, r.first}}
	if from, to := cmp.Or(r.from, r.first), cmp.Or(r.to, n); from < to {
		data = append(data, [2]int{from, to})
	}
	Expect(oldlayout.Write(
		fs,
		fallenKey(r.index, r.index, r.stamps, index...),
		fallenKey(r.data, r.index, r.stamps, data...),
	)).To(Succeed())
}

// fallenKey returns the old layout of key, whose samples index times at the seconds
// stamps: the stamps of index itself, and int32 samples of another key, where sample i
// is i + 1. Each pointer holds the samples from its first number up to its second one,
// and has the end that the stamp of its last sample gives it.
func fallenKey(
	key, index cesium.ChannelKey,
	stamps []int64,
	pointers ...[2]int,
) oldlayout.Key {
	k := oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     fmt.Sprintf("channel_%d", key),
			DataType: telem.Int32T,
			Key:      key,
			Index:    index,
			IsIndex:  key == index,
			Version:  3,
		},
		Counter: 1,
	}
	if key == index {
		k.Channel.DataType = telem.TimestampT
	}
	var samples []byte
	for i, s := range stamps {
		if key == index {
			stamp := uint64(telem.TimeStamp(s) * telem.SecondTS)
			samples = binary.LittleEndian.AppendUint64(samples, stamp)
		} else {
			samples = binary.LittleEndian.AppendUint32(samples, uint32(i+1))
		}
	}
	k.Files = map[uint16][]byte{1: samples}
	density := len(samples) / len(stamps)
	for _, p := range pointers {
		k.Pointers = append(k.Pointers, oldlayout.Pointer{
			Start:  telem.TimeStamp(stamps[p[0]]) * telem.SecondTS,
			End:    telem.TimeStamp(stamps[p[1]-1])*telem.SecondTS + 1,
			File:   1,
			Offset: uint32(p[0] * density),
			Size:   uint32((p[1] - p[0]) * density),
		})
	}
	return k
}

// fallen returns the stamp in seconds of sample i of a clock whose stamps rise in
// groups of three samples, where the middle one falls below the first: 2, 1, 3, 5, 4,
// 6, and so on. The check pass cuts each middle sample.
func fallen(i int) int64 { return int64(i/3*3) + [3]int64{2, 1, 3}[i%3] }

// With smallEntries, an entry of the log holds perEntry cuts of two keys.
const perEntry = 1365

var smallEntries = cesium.WithLogDeleteReserve(log.MinDeleteReserve)

// intsOf returns the samples of key in fr, with stamps in seconds.
func intsOf(fr cesium.Frame, key cesium.ChannelKey) []int64 {
	var out []int64
	for _, s := range fr.Get(key).Series {
		for i := range int(s.Len()) {
			if s.DataType == telem.TimestampT {
				out = append(out, int64(s.ValueAt[telem.TimeStamp](i)/telem.SecondTS))
			} else {
				out = append(out, int64(s.ValueAt[int32](i)))
			}
		}
	}
	return out
}

// secondsRead returns the samples of each of keys that a read of each second of db
// up to last returns, by second, without the empty seconds.
func secondsRead(
	ctx context.Context,
	db *cesium.DB,
	last int64,
	keys ...cesium.ChannelKey,
) (map[cesium.ChannelKey]map[int64][]int64, error) {
	got := make(map[cesium.ChannelKey]map[int64][]int64, len(keys))
	for _, key := range keys {
		got[key] = make(map[int64][]int64)
	}
	for s := range last + 1 {
		start := telem.TimeStamp(s) * telem.SecondTS
		fr, err := db.Read(ctx, start.SpanRange(telem.Second), keys...)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			if values := intsOf(fr, key); len(values) > 0 {
				got[key][s] = values
			}
		}
	}
	return got, nil
}

// expectSeconds expects that a read of each second of r returns want, the value at each
// second, or 0 where only the index has a sample, and nothing else.
func (r fallenRoot) expectSeconds(
	ctx context.Context,
	db *cesium.DB,
	want map[int64]int32,
) {
	GinkgoHelper()
	stamps, values := make(map[int64][]int64), make(map[int64][]int64)
	for s, value := range want {
		stamps[s] = []int64{s}
		if value != 0 {
			values[s] = []int64{int64(value)}
		}
	}
	Expect(secondsRead(ctx, db, slices.Max(r.stamps), r.index, r.data)).
		To(Equal(map[cesium.ChannelKey]map[int64][]int64{
			r.index: stamps, r.data: values,
		}))
}

// writerOn opens a writer of keys, int32 but for the clock itself, on clock.
func writerOn(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
	start telem.TimeStamp,
	bounded bool,
	keys ...cesium.ChannelKey,
) (*cesium.Writer, error) {
	types := make(map[cesium.ChannelKey]telem.DataType, len(keys)+1)
	for _, key := range keys {
		types[key] = telem.Int32T
	}
	types[clock] = telem.TimestampT
	return db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys, Types: types, Clock: clock, Start: start, Bounded: bounded,
	})
}

// markerOf returns the bytes of a Tombstone record that hold its time range.
func markerOf(start, end telem.TimeStamp) []byte {
	b := binary.LittleEndian.AppendUint64(nil, uint64(start))
	return binary.LittleEndian.AppendUint64(b, uint64(end))
}

// setStamps writes stamps, in seconds, at their samples of the index of the old root of
// writePassRoot on fs. The index holds 10 samples in each pointer.
func setStamps(fs xfs.FS, stamps map[int]int64) {
	GinkgoHelper()
	ptrs := indexPointers(fs, passIdx)
	for i, stamp := range stamps {
		p := ptrs[i/10]
		Expect(p.size).To(Equal(int64(10 * 8)))
		f := MustSucceed(fs.Open(oldFileName(passIdx, p), os.O_RDWR))
		b := binary.LittleEndian.AppendUint64(
			nil,
			uint64(telem.TimeStamp(stamp)*telem.SecondTS),
		)
		MustSucceed(f.WriteAt(b, p.offset+8*int64(i%10)))
		Expect(f.Close()).To(Succeed())
	}
}

// loseStamps makes zeros of the stamps of samples in the old root of writePassRoot.
func loseStamps(fs xfs.FS, samples ...int) {
	GinkgoHelper()
	stamps := make(map[int]int64, len(samples))
	for _, i := range samples {
		stamps[i] = 0
	}
	setStamps(fs, stamps)
}

// pass is a DB whose check pass a spec follows by its logs.
type pass struct {
	*cesium.DB
	logs  *observer.ObservedLogs
	close func()
}

// openPass opens fs on the pointer log as openConverted does, calls opened, if any,
// once the open, and with it the conversion, is done, and then runs the DB until close
// or the end of the spec. The background work has no pace, unless opts give it one.
func openPass(
	ctx context.Context,
	fs xfs.FS,
	opened func(),
	opts ...cesium.Option,
) pass {
	GinkgoHelper()
	ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
	db := openDBOnFS(ctx, fs, append([]cesium.Option{
		cesium.WithGCConfig(rewrite.GCConfig{Rate: unpaced}),
		cesium.WithInstrumentation(ins),
	}, opts...)...)
	stop := func() {}
	closeOnce := sync.OnceValue(func() error {
		stop()
		return db.Close(ctx)
	})
	p := pass{DB: db, logs: logs, close: func() {
		GinkgoHelper()
		Expect(closeOnce()).To(Succeed())
	}}
	// The cleanups of the rules that opened adds come first, so none holds the close.
	DeferCleanup(p.close)
	if opened != nil {
		opened()
	}
	stop = StartRun(db.Run)
	return p
}

// rounds waits for the end of round n of the pass, and expects that no check failed.
func (p pass) rounds(n int) {
	GinkgoHelper()
	Eventually(counted(p.logs, roundDone)).Should(Equal(n))
	Expect(p.logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
}

// cuts returns the fields of each warning of a cut.
func (p pass) cuts() []map[string]any {
	logs := p.logs.FilterMessage(riseCut).AllUntimed()
	out := make([]map[string]any, len(logs))
	for i, l := range logs {
		out[i] = l.ContextMap()
	}
	return out
}

// expectQuiet expects that p warned of nothing and sent no error to errs.
func (p pass) expectQuiet(errs *errorLog) {
	GinkgoHelper()
	Expect(p.logs.FilterLevelExact(zapcore.WarnLevel).AllUntimed()).To(BeEmpty())
	Expect(p.logs.FilterLevelExact(zapcore.ErrorLevel).AllUntimed()).To(BeEmpty())
	Expect(errs.sent()).To(BeEmpty())
}

// tryInterval is the time from a round of a heldPass to the next one.
const tryInterval = time.Minute

// heldPass is a pass on a clock of its own that waits at one of its file calls until
// release.
type heldPass struct {
	pass
	fake    *timetestutil.Clock
	release func()
	// base is the number of timers of the clock beside those of the pass.
	base int
}

// holdPass opens fs, and returns once the pass waits at its first read of an old data
// file.
func holdPass(ctx context.Context, fs xfs.FS, opts ...cesium.Option) heldPass {
	GinkgoHelper()
	return holdPassAt(ctx, fs, oldReads, opts...)
}

// holdPassAt is holdPass at the first call that match accepts.
func holdPassAt(
	ctx context.Context,
	fs xfs.FS,
	match fstestutil.Match,
	opts ...cesium.Option,
) heldPass {
	GinkgoHelper()
	disk, fake := fstestutil.Intercept(fs), timetestutil.NewClock(time.Unix(0, 0))
	var gate *fstestutil.Gate
	p := openPass(ctx, disk, func() {
		gate = disk.Hold(nth(1, match))
	}, append([]cesium.Option{
		cesium.WithClock(fake),
		cesium.WithGCConfig(rewrite.GCConfig{Rate: unpaced, TryInterval: tryInterval}),
	}, opts...)...)
	Eventually(gate.Held).Should(BeClosed())
	awaitSwitchArmed(fake)
	return heldPass{pass: p, fake: fake, release: gate.Release, base: fake.Pending()}
}

// expectHeld releases p, and expects that a claim holds its cut in the first round.
func (p heldPass) expectHeld() {
	GinkgoHelper()
	p.release()
	p.rounds(1)
	Expect(counted(p.logs, heldCut)()).To(Equal(1))
	Expect(p.cuts()).To(BeEmpty())
}

// retry lets the pass begin its second round, and waits for the end of it.
func (p heldPass) retry() {
	GinkgoHelper()
	Eventually(p.fake.Pending).Should(Equal(p.base + 1))
	p.fake.Advance(tryInterval)
	p.rounds(2)
}

// oldReads matches each read of an old data file at a place.
var oldReads = at(".domain", fstestutil.OpReadAt)

// at matches the calls of ops on each file whose path ends with suffix.
func at(suffix string, ops ...fstestutil.Op) fstestutil.Match {
	on := fstestutil.On(ops...)
	return func(c *fstestutil.Call) bool {
		return on(c) && strings.HasSuffix(c.Path, suffix)
	}
}

// nth matches call n alone, from 1 on, of those that match accepts.
func nth(n int64, match fstestutil.Match) fstestutil.Match {
	var calls atomic.Int64
	return func(c *fstestutil.Call) bool { return match(c) && calls.Add(1) == n }
}

// flipReads changes every byte of read i at each offset of each file that match
// accepts by masks[i]. The bytes on the disk do not change. Each plain Read counts as
// one at offset 0, so a file that it flips must fit in one Read. The spec fails when no
// offset gets a read for each of masks.
func flipReads(
	disk *fstestutil.Interceptor,
	match fstestutil.Match,
	masks ...byte,
) *fstestutil.Rule {
	GinkgoHelper()
	var (
		mu    sync.Mutex
		most  int
		reads = make(map[string]int)
	)
	rule := disk.Add(match, func(c *fstestutil.Call, next func() error) error {
		err := next()
		mu.Lock()
		defer mu.Unlock()
		id := c.Path + "@" + strconv.FormatInt(c.Offset, 10)
		if n := reads[id]; n < len(masks) && len(c.Data) > 0 {
			for j := range c.Data {
				c.Data[j] ^= masks[n]
			}
			reads[id]++
			most = max(most, reads[id])
		}
		return err
	})
	DeferCleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		Expect(most).To(Equal(len(masks)), "too few reads of one offset to flip")
	})
	return rule
}
