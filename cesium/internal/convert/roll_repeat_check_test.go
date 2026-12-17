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
	"encoding/binary"
	jsonv2 "encoding/json/v2"
	"math/rand/v2"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// rollCodec is the encoding of meta.json in v0.62.
var rollCodec = json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true))

// rollRoot is an old root of index key 1 and int64 key 2, which key 1 times. Each data
// sample holds its stamp, and both keys hold the same pointers in the same files.
type rollRoot struct {
	keys []oldlayout.Key
	// stamps are the stamps that the writer wrote, each once, in rising order.
	stamps []telem.TimeStamp
}

// rolls returns the root of a writer that rng drives. Each file holds the pointers of
// one to three writer sessions. A session after a gap starts at a stamp past the end
// of the pointer before it. A roll to a new file starts the next pointer at the end of
// the pointer before it, as v0.62 does, and with repeat it first writes again the last
// stamps of that pointer, at most all of them.
func rolls(rng *rand.Rand, repeat bool) rollRoot {
	var (
		root    rollRoot
		ptrs    []oldlayout.Pointer
		files   = map[uint16][]byte{}
		t       = 10 * telem.SecondTS
		end     telem.TimeStamp
		tail    []telem.TimeStamp
		nFiles  = 2 + rng.IntN(3)
		started bool
	)
	next := func() telem.TimeStamp {
		t += telem.TimeStamp(1+rng.IntN(3)) * telem.SecondTS
		return t
	}
	for f := uint16(1); f <= uint16(nFiles); f++ {
		for session := range 1 + rng.IntN(3) {
			var written []telem.TimeStamp
			start := end
			switch {
			case !started:
			case session == 0 && repeat:
				written = append(written, tail[len(tail)-rng.IntN(len(tail)+1):]...)
			case session > 0:
				start = next()
				t = start - telem.SecondTS
			}
			for range 1 + rng.IntN(4) {
				s := next()
				written = append(written, s)
				root.stamps = append(root.stamps, s)
			}
			if !started {
				start, started = written[0], true
			}
			b := files[f]
			for _, s := range written {
				b = binary.LittleEndian.AppendUint64(b, uint64(s))
			}
			p := oldlayout.Pointer{
				File:   f,
				Offset: uint32(len(files[f])),
				Size:   uint32(8 * len(written)),
			}
			p.Start, p.End = start, written[len(written)-1]+1
			ptrs = append(ptrs, p)
			files[f] = b
			end, tail = written[len(written)-1]+1, written
		}
	}
	root.keys = rollKeys(ptrs, files, nFiles)
	return root
}

// rollKeys returns index key 1 and int64 key 2 of a rollRoot of n data files, which
// both hold ptrs and files.
func rollKeys(
	ptrs []oldlayout.Pointer,
	files map[uint16][]byte,
	n int,
) []oldlayout.Key {
	key := func(ch oldlayout.Channel) oldlayout.Key {
		ch.Version = 3
		return oldlayout.Key{
			Channel:  ch,
			Counter:  uint32(n),
			Pointers: ptrs,
			Files:    files,
		}
	}
	return []oldlayout.Key{
		key(
			oldlayout.Channel{
				Name:     "idx",
				Key:      1,
				DataType: telem.TimestampT,
				IsIndex:  true,
			},
		),
		key(oldlayout.Channel{Name: "data", Key: 2, DataType: telem.Int64T, Index: 1}),
	}
}

// samplesOf returns the alignment and the 8 byte value of each sample of each segment
// of ch, in segment and pointer order, from the old files of key.
func samplesOf(
	ch *state.Channel,
	files map[uint16][]byte,
) ([]telem.Alignment, []telem.TimeStamp) {
	GinkgoHelper()
	var (
		aligns []telem.Alignment
		values []telem.TimeStamp
	)
	for seg := range ch.All() {
		b := files[seg.File]
		for _, p := range seg.Pointers.All() {
			Expect(p.Length).To(Equal(8*p.Samples), "pointer %v", p)
			for i := range p.Samples {
				off := p.Offset + 8*i
				Expect(int(off)+8).To(BeNumerically("<=", len(b)), "pointer %v", p)
				aligns = append(aligns, p.Alignment.AddSamples(i))
				values = append(
					values,
					telem.TimeStamp(binary.LittleEndian.Uint64(b[off:])),
				)
			}
		}
	}
	return aligns, values
}

// rollEntries returns an entry for each of n seeds, without and with repeats.
func rollEntries(n int) []TableEntry {
	entries := make([]TableEntry, 0, 2*n)
	for seed := range uint64(n) {
		name := "seed " + strconv.FormatUint(seed, 10)
		entries = append(entries,
			Entry("without repeats, "+name, seed, false),
			Entry("with repeats, "+name, seed, true),
		)
	}
	return entries
}

var _ = Describe("Check: the cut of stamps that a roll repeats", func() {
	DescribeTable("Should keep each stamp that the writer wrote once, and give each "+
		"data sample its own stamp", func(seed uint64, repeat bool) {
		root := rolls(rand.New(rand.NewPCG(seed, 7)), repeat)
		fs := xfs.NewMem()
		Expect(oldlayout.Write(fs, root.keys...)).To(Succeed())
		p := MustSucceed(convert.Read(convert.Config{
			FS:       fs,
			Codec:    rollCodec,
			Pointers: 4096,
		}))
		Expect(p.Unread).To(BeEmpty())
		Expect(p.Snapshot.Channels).To(HaveLen(2))
		idxAligns, stamps := samplesOf(p.Snapshot.Channels[0], root.keys[0].Files)
		Expect(stamps).To(Equal(root.stamps), "the stamps of the index, from %v",
			root.keys[0].Pointers)
		at := make(map[telem.Alignment]telem.TimeStamp, len(stamps))
		for i, a := range idxAligns {
			at[a] = stamps[i]
		}
		dataAligns, values := samplesOf(p.Snapshot.Channels[1], root.keys[1].Files)
		Expect(values).To(Equal(root.stamps), "the samples of the data, from %v",
			root.keys[1].Pointers)
		for i, a := range dataAligns {
			Expect(at).To(HaveKeyWithValue(a, values[i]),
				"data sample %d at %v, from %v", i, a, root.keys[1].Pointers)
		}
	},
		rollEntries(48),
	)
})
