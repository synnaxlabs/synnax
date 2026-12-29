// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a held tail block", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			// grow writes first, commits, writes then, and commits again, and returns
			// both committed parts of the one segment.
			grow := func(first, then []byte) (*segment.Handle, segment.Committed,
				segment.Committed,
			) {
				GinkgoHelper()
				budget := MustSucceed(segment.NewBudget(4, 4, goExec))
				h := MustSucceed(budget.Create(makeFS(), "3.seg"))
				DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
				w := MustSucceed(segment.NewWriter(h, cfg))
				committed := func(data []byte) segment.Committed {
					GinkgoHelper()
					Expect(w.Write(data)).To(Succeed())
					length, tail := w.Commit()
					return segment.Committed{
						Config:  cfg,
						Key:     6,
						Length:  int64(length),
						TailCRC: tail,
					}
				}
				short := committed(first)
				return h, short, committed(then)
			}

			It("Should read and check a tail again when a later commit grows it",
				func() {
					stream := pattern(200)
					h, short, long := grow(stream[:100], stream[100:])
					rd := segment.NewReader(nil)
					p := make([]byte, 10)
					Expect(rd.Read(h, short, p, 0)).To(Succeed())
					Expect(rd.Read(h, long, p, 150)).To(Succeed())
					Expect(p).To(Equal(stream[150:160]))
				})

			It("Should read a shorter tail from a longer tail that it holds",
				func() {
					stream := pattern(200)
					h, short, long := grow(stream[:100], stream[100:])
					rd := segment.NewReader(nil)
					r := &countingReader{ReaderAt: h}
					p := make([]byte, 10)
					Expect(rd.Read(r, long, p, 150)).To(Succeed())
					Expect(rd.Read(r, short, p, 20)).To(Succeed())
					Expect(p).To(Equal(stream[20:30]))
					Expect(r.reads).To(Equal(1))
				})
		})
	}
})
