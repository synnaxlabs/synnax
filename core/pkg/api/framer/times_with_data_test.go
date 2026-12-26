// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("TimesWithData", func() {
	const s = telem.SecondTS
	create := func(ctx SpecContext, virtual bool) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  virtual,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// record stores a sample of ch at start and one second after it.
	record := func(ctx SpecContext, ch channel.Channel, start telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start:          start,
			Keys:           channel.Keys{ch.Key()},
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{
				telem.NewSeries([]telem.TimeStamp{start, start + s}),
				telem.NewSeriesV[float32](1, 2),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}
	request := func(ch channel.Channel) apiframer.TimesWithDataRequest {
		return apiframer.TimesWithDataRequest{Key: ch.Key(), Bounds: telem.TimeRangeMax}
	}

	It("Should give each time range that the channel holds samples for in the bounds",
		func(ctx SpecContext) {
			ch := create(ctx, false)
			record(ctx, ch, 10*s)
			record(ctx, ch, 50*s)
			Expect(apiSvc.TimesWithData(rootCtx(ctx), request(ch))).To(
				HaveField("TimeRanges", Equal([]telem.TimeRange{
					(10 * s).Range(11*s + 1), (50 * s).Range(51*s + 1),
				})),
			)
			Expect(apiSvc.TimesWithData(rootCtx(ctx), apiframer.TimesWithDataRequest{
				Key: ch.Key(), Bounds: (20 * s).Range(51 * s),
			})).To(HaveField("TimeRanges", Equal([]telem.TimeRange{
				(50 * s).Range(51 * s),
			})))
		})

	DescribeTable("Should give no time ranges for a channel that stores no samples",
		func(ctx SpecContext, virtual bool) {
			ch := create(ctx, virtual)
			Expect(apiSvc.TimesWithData(rootCtx(ctx), request(ch))).To(
				HaveField("TimeRanges", BeEmpty()),
			)
		},
		Entry("with no samples yet", false),
		Entry("that is virtual", true),
	)

	It("Should refuse a calculated channel", func(ctx SpecContext) {
		input, output := create(ctx, true), create(ctx, true)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Calculation.NewWriter(tx).Create(ctx, &calculation.Calculation{
				Output:     output.Key(),
				Expression: fmt.Sprintf("return %s * 2", input.Name),
			})
		})).To(Succeed())
		Expect(
			apiSvc.TimesWithData(rootCtx(ctx), request(output)),
		).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("a calculated channel stores no samples")),
			))
	})

	It("Should refuse a channel that the caller cannot read", func(ctx SpecContext) {
		ch, other := create(ctx, false), create(ctx, false)
		record(ctx, ch, 10*s)
		reader := createUserGranted(
			ctx,
			svcframer.ResourceIDs(channel.Keys{other.Key()})...,
		)
		Expect(apiSvc.TimesWithData(
			subjectCtx(ctx, reader.ResourceID()), request(ch),
		)).Error().To(MatchError(access.ErrDenied))
	})

	It("Should refuse a channel that does not exist", func(ctx SpecContext) {
		ch := create(ctx, false)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(apiSvc.TimesWithData(rootCtx(ctx), request(ch))).Error().To(
			MatchError(query.ErrNotFound),
		)
	})
})
