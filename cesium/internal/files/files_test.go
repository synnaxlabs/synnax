// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package files_test

import (
	"bytes"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	db  uint64      = 7
	key channel.Key = 3
	id  uint64      = 9
)

var _ = Describe("Files", func() {
	Describe("Decoder", func() {
		// open returns the files of a database that holds one version 5 segment, whose
		// samples are raw and whose only block fails its check.
		open := func(checked bool, raw []byte) (*files.Files, segment.Committed) {
			GinkgoHelper()
			fs := xfs.NewMem()
			MustSucceed(fs.Sub(names.Dir(key)))
			f := MustOpen(files.New(fs, db, func(f func()) { go f() }, checked))
			h := MustOpen(f.Create(key, id))
			cfg := segment.Config{
				DB:       db,
				ID:       id,
				DataType: uint8(telem.CodeOf(telem.Uint8T)),
				Clock:    5,
				Version:  segment.PackedVersion,
			}
			w := MustSucceed(segment.NewWriter(h, cfg))
			p := MustSucceed(segment.NewPacker(w, int64(len(raw))))
			Expect(p.Add(raw)).To(Succeed())
			Expect(MustSucceed(p.Close())).To(BeTrue())
			length, tail := w.Commit()
			Expect(length).To(BeEquivalentTo(segment.BlockSize))
			file := MustOpen(fs.Open(names.Segment(key, id), os.O_RDWR))
			sum := make([]byte, 1)
			MustSucceed(file.ReadAt(sum, segment.BlockSize))
			sum[0] ^= 1
			MustSucceed(file.WriteAt(sum, segment.BlockSize))
			return f, segment.Committed{
				Config:  cfg,
				Key:     key,
				Length:  int64(length),
				TailCRC: tail,
			}
		}

		DescribeTable("Should check the blocks of a version 5 segment",
			func(checked bool, want types.GomegaMatcher) {
				raw := bytes.Repeat([]byte{4}, 2*segment.BlockSize)
				f, s := open(checked, raw)
				h := MustOpen(f.Reopen(key, id))
				// The second reader is the first one, back from the pool.
				for range 2 {
					rd := f.Decoder()
					got := make([]byte, len(raw))
					Expect(rd.Unpack(h, s, got, 0)).To(want)
					if !checked {
						Expect(got).To(Equal(raw))
					}
					f.GiveReader(rd)
				}
			},
			Entry("when reads are checked", true, MatchError(place.ErrCorrupt)),
			Entry("never when reads are not checked", false, Succeed()),
		)
	})
})
