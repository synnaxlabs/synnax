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
	"math"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

// lastSecond is the last stamp of a randomClock.
const lastSecond = 14

// randomClock is an index whose random stamps fall back, and two keys that it times.
type randomClock struct {
	// keys holds the index first.
	keys [3]cesium.ChannelKey
	// stamps are the seconds of the samples of the index. Sample i of the other keys is
	// i + 1.
	stamps []int64
	// pointers holds the pointers of each key, as fallenKey takes them.
	pointers [3][][2]int
}

// newRandomClock returns a clock with keys from index on.
func newRandomClock(r *rand.Rand, index cesium.ChannelKey) randomClock {
	stamps := []int64{1, 0}
	for stamps[0] > stamps[len(stamps)-1] {
		stamps = make([]int64, 4+r.IntN(11))
		for i := range stamps {
			stamps[i] = 1 + r.Int64N(lastSecond)
		}
		slices.Sort(stamps)
		for range 1 + r.IntN(3) {
			i, j := r.IntN(len(stamps)), r.IntN(len(stamps))
			stamps[i], stamps[j] = stamps[j], stamps[i]
		}
	}
	return randomClock{
		keys:   [3]cesium.ChannelKey{index, index + 1, index + 2},
		stamps: stamps,
		pointers: [3][][2]int{
			{{0, len(stamps)}},
			randomPointers(r, stamps),
			randomPointers(r, stamps),
		},
	}
}

// randomPointers returns random pointers of a key that a clock with stamps times, with
// samples of the clock that none of them holds. Their stamps rise from one to the next,
// and the conversion finds the first sample of each by its stamp.
func randomPointers(r *rand.Rand, stamps []int64) [][2]int {
	n := len(stamps)
	valid := func(from, to int, prev int64) bool {
		first, last := stamps[from], stamps[to-1]
		if first <= prev || first > last || last > stamps[n-1] {
			return false
		}
		// The conversion finds the first sample by a search of its stamp in the clock.
		// Each stamp before that sample lies below it, and each one from it on lies at
		// or above it, so that each search finds it.
		return from == 0 ||
			slices.Max(stamps[:from]) < first && slices.Min(stamps[from:]) >= first
	}
	for range 100 {
		ends := make([]int, 3+r.IntN(3))
		ends[1] = n
		for i := range ends[2:] {
			ends[i+2] = 1 + r.IntN(n-1)
		}
		slices.Sort(ends)
		var pointers [][2]int
		prev, ok := int64(0), true
		for i, to := range ends[1:] {
			from := ends[i]
			if from == to || r.IntN(4) == 0 {
				continue
			}
			ok = ok && valid(from, to, prev)
			prev, pointers = stamps[to-1], append(pointers, [2]int{from, to})
		}
		if ok && len(pointers) > 0 {
			return pointers
		}
	}
	return [][2]int{{0, n}}
}

// layout returns the old layout of the keys of c.
func (c randomClock) layout() []oldlayout.Key {
	keys := make([]oldlayout.Key, len(c.keys))
	for i, key := range c.keys {
		keys[i] = fallenKey(key, c.keys[0], c.stamps, c.pointers[i]...)
	}
	return keys
}

