// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/channel/pb"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/proto"
)

var _ = Describe("Unit", func() {
	type units = map[channel.UnitKey]string

	var u user.User
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, layer)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{
				access.ActionCreate,
				access.ActionUpdate,
				access.ActionRetrieve,
			},
			resource.ID{Type: resource.TypeChannel},
		)
	})
	create := func(
		ctx SpecContext,
		channels ...apichannel.Channel,
	) ([]apichannel.Channel, error) {
		for i := range channels {
			channels[i].Name, channels[i].Virtual = UniqueChannelName(), true
		}
		res, err := createChannels(
			AuthedCtx(ctx, u),
			apichannel.CreateRequest{Channels: channels},
		)
		return res.Channels, err
	}
	retrieve := func(ctx SpecContext, key channel.Key) apichannel.Channel {
		GinkgoHelper()
		res := MustSucceed(retrieveChannels(
			AuthedCtx(ctx, u),
			apichannel.RetrieveRequest{Where: &channel.Where{
				Key: &filter.Set[channel.Key]{Eq: &key},
			}},
		))
		Expect(res.Channels).To(HaveLen(1))
		return res.Channels[0]
	}

	It("Should create a channel in its unit, with no samples to label", func(
		ctx SpecContext,
	) {
		created := MustSucceed(create(ctx, apichannel.Channel{
			DataType: telem.Float32T, Unit: " PSI",
		}))[0]
		Expect(created.Unit).To(Equal("psi"))
		Expect(created.Units).To(Equal(units{channel.UnlabeledUnit: "psi"}))
		Expect(retrieve(ctx, created.Key)).To(SatisfyAll(
			HaveField("Unit", "psi"),
			HaveField("Units", units{channel.UnlabeledUnit: "psi"}),
		))
	})

	It("Should create a copy with the units of its origin and their keys", func(
		ctx SpecContext,
	) {
		created := MustSucceed(create(ctx, apichannel.Channel{
			DataType: telem.Float32T,
			Origin:   &channel.Origin{Core: uuid.New(), Channel: 7},
			UnitKey:  1,
			Units:    units{channel.UnlabeledUnit: "V", 1: "psi"},
		}))[0]
		Expect(retrieve(ctx, created.Key)).To(SatisfyAll(
			HaveField("Unit", "psi"),
			HaveField("UnitKey", channel.UnitKey(1)),
			HaveField("Units", units{channel.UnlabeledUnit: "V", 1: "psi"}),
		))
	})

	It("Should refuse to create a channel that is no copy with units", func(
		ctx SpecContext,
	) {
		Expect(create(ctx, apichannel.Channel{
			DataType: telem.Float32T, Units: units{1: "psi"},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("0.units: ")),
			MatchError(ContainSubstring("is not a copy")),
		))
	})

	It("Should create a channel with no unit", func(ctx SpecContext) {
		created := MustSucceed(create(ctx, apichannel.Channel{
			DataType: telem.Float32T,
		}))[0]
		Expect(created.Unit).To(BeEmpty())
		Expect(created.Units).To(BeEmpty())
	})

	It("Should keep the unit of a channel that a create finds by name", func(
		ctx SpecContext,
	) {
		stored := MustSucceed(create(ctx, apichannel.Channel{
			DataType: telem.Float32T, Unit: "psi",
		}))[0]
		res := MustSucceed(createChannels(
			AuthedCtx(ctx, u),
			apichannel.CreateRequest{
				Channels: []apichannel.Channel{{
					Name:     stored.Name,
					DataType: telem.Float32T,
					Virtual:  true,
					Unit:     "bar",
				}},
				RetrieveIfNameExists: true,
			},
		))
		Expect(res.Channels).To(HaveExactElements(SatisfyAll(
			HaveField("Key", stored.Key),
			HaveField("Unit", "psi"),
		)))
	})

	It("Should set a unit and label the old samples through dispatch", func(
		ctx SpecContext,
	) {
		key := MustSucceed(create(ctx, apichannel.Channel{
			DataType: telem.Float32T,
		}))[0].Key
		MustSucceed(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
			Key: key,
			Actions: []channel.Action{
				channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}),
				channel.NewLabelUnitAction(channel.LabelUnitPayload{
					Key: channel.UnlabeledUnit, Unit: "V",
				}),
			},
		}))
		Expect(retrieve(ctx, key)).To(SatisfyAll(
			HaveField("Unit", "psi"),
			HaveField("Units", units{channel.UnlabeledUnit: "V", 1: "psi"}),
			HaveField("UnitKey", channel.UnitKey(1)),
		))
	})

	It("Should keep the unit through a protobuf round trip", func(ctx SpecContext) {
		ch := apichannel.Channel{
			Key: 7, Name: "pt_01", DataType: telem.Float32T,
			Unit: "psi", Units: units{0: "V", 1: "psi"}, UnitKey: 1,
		}
		msg := MustSucceed(pb.ChannelToPB(ch))
		var decoded pb.Channel
		Expect(proto.Unmarshal(MustSucceed(proto.Marshal(msg)), &decoded)).To(Succeed())
		back := MustSucceed(pb.ChannelFromPB(&decoded))
		Expect(back.Unit).To(Equal(ch.Unit))
		Expect(back.Units).To(Equal(ch.Units))
		Expect(back.UnitKey).To(Equal(ch.UnitKey))
	})

	It("Should read a channel of an older client as one with no unit", func() {
		var decoded apichannel.Channel
		Expect(json.Unmarshal(
			[]byte(`{"key":1,"name":"a","data_type":"float32"}`),
			&decoded,
		)).To(Succeed())
		Expect(decoded.Unit).To(BeEmpty())
		Expect(decoded.Units).To(BeEmpty())
	})
})
