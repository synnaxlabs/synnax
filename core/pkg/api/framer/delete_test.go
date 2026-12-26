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
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete by keys and names", func() {
	// written creates a channel that holds data and returns it with a check of
	// whether it still holds data.
	written := func(ctx SpecContext) (channel.Channel, func() bool) {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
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
		Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
			Keys:   channel.Keys{byKey.Key()},
			Names:  []string{byName.Name},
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
		Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
			Keys:   channel.Keys{both.Key()},
			Names:  []string{both.Name, byName.Name},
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
		Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
			Bounds: telem.TimeRangeMax,
		})).Error().ToNot(HaveOccurred())
		Expect(otherHasData()).To(BeTrue())
	})

	It("Should delete by name the data that the subject can delete but not retrieve",
		func(ctx SpecContext) {
			ch, hasData := written(ctx)
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				rbacSvc,
				userSvc,
				u.Key,
				[]access.Action{access.ActionDelete},
				svcframer.ResourceIDs(channel.Keys{ch.Key()})...,
			))
			Expect(apiSvc.Delete(
				subjectCtx(ctx, u.ResourceID()),
				db,
				apiframer.DeleteRequest{
					Names:  []string{ch.Name},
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
			Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
				Keys:   channel.Keys{byKey.Key()},
				Names:  []string{missing},
				Bounds: telem.TimeRangeMax,
			})).Error().To(MatchError(missing + " does not exist"))
			Expect(keyHasData()).To(BeTrue())
		},
	)

	It("Should read each name in the project of the request", func(ctx SpecContext) {
		ch, hasData := written(ctx)
		p := project.Project{Key: uuid.New(), Name: UniqueChannelName()}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
			To(Succeed())
		missing := uuid.New()
		req := apiframer.DeleteRequest{
			Names:   []string{ch.Name},
			Project: &missing,
			Bounds:  telem.TimeRangeMax,
		}
		Expect(apiSvc.Delete(rootCtx(ctx), db, req)).Error().To(And(
			MatchError(query.ErrNotFound),
			MatchError("project "+missing.String()+" not found"),
		))
		Expect(hasData()).To(BeTrue())
		req.Project = &p.Key
		Expect(apiSvc.Delete(rootCtx(ctx), db, req)).Error().ToNot(HaveOccurred())
		Expect(hasData()).To(BeFalse())
	})
})
