// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a commit whose source lost control", func() {
	It("Should commit none of the data until its source commits its stamps",
		func(ctx SpecContext) {
			host := testutil.NewNode(ctx)
			keys := createData(ctx, host, "held_source", "held_data")
			src, data := keys[0], keys[1]
			open := func(
				name string,
				authority control.Authority,
				key, timeOf channel.Key,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: name, Name: name},
					Keys:             channel.Keys{key},
					TimeOf:           timeOf,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{authority},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
			}
			// lengths returns the number of stored samples of the source and the data.
			lengths := func() (source, values int64) {
				GinkgoHelper()
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
					source += iter.Value().Get(keys[0]).Len()
					values += iter.Value().Get(keys[1]).Len()
				}
				Expect(iter.Close()).To(Succeed())
				return source, values
			}
			first := open("first", 100, src, 0)
			Expect(first.Write(clockedFrame(first, keys[:1], 10, 11, 12, 13))).
				To(BeTrue())
			held := open("held", 100, data, src)
			Expect(
				held.Write(frame.NewUnary(data, telem.NewSeriesV[int64](1, 2, 3, 4))),
			).
				To(BeTrue())
			second := open("second", 200, src, 0)
			_, authorized := MustSucceed2(first.Commit())
			Expect(authorized).To(BeFalse())
			_, authorized = MustSucceed2(held.Commit())
			Expect(authorized).To(BeTrue())
			// The data waits for its source, so a read finds no sample without its
			// stamp.
			source, values := lengths()
			Expect(source).To(BeZero())
			Expect(values).To(BeZero())
			Expect(second.Close()).To(Succeed())
			_, authorized = MustSucceed2(first.Commit())
			Expect(authorized).To(BeTrue())
			Expect(held.Close()).To(Succeed())
			Expect(first.Close()).To(Succeed())
			source, values = lengths()
			Expect(source).To(Equal(int64(4)))
			Expect(values).To(Equal(int64(4)))
		})
})
