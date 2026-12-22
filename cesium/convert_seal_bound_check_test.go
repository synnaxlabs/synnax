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
	"encoding/binary"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// sealBound is the most pointers of a segment at which the state seals it by default.
// The compactor takes no segment past it.
const sealBound = 4096

// oldFile returns n pointers of one 8 byte sample each in data file file of the old
// layout, from second start, and the bytes of the file. Each sample holds its stamp.
func oldFile(file uint16, start telem.TimeStamp, n int) ([]oldlayout.Pointer, []byte) {
	ps := make([]oldlayout.Pointer, n)
	b := make([]byte, 0, 8*n)
	for i := range n {
		ts := (start + telem.TimeStamp(i)) * telem.SecondTS
		ps[i] = oldlayout.Pointer{File: file, Offset: uint32(8 * i), Size: 8}
		ps[i].Start, ps[i].End = ts, ts+1
		b = binary.LittleEndian.AppendUint64(b, uint64(ts))
	}
	return ps, b
}

// headPointers returns the pointer count of each segment of each key, in each head of
// fs, the segments of the parts that the head names included.
func headPointers(fs xfs.FS) map[uint64]map[cesium.ChannelKey][]int {
	GinkgoHelper()
	heads := map[uint64]map[cesium.ChannelKey][]int{}
	for _, info := range MustSucceed(fs.List("")) {
		hex, ok := strings.CutSuffix(info.Name(), ".head")
		if !ok {
			continue
		}
		g := MustSucceed(strconv.ParseUint(hex, 16, 64))
		h, s := MustSucceed2(checkpoint.Read(fs, g))
		counts := map[cesium.ChannelKey][]int{}
		for _, ch := range s.Channels {
			for seg := range ch.All() {
				counts[ch.Key] = append(counts[ch.Key], seg.Pointers.Len())
			}
		}
		index := checkpoint.NewIndex(h, s)
		o := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         h.DB,
			LogSize:    1 << 20,
			OnPrepared: func(uint64, error) {},
			OnFailed:   func(uint64, error) {},
			Executor:   func(f func()) { f() },
			Parts:      index,
		}))
		for _, p := range index.Parts() {
			Expect(o.Cache().Scan(
				p,
				func(key uint32) ([]state.Kill, bool) {
					return slices.DeleteFunc(
						slices.Clone(s.Kills),
						func(k state.Kill) bool { return k.Key != key },
					), true
				},
				func(key uint32, seg state.Segment) {
					counts[key] = append(counts[key], seg.Pointers.Len())
				},
			)).To(Succeed())
		}
		heads[g] = counts
	}
	return heads
}

var _ = Describe("Check: the seal bound of converted segments", func() {
	It("Should make no segment past the seal bound from an old data file that holds "+
		"more pointers than the bound", func(ctx SpecContext) {
		const (
			index  cesium.ChannelKey = 1
			data   cesium.ChannelKey = 2
			first                    = 2*sealBound + 5
			second                   = 3
		)
		ps1, b1 := oldFile(1, 1, first)
		ps2, b2 := oldFile(2, first+1, second)
		key := func(ch oldlayout.Channel) oldlayout.Key {
			ch.Version = 3
			return oldlayout.Key{
				Channel:  ch,
				Counter:  2,
				Pointers: slices.Concat(ps1, ps2),
				Files:    map[uint16][]byte{1: b1, 2: b2},
			}
		}
		disk := xfs.NewMem()
		Expect(oldlayout.Write(
			disk,
			key(
				oldlayout.Channel{
					Key:      index,
					DataType: telem.TimestampT,
					IsIndex:  true,
				},
			),
			key(oldlayout.Channel{Key: data, DataType: telem.Int64T, Index: index}),
		)).To(Succeed())
		expectBound := func(when string) {
			GinkgoHelper()
			heads := headPointers(disk)
			Expect(heads).ToNot(BeEmpty(), when)
			for g, counts := range heads {
				for _, k := range []cesium.ChannelKey{index, data} {
					Expect(counts[k]).To(HaveEach(BeNumerically("<=", sealBound)),
						"%s: head %d, key %d", when, g, k)
					total := 0
					for _, n := range counts[k] {
						total += n
					}
					Expect(total).To(Equal(first+second),
						"%s: head %d, key %d", when, g, k)
				}
			}
		}
		db := openDBOnFS(ctx, disk, cesium.WithPointerLog())
		expectBound("at the open that converts")
		stop := StartRun(db.Run)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index, data))
		Expect(fr.Get(index).Len()).To(BeEquivalentTo(first + second))
		Expect(fr.Get(data).Len()).To(BeEquivalentTo(first + second))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		expectBound("after the close")
	})
})
