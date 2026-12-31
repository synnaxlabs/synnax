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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Delete by keys and names", func() {
	// written creates a channel that holds data and returns it with a check of
	// whether it still holds data.
	written := func(ctx SpecContext) (channel.Channel, func() bool) {
		GinkgoHelper()
		ch := createStored(ctx, telem.Float32T)
		keys := channel.Keys{ch.Key()}
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return ch, func() bool {
			GinkgoHelper()
			iter := MustOpen(framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
			}))
			defer func() { Expect(iter.Close()).To(Succeed()) }()
			return iter.SeekFirst()
		}
	}

	It("Should delete the data of every channel that the keys or the names hold", func(
		ctx SpecContext,
	) {
		byKey, keyHasData := written(ctx)
		byName, nameHasData := written(ctx)
		Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
			Keys:   channel.Keys{byKey.Key()},
			Names:  []string{byName.Handle},
			Bounds: telem.TimeRangeMax,
		})).Error().ToNot(HaveOccurred())
		Expect(keyHasData()).To(BeFalse())
		Expect(nameHasData()).To(BeFalse())
	})

	It("Should delete a channel that a key and a name both give, and no other", func(
		ctx SpecContext,
	) {
		both, bothHasData := written(ctx)
		byName, nameHasData := written(ctx)
		_, otherHasData := written(ctx)
		Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
			Keys:   channel.Keys{both.Key()},
			Names:  []string{both.Handle, byName.Handle},
			Bounds: telem.TimeRangeMax,
		})).Error().ToNot(HaveOccurred())
		Expect(bothHasData()).To(BeFalse())
		Expect(nameHasData()).To(BeFalse())
		Expect(otherHasData()).To(BeTrue())
	})

	It("Should delete nothing when the request names no channel", func(
		ctx SpecContext,
	) {
		_, otherHasData := written(ctx)
		Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
			Bounds: telem.TimeRangeMax,
		})).Error().ToNot(HaveOccurred())
		Expect(otherHasData()).To(BeTrue())
	})

	It("Should delete by name the data that the subject can delete but not retrieve",
		func(ctx SpecContext) {
			ch, hasData := written(ctx)
			u := createUserWith(
				ctx,
				[]access.Action{access.ActionDelete},
				svcframer.ResourceIDs(channel.Keys{ch.Key()})...,
			)
			Expect(apiSvc.Delete(
				subjectCtx(ctx, u.ResourceID()),
				apiframer.DeleteRequest{
					Names:  []string{ch.Handle},
					Bounds: telem.TimeRangeMax,
				},
			)).Error().ToNot(HaveOccurred())
			Expect(hasData()).To(BeFalse())
		})

	It(
		"Should refuse the request and keep the data of its keys when a name beside them "+
			"holds no channel",
		func(ctx SpecContext) {
			byKey, keyHasData := written(ctx)
			missing := UniqueChannelName()
			Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
				Keys:   channel.Keys{byKey.Key()},
				Names:  []string{missing},
				Bounds: telem.TimeRangeMax,
			})).Error().To(MatchError("channel " + missing + " does not exist"))
			Expect(keyHasData()).To(BeTrue())
		},
	)

	DescribeTable("Should log who deleted which time",
		func(
			ctx SpecContext,
			del func(*apiframer.Service, SpecContext, apiframer.DeleteRequest) error,
			keepRanges bool,
		) {
			core, logs := observer.New(zapcore.InfoLevel)
			api := openService(svc, db, apiframer.ServiceConfig{
				Instrumentation: alamos.New("test", alamos.WithLogger(MustSucceed(
					alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
				))),
			})
			ch, _ := written(ctx)
			req := apiframer.DeleteRequest{
				Keys: channel.Keys{ch.Key()}, Bounds: telem.NewRangeSeconds(0, 10),
			}
			Expect(del(api, ctx, req)).To(Succeed())
			deleted := logs.FilterMessage("deleted telemetry by a request").All()
			Expect(deleted).To(HaveLen(1))
			Expect(deleted[0].ContextMap()).To(Equal(map[string]any{
				"subject":     root.ResourceID().String(),
				"channels":    int64(1),
				"time_range":  req.Bounds.String(),
				"keep_ranges": keepRanges,
			}))
		},
		Entry("of a delete", func(
			api *apiframer.Service, ctx SpecContext, req apiframer.DeleteRequest,
		) error {
			_, err := api.Delete(rootCtx(ctx), req)
			return err
		}, false),
		Entry("of a delete outside ranges", func(
			api *apiframer.Service, ctx SpecContext, req apiframer.DeleteRequest,
		) error {
			_, err := api.DeleteOutsideRanges(rootCtx(ctx), req)
			return err
		}, true),
	)

	It("Should read each name in the project of the request", func(ctx SpecContext) {
		ch, hasData := written(ctx)
		p := project.Project{Key: uuid.New(), Name: UniqueChannelName()}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
			To(Succeed())
		missing := uuid.New()
		req := apiframer.DeleteRequest{
			Names:   []string{ch.Handle},
			Project: &missing,
			Bounds:  telem.TimeRangeMax,
		}
		notFound := And(
			MatchError(query.ErrNotFound),
			MatchError("project "+missing.String()+" not found"),
		)
		Expect(apiSvc.Delete(rootCtx(ctx), req)).Error().To(notFound)
		Expect(apiSvc.DeleteOutsideRanges(rootCtx(ctx), req)).Error().To(notFound)
		preview := apiframer.PreviewDeleteRequest{DeleteRequest: req}
		Expect(apiSvc.PreviewDelete(rootCtx(ctx), preview)).Error().To(notFound)
		Expect(hasData()).To(BeTrue())
		preview.Project = &p.Key
		Expect(MustSucceed(apiSvc.PreviewDelete(rootCtx(ctx), preview)).Size).
			To(BeNumerically(">", 0))
		MustSucceed(apiSvc.Delete(rootCtx(ctx), preview.DeleteRequest))
		Expect(hasData()).To(BeFalse())
	})
})
