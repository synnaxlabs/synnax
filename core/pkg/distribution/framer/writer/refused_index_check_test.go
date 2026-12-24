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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: a commit whose source lost control", func() {
	It("Should refuse the data until its source commits its stamps",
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
			seconds := []telem.TimeStamp{10, 11, 12, 13}
			Expect(first.Write(clockedFrame(first, keys[:1], seconds...))).
				To(BeTrue())
			second := open("second", 200, src, 0)
			_, authorized := MustSucceed2(first.Commit())
			Expect(authorized).To(BeFalse())
			early := open("early", 100, data, src)
			Expect(early.Write(clockedFrame(early, keys[1:], seconds...))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("has no sample at")),
				))
			Expect(early.Close()).To(MatchError(validate.ErrValidation))
			source, values := lengths()
			Expect(source).To(BeZero())
			Expect(values).To(BeZero())
			Expect(second.Close()).To(Succeed())
			_, authorized = MustSucceed2(first.Commit())
			Expect(authorized).To(BeTrue())
			late := open("late", 100, data, src)
			Expect(late.Write(clockedFrame(late, keys[1:], seconds...))).To(BeTrue())
			_, authorized = MustSucceed2(late.Commit())
			Expect(authorized).To(BeTrue())
			Expect(late.Close()).To(Succeed())
			Expect(first.Close()).To(Succeed())
			source, values = lengths()
			Expect(source).To(Equal(int64(4)))
			Expect(values).To(Equal(int64(4)))
		})
})
