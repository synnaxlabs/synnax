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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/convert"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// writeFiles writes the samples ts of key, with the file numbers files and a new file
// from each position of rolls on, and the records recs of them.
func writeFiles(
	root oldRoot,
	key uint32,
	ts []telem.TimeStamp,
	rolls []int,
	files []uint16,
	text bool,
	recs []record,
) {
	GinkgoHelper()
	b, offs := encode(ts, text)
	starts := append([]int{0}, rolls...)
	ends := append(slices.Clone(rolls), len(ts))
	for i, file := range files {
		root.file(key, file, b[offs[starts[i]]:offs[ends[i]]])
	}
	ptrs := make([]old, 0, len(recs))
	for _, x := range recs {
		i := len(starts) - 1
		for starts[i] > x.from {
			i--
		}
		ptrs = append(ptrs, old{
			x.start,
			x.end,
			files[i],
			uint32(offs[x.from] - offs[starts[i]]),
			uint32(offs[x.from+x.n] - offs[x.from]),
		})
	}
	root.pointers(key, ptrs...)
}

var _ = Describe("Torn records across a roll into a used file", func() {
	// edge returns the bytes of record pos of an index.domain before a sector edge.
	edge := func(pos int) int { return 512 - pos*26%512 }
	DescribeTable("Should keep each sample of a healthy data record that crosses a "+
		"roll of its index into a file other than the next one",
		func(files []uint16, dataTear int) {
			r := tornRoot{
				index:      []record{{10, 41, 0, 4}, {41, 81, 4, 4}},
				data:       []record{{10, 81, 0, 8}},
				stamps:     every(10, 80),
				values:     every(10, 80),
				indexRolls: []int{4},
			}
			// A sector edge splits the index record after the roll and the data
			// record, as a healthy index.domain of the old layout can hold.
			n, m := 0, 0
			for edge(n+2) != 18 {
				n++
			}
			for edge(m+1) != dataTear {
				m++
			}
			r = r.after(n, 1).after(m, 2)
			for _, text := range []bool{false, true} {
				fs := xfs.NewMem()
				root := oldRoot{fs: fs}
				root.channel(idx(1))
				writeFiles(root, 1, r.stamps, r.indexRolls, files, false, r.index)
				dt := telem.Int64T
				if text {
					dt = telem.StringT
				}
				root.channel(data(dt))
				writeFiles(root, 2, r.values, nil, []uint16{1}, text, r.data)
				ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
				s := MustSucceed(convert.Read(convert.Config{
					Instrumentation: ins,
					FS:              fs,
					Codec:           codec,
					Pointers:        pointers,
				})).Snapshot
				samples := 0
				for seg := range s.Channels[1].All() {
					for _, p := range seg.Pointers.All() {
						samples += int(p.Samples)
					}
				}
				Expect(samples).To(Equal(len(r.values)), "text %t", text)
				Expect(logs.FilterField(zap.Uint32("key", 2)).All()).To(
					BeEmpty(),
					"text %t",
					text,
				)
			}
		},
		Entry("a tear in the start, a roll into an older file", []uint16{2, 1}, 4),
		Entry("a tear in the size, a roll into an older file", []uint16{2, 1}, 22),
		Entry("a tear in the start, a roll into the next file", []uint16{1, 2}, 4),
		Entry("a tear in the size, a roll into the next file", []uint16{1, 2}, 22),
	)
})
