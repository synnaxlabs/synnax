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
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DiskUsage", func() {
	written := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := createStored(ctx, telem.Int64T)
		writeStored(ctx, ch, telem.SecondTS, telem.NewSeriesV[int64](1, 2, 3, 4))
		return ch
	}
	keysOf := func(usage apiframer.DiskUsage) channel.Keys {
		keys := make(channel.Keys, len(usage.Channels))
		for i, ch := range usage.Channels {
			keys[i] = ch.Key
		}
		return keys
	}

	It("Should return the usage of the channels that keys and names hold", func(
		ctx SpecContext,
	) {
		byKey, byName := written(ctx), written(ctx)
		empty := createStored(ctx, telem.Int64T)
		usage := MustSucceed(apiSvc.DiskUsage(rootCtx(ctx), apiframer.DiskUsageRequest{
			Keys:  channel.Keys{empty.Key(), byName.Key(), byKey.Key()},
			Names: []string{byName.Handle},
		}))
		Expect(keysOf(usage)).To(Equal(
			channel.Keys{byKey.Key(), byName.Key(), empty.Key()},
		))
		full := usage.Channels[0].Usage
		Expect(full.Size).To(BeNumerically(">=", 4*telem.Int64T.Density()))
		Expect(full.Deleted).To(BeZero())
		Expect(*full.Stored).To(Equal(telem.SecondTS.Range(4*telem.SecondTS + 1)))
		Expect(usage.Channels[1].Usage).To(Equal(full))
		Expect(usage.Channels[2].Usage).To(BeZero())
		Expect(usage.Clocks.Size).To(BeNumerically(">", 0))
		Expect(usage.TimeRanges).To(BeEmpty())
		Expect(usage.Unread).To(BeEmpty())
	})

	It("Should return the space of the disk that holds the samples", func(
		ctx SpecContext,
	) {
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storagetestutil.OnDisk(10*telem.Gigabyte, 4*telem.Gigabyte),
		))
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		l := MustOpenContext(layer.Open(ctx, node))
		usage := MustSucceed(openService(l, node.DB).
			DiskUsage(rootCtx(ctx), apiframer.DiskUsageRequest{}))
		Expect(usage.Disk).To(HaveValue(Equal(apiframer.DiskSpace{
			Size:    10 * telem.Gigabyte,
			Free:    4 * telem.Gigabyte,
			Reserve: 500 * telem.Megabyte,
		})))
	})

	It("Should return no disk for samples in memory", func(ctx SpecContext) {
		usage := MustSucceed(apiSvc.DiskUsage(
			rootCtx(ctx), apiframer.DiskUsageRequest{},
		))
		Expect(usage.Disk).To(BeNil())
	})

	It("Should return the space that deleted samples leave in files", func(
		ctx SpecContext,
	) {
		ch := written(ctx)
		usageOf := func() apiframer.Usage {
			GinkgoHelper()
			return MustSucceed(apiSvc.DiskUsage(
				rootCtx(ctx),
				apiframer.DiskUsageRequest{Keys: channel.Keys{ch.Key()}},
			)).Channels[0].Usage
		}
		full := usageOf()
		Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.NewRangeSeconds(1, 3),
		})).Error().ToNot(HaveOccurred())
		left := usageOf()
		Expect(left.Size).To(BeNumerically("<", full.Size))
		Expect(left.Deleted).To(Equal(full.Size - left.Size))
	})

	It("Should return the size in each time range", func(ctx SpecContext) {
		ch := written(ctx)
		usage := MustSucceed(apiSvc.DiskUsage(rootCtx(ctx), apiframer.DiskUsageRequest{
			Keys: channel.Keys{ch.Key()},
			TimeRanges: []telem.TimeRange{
				telem.NewRangeSeconds(3, 5), telem.NewRangeSeconds(9, 10),
			},
		}))
		Expect(usage.TimeRanges).To(Equal(
			[]telem.Size{usage.Channels[0].Size + usage.Clocks.Size, 0},
		))
		Expect(usage.Channels[0].Size).To(BeNumerically(">", 0))
	})

	It("Should return each channel that the caller can retrieve with no channel given",
		func(ctx SpecContext) {
			visible, hidden := written(ctx), written(ctx)
			Expect(keysOf(MustSucceed(
				apiSvc.DiskUsage(rootCtx(ctx), apiframer.DiskUsageRequest{}),
			))).To(ContainElements(visible.Key(), hidden.Key()))
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			subject := subjectCtx(ctx, u.ResourceID())
			Expect(MustSucceed(
				apiSvc.DiskUsage(subject, apiframer.DiskUsageRequest{}),
			).Channels).To(BeEmpty())
			MustSucceed(rbactestutil.Grant(
				ctx, db, rbacSvc, userSvc, u.Key,
				[]access.Action{access.ActionRetrieve},
				svcframer.ResourceIDs(channel.Keys{visible.Key()})...,
			))
			Expect(keysOf(MustSucceed(
				apiSvc.DiskUsage(subject, apiframer.DiskUsageRequest{}),
			))).To(Equal(channel.Keys{visible.Key()}))
			Expect(apiSvc.DiskUsage(subject, apiframer.DiskUsageRequest{
				Keys: channel.Keys{visible.Key(), hidden.Key()},
			})).Error().To(MatchError(access.ErrDenied))
		})

	It("Should read each name in the project of the request", func(ctx SpecContext) {
		ch := written(ctx)
		p := project.Project{Key: uuid.New(), Name: UniqueChannelName()}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
			To(Succeed())
		missing := uuid.New()
		req := apiframer.DiskUsageRequest{Names: []string{ch.Handle}, Project: &missing}
		Expect(apiSvc.DiskUsage(rootCtx(ctx), req)).Error().To(And(
			MatchError(query.ErrNotFound),
			MatchError("project "+missing.String()+" not found"),
		))
		req.Project = &p.Key
		Expect(keysOf(MustSucceed(apiSvc.DiskUsage(rootCtx(ctx), req)))).
			To(Equal(channel.Keys{ch.Key()}))
	})

	It("Should refuse a channel that does not exist and a time range that ends before "+
		"it starts", func(ctx SpecContext) {
		ch := written(ctx)
		Expect(apiSvc.DiskUsage(rootCtx(ctx), apiframer.DiskUsageRequest{
			Keys: channel.Keys{ch.Key(), distchannel.NewKey(1, 999_999)},
		})).Error().To(MatchError(query.ErrNotFound))
		Expect(apiSvc.DiskUsage(rootCtx(ctx), apiframer.DiskUsageRequest{
			Keys:       channel.Keys{ch.Key()},
			TimeRanges: []telem.TimeRange{telem.NewRangeSeconds(5, 1)},
		})).Error().To(MatchError(validate.ErrValidation))
	})
})
