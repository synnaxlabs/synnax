// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"fmt"
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// rolledFall is a fall whose clock has several pointers, as a writer that goes on in a
// new file leaves them: each starts at the end of the one before it.
type rolledFall struct {
	fall
	// clock holds the first position and the end of each pointer of key 1.
	clock [][2]int
}

// rolledFalls returns the root of n falls that rng drives, whose clock rolls at stamps
// that rise.
func rolledFalls(rng *rand.Rand, n int) rolledFall {
	f := rolledFall{fall: falls(rng, n)}
	first, start := 0, f.stamps[0]
	for b := 1; b < len(f.stamps); b++ {
		if f.stamps[b-1] < start || f.stamps[b] <= f.stamps[b-1] || rng.IntN(8) > 0 {
			continue
		}
		f.clock = append(f.clock, [2]int{first, b})
		first, start = b, f.stamps[b-1]+1
	}
	f.clock = append(f.clock, [2]int{first, len(f.stamps)})
	// The last pointer ends after it starts.
	for len(f.clock) > 1 {
		last := len(f.clock) - 1
		if f.stamps[len(f.stamps)-1] > f.stamps[f.clock[last][0]-1] {
			break
		}
		f.clock[last-1][1] = f.clock[last][1]
		f.clock = f.clock[:last]
	}
	return f
}

// clockStart returns the start of pointer k of the clock.
func (f rolledFall) clockStart(k int) telem.TimeStamp {
	if k == 0 {
		return f.stamps[0]
	}
	return f.stamps[f.clock[k][0]-1] + 1
}

func (f rolledFall) keys() []oldlayout.Key {
	keys := f.fall.keys()
	keys[0].Pointers = nil
	for k, c := range f.clock {
		p := oldlayout.Pointer{
			File:   1,
			Offset: uint32(8 * c[0]),
			Size:   uint32(8 * (c[1] - c[0])),
		}
		p.Start, p.End = f.clockStart(k), f.stamps[c[1]-1]+1
		keys[0].Pointers = append(keys[0].Pointers, p)
	}
	return keys
}

// oldStamps returns the stamp that v0.62.1 gives each sample of f that it times. It
// searches the pointer of the clock that holds the start of a record, and goes on
// through the pointers after it.
func (f rolledFall) oldStamps() map[int]telem.TimeStamp {
	out := make(map[int]telem.TimeStamp)
	for _, r := range f.records {
		t := f.stamps[r[0]]
		for k, c := range f.clock {
			if t > f.stamps[c[1]-1] {
				continue
			}
			pos := c[0]
			if t > f.clockStart(k) {
				pos += oldPosition(f.stamps[c[0]:c[1]], t)
			}
			for i := 0; i < r[1]-r[0] && pos+i < len(f.stamps); i++ {
				out[r[0]+i] = f.stamps[pos+i]
			}
			break
		}
	}
	return out
}

var _ = Describe("Check: the conversion of a clock that fell back and rolled", func() {
	It("Should give each sample that it keeps the stamp that v0.62.1 gives it", func() {
		var kept, timed, rolled int
		wrong := []string{}
		for seed := range uint64(4000) {
			f := rolledFalls(rand.New(rand.NewPCG(seed, 11)), 1+int(seed%2))
			rolled += len(f.clock) - 1
			fs := xfs.NewMem()
			keys := f.keys()
			Expect(oldlayout.Write(fs, keys...)).To(Succeed())
			p := MustSucceed(convert.Read(convert.Config{
				FS:       fs,
				Codec:    rollCodec,
				Pointers: 4096,
			}))
			aligns, stamps := samplesOf(p.Snapshot.Channels[0], keys[0].Files)
			at := make(map[telem.Alignment]telem.TimeStamp, len(stamps))
			for i, a := range aligns {
				at[a] = stamps[i]
			}
			want := f.oldStamps()
			timed += len(want)
			if len(p.Snapshot.Channels) < 2 {
				continue
			}
			aligns, values := samplesOf(p.Snapshot.Channels[1], keys[1].Files)
			kept += len(values)
			right, bad := 0, false
			for i, v := range values {
				if t, ok := want[int(v)]; ok && t == at[aligns[i]] {
					right++
				} else if !bad {
					bad = true
					wrong = append(wrong, fmt.Sprintf(
						"seed %d: sample %d has %v, want %v. stamps %v, clock %v, records %v",
						seed,
						v,
						at[aligns[i]],
						t,
						f.stamps,
						f.clock,
						f.records,
					))
				}
			}
			GinkgoWriter.Printf("ROOT %d %d %d\n", seed, len(values), right)
		}
		GinkgoWriter.Printf(
			"COUNT kept %d of %d timed, %d rolls, %d roots wrong\n",
			kept, timed, rolled, len(wrong),
		)
		Expect(wrong).To(BeEmpty())
	})
})
