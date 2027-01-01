// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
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
			Names: []string{byName.Name},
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

	Describe("Deletable", func() {
		// writeTogether writes a sample to each of channels at each second from 1 to 4.
		writeTogether := func(
			ctx SpecContext,
			channels []channel.Channel,
			series ...telem.Series,
		) {
			GinkgoHelper()
			keys := channel.KeysFromChannels(channels)
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start: telem.SecondTS, Keys: keys, ControlSubject: testSubject,
			}))
			clock := w.Clocks()[keys[0]]
			Expect(w.Clocks()).To(HaveKeyWithValue(keys[len(keys)-1], clock))
			Expect(w.Write(frame.NewMulti(
				append(channel.Keys{clock}, keys...),
				append(
					[]telem.Series{telem.NewSeriesSecondsTSV(1, 2, 3, 4)}, series...,
				),
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		measure := func(
			ctx SpecContext,
			deletable bool,
			channels ...channel.Channel,
		) []telem.Size {
			GinkgoHelper()
			return MustSucceed(apiSvc.DiskUsage(
				rootCtx(ctx),
				apiframer.DiskUsageRequest{
					Keys: channel.KeysFromChannels(channels),
					TimeRanges: []telem.TimeRange{
						telem.NewRangeSeconds(1, 5),
						telem.NewRangeSeconds(1, 3),
						telem.NewRangeSeconds(3, 5),
						telem.NewRangeSeconds(8, 9),
					},
					Deletable: deletable,
				},
			)).TimeRanges
		}
		// takes returns how much less channels use after a delete from 1 s to 3 s.
		takes := func(ctx SpecContext, channels ...channel.Channel) telem.Size {
			GinkgoHelper()
			req := apiframer.DiskUsageRequest{}
			used := func() (size telem.Size) {
				GinkgoHelper()
				usage := MustSucceed(apiSvc.DiskUsage(rootCtx(ctx), req))
				for _, ch := range usage.Channels {
					size += ch.Size
				}
				return size + usage.Clocks.Size
			}
			before := used()
			Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
				Keys:   channel.KeysFromChannels(channels),
				Bounds: telem.NewRangeSeconds(1, 3),
			})).Error().ToNot(HaveOccurred())
			return before - used()
		}
		ints := telem.NewSeriesV[int64](1, 2, 3, 4)

		It("Should leave out the timestamps that another channel uses", func(
			ctx SpecContext,
		) {
			one, other := createStored(
				ctx,
				telem.Int64T,
			), createStored(
				ctx,
				telem.Int64T,
			)
			writeTogether(ctx, []channel.Channel{one, other}, ints, ints)
			full, sizes := measure(ctx, false, one), measure(ctx, true, one)
			Expect(sizes).To(HaveLen(4))
			Expect(sizes[0]).To(Equal(full[0] / 2))
			Expect(sizes[1] + sizes[2]).To(Equal(sizes[0]))
			Expect(sizes[3]).To(BeZero())
			Expect(takes(ctx, one)).To(BeNumerically("~", sizes[1], 2))
		})

		It("Should count shared timestamps once for all the channels that use them",
			func(ctx SpecContext) {
				one := createStored(ctx, telem.Int64T)
				other := createStored(ctx, telem.Int64T)
				writeTogether(ctx, []channel.Channel{one, other}, ints, ints)
				sizes := measure(ctx, true, one, other)
				Expect(sizes).To(Equal(measure(ctx, false, one, other)))
				Expect(sizes[0]).To(Equal(3 * measure(ctx, true, one)[0]))
				Expect(takes(ctx, one, other)).To(BeNumerically("~", sizes[1], 3))
			})

		It("Should count the timestamps that no other channel uses any more", func(
			ctx SpecContext,
		) {
			one, other := createStored(
				ctx,
				telem.Int64T,
			), createStored(
				ctx,
				telem.Int64T,
			)
			writeTogether(ctx, []channel.Channel{one, other}, ints, ints)
			Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
				Keys: channel.Keys{other.Key()}, Bounds: telem.NewRangeSeconds(1, 3),
			})).Error().ToNot(HaveOccurred())
			full, sizes := measure(ctx, false, one), measure(ctx, true, one)
			Expect(sizes[1]).To(BeNumerically("~", full[1], 2))
			Expect(sizes[2]).To(BeNumerically("~", full[2]/2, 2))
			Expect(takes(ctx, one)).To(BeNumerically("~", sizes[1], 2))
		})

		It("Should measure a channel of a variable length", func(ctx SpecContext) {
			text, other := createStored(
				ctx,
				telem.StringT,
			), createStored(
				ctx,
				telem.Int64T,
			)
			writeTogether(
				ctx,
				[]channel.Channel{text, other},
				telem.NewSeriesV("a", "bb", "a longer text", "d"),
				ints,
			)
			usage := MustSucceed(apiSvc.DiskUsage(
				rootCtx(ctx),
				apiframer.DiskUsageRequest{Keys: channel.Keys{text.Key()}},
			))
			sizes := measure(ctx, true, text)
			Expect(sizes[0]).To(Equal(usage.Channels[0].Size))
			Expect(usage.Clocks.Size).To(BeNumerically(">", 0))
			Expect(takes(ctx, text)).To(BeNumerically("~", sizes[1], 2))
		})

		It("Should return no size with no time range", func(ctx SpecContext) {
			Expect(MustSucceed(apiSvc.DiskUsage(
				rootCtx(ctx), apiframer.DiskUsageRequest{Deletable: true},
			)).TimeRanges).To(BeEmpty())
		})

		It("Should measure for a caller who can only retrieve the samples", func(
			ctx SpecContext,
		) {
			ch := written(ctx)
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
			))
			MustSucceed(rbactestutil.Grant(
				ctx, db, rbacSvc, userSvc, u.Key,
				[]access.Action{access.ActionRetrieve},
				svcframer.ResourceIDs(channel.Keys{ch.Key()})...,
			))
			Expect(MustSucceed(apiSvc.DiskUsage(
				subjectCtx(ctx, u.ResourceID()),
				apiframer.DiskUsageRequest{
					Keys:       channel.Keys{ch.Key()},
					TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
					Deletable:  true,
				},
			)).TimeRanges).To(Equal(measure(ctx, false, ch)[:1]))
		})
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
		req := apiframer.DiskUsageRequest{Names: []string{ch.Name}, Project: &missing}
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