// cut returns the samples of each key of c that the check pass keeps, by second, with
// the number of samples of the index that it cuts, and that of the other keys that lose
// a sample. The pointer of the index is the last of its clock, so the pass reads it on
// two tracks: one keeps no stamp above its last one, and the other keeps any. It keeps
// the track that cuts fewer samples, and the first on a tie.
func (c randomClock) cut() (kept [3]map[int64][]int64, samples, timed int64) {
	first, last := c.stamps[0], c.stamps[len(c.stamps)-1]
	// track returns the samples that a track with no stamp above bound cuts, and their
	// number.
	track := func(bound int64) ([]bool, int64) {
		bad, prev, n := make([]bool, len(c.stamps)), int64(-1), int64(0)
		for i, s := range c.stamps {
			// A repeat of the last kept stamp stays, except right after a cut sample.
			open := i > 0 && bad[i-1]
			if bad[i] = s < first || s > bound || s < prev ||
				open && s == prev; bad[i] {
				n++
			} else {
				prev = s
			}
		}
		return bad, n
	}
	bad, samples := track(last)
	if high, n := track(math.MaxInt64); n < samples {
		bad, samples = high, n
	}
	for k, pointers := range c.pointers {
		kept[k] = make(map[int64][]int64)
		loses := false
		for _, p := range pointers {
			for i := p[0]; i < p[1]; i++ {
				value, s := int64(i+1), c.stamps[i]
				if k == 0 {
					value = s
				}
				if bad[i] {
					loses = true
				} else {
					kept[k][s] = append(kept[k][s], value)
				}
			}
		}
		if k > 0 && loses {
			timed++
		}
	}
	return kept, samples, timed
}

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
// returns, by second, without the empty seconds.
func secondsRead(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
) (map[cesium.ChannelKey]map[int64][]int64, error) {
	got := make(map[cesium.ChannelKey]map[int64][]int64, len(keys))
	for _, key := range keys {
		got[key] = make(map[int64][]int64)
	}
	for s := range int64(lastSecond + 1) {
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

// writeRandomClocks writes n random clocks from r to a new root on the old layout, and
// returns the root, the clocks, and their keys.
func writeRandomClocks(
	r *rand.Rand,
	n int,
) (xfs.FS, []randomClock, []cesium.ChannelKey) {
	GinkgoHelper()
	var (
		clocks = make([]randomClock, n)
		root   []oldlayout.Key
		keys   []cesium.ChannelKey
	)
	for i := range clocks {
		clocks[i] = newRandomClock(r, cesium.ChannelKey(len(keys)+1))
		root = append(root, clocks[i].layout()...)
		keys = append(keys, clocks[i].keys[:]...)
	}
	disk := xfs.NewMem()
	Expect(oldlayout.Write(disk, root...)).To(Succeed())
	return disk, clocks, keys
}

var _ = Describe("Check pass of random clocks, on the pointer log", func() {
	It("Should keep each sample whose stamp does not fall at its own stamp, and count "+
		"the others, live and after a reopen", func(ctx SpecContext) {
		disk, clocks, keys := writeRandomClocks(rand.New(rand.NewPCG(1, 1)), 200)
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		for round := range 2 {
			db, closeDB := startPass(
				ctx,
				disk,
				func() {},
				cesium.WithInstrumentation(ins),
			)
			Eventually(counted(logs, roundDone)).Should(Equal(round + 1))
			Expect(logs.FilterMessage(failedCheck).AllUntimed()).To(BeEmpty())
			got := MustSucceed(secondsRead(ctx, db, keys))
			for _, c := range clocks {
				kept, _, _ := c.cut()
				for i, key := range c.keys {
					Expect(got[key]).To(Equal(kept[i]), "key %d of %+v", key, c)
				}
			}
			closeDB()
		}
		warned := make(map[any][2]any)
		for _, l := range logs.FilterMessage(riseCut).AllUntimed() {
			fields := l.ContextMap()
			warned[fields["key"]] = [2]any{fields["samples"], fields["data_channels"]}
		}
		for _, c := range clocks {
			index := c.keys[0]
			if _, samples, timed := c.cut(); samples > 0 {
				Expect(warned).
					To(HaveKeyWithValue(index, [2]any{samples, timed}), "%+v", c)
			} else {
				Expect(warned).ToNot(HaveKey(index))
			}
			Expect(checkFiles(disk, index)).
				To(Equal(map[cesium.ChannelKey]int{index: 1}), "%+v", c)
		}
	})

	It("Should delete each sample that the pass keeps in a range of time, and keep "+
		"the others, live and after a reopen", func(ctx SpecContext) {
		r := rand.New(rand.NewPCG(2, 2))
		disk, clocks, keys := writeRandomClocks(r, 200)
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, closeDB := startPass(ctx, disk, func() {}, cesium.WithInstrumentation(ins))
		Eventually(counted(logs, roundDone)).Should(Equal(1))
		want := make(map[cesium.ChannelKey]map[int64][]int64, len(keys))
		// Each range starts and ends on a stamp or halfway between two stamps.
		const half = telem.SecondTS / 2
		for _, c := range clocks {
			from := telem.TimeStamp(r.Int64N(2*lastSecond+2)) * half
			to := from + telem.TimeStamp(1+r.Int64N(2*lastSecond+2))*half
			tr := telem.TimeRange{Start: from, End: to}
			Expect(db.DeleteTimeRange(ctx, c.keys[:], nil, tr)).
				To(Succeed(), "%s of %+v", tr, c)
			kept, _, _ := c.cut()
			for i, key := range c.keys {
				want[key] = kept[i]
				for s := range kept[i] {
					if tr.ContainsStamp(telem.TimeStamp(s) * telem.SecondTS) {
						delete(want[key], s)
					}
				}
			}
		}
		got := MustSucceed(secondsRead(ctx, db, keys))
		for _, c := range clocks {
			for _, key := range c.keys {
				Expect(got[key]).To(Equal(want[key]), "key %d of %+v", key, c)
			}
		}
		closeDB()
		db, _ = startPass(
			ctx,
			disk,
			func() {},
			cesium.WithInstrumentation(ins),
			cesium.WithReadsChecked(),
		)
		Eventually(counted(logs, roundDone)).Should(Equal(2))
		Expect(MustSucceed(secondsRead(ctx, db, keys))).To(Equal(want))
	})
})
