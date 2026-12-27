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
			config := func(
				name string,
				authority control.Authority,
				key, timeOf channel.Key,
				start telem.TimeStamp,
			) writer.Config {
				return writer.Config{
					ControlSubject:   control.Subject{Key: name, Name: name},
					Keys:             channel.Keys{key},
					TimeOf:           timeOf,
					Start:            start * telem.SecondTS,
					Authorities:      []control.Authority{authority},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}
			}
			open := func(cfg writer.Config) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, cfg))
			}
			// expectNoStart expects an open of data at start to fail, since the source
			// stores no sample there.
			expectNoStart := func(start telem.TimeStamp) {
				GinkgoHelper()
				Expect(host.Framer.OpenWriter(
					ctx,
					config("early", 100, data, src, start),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("sample at the start")),
				))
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
			first := open(config("first", 100, src, 0, 10))
			seconds := []telem.TimeStamp{10, 11, 12, 13}
			Expect(first.Write(clockedFrame(first, keys[:1], seconds[:1]...))).
				To(BeTrue())
			// The source wrote its sample at the start, but does not store it yet.
			expectNoStart(10)
			_, authorized := MustSucceed2(first.Commit())
			Expect(authorized).To(BeTrue())
			Expect(first.Write(clockedFrame(first, keys[:1], seconds[1:]...))).
				To(BeTrue())
			second := open(config("second", 200, src, 0, 14))
			_, authorized = MustSucceed2(first.Commit())
			Expect(authorized).To(BeFalse())
			expectNoStart(11)
			early := open(config("early", 100, data, src, 10))
			Expect(early.Write(clockedFrame(early, keys[1:], seconds...))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("has no stored sample at")),
				))
			Expect(early.Close()).To(MatchError(validate.ErrValidation))
			source, values := lengths()
			Expect(source).To(Equal(int64(1)))
			Expect(values).To(BeZero())
			Expect(second.Close()).To(Succeed())
			_, authorized = MustSucceed2(first.Commit())
			Expect(authorized).To(BeTrue())
			late := open(config("late", 100, data, src, 10))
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
