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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Create request of a v0.62 client", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) {
		u = MustSucceed(rbactestutil.CreateUser(
			ctx, db, rbacSvc, userSvc, user.User{Name: "old-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionCreate, access.ActionRetrieve},
			resource.ID{Type: resource.TypeChannel},
		)
	})
	// entry returns a channel with every member that a v0.62 client sends.
	entry := func(name string, dt telem.DataType, isIndex bool, index uint32) any {
		return map[string]any{
			"key":         0,
			"name":        name,
			"leaseholder": 0,
			"data_type":   string(dt),
			"is_index":    isIndex,
			"index":       index,
			"virtual":     false,
			"internal":    false,
			"expression":  "",
			"operations":  []any{},
			"concurrency": 0,
			"status":      nil,
			"group":       nil,
		}
	}
	decode := func(codec http.Codec, entries ...any) apichannel.CreateRequest {
		GinkgoHelper()
		body := MustSucceed(codec.Encode(map[string]any{
			"channels":                entries,
			"retrieve_if_name_exists": true,
		}))
		var req apichannel.CreateRequest
		Expect(codec.Decode(body, &req)).To(Succeed())
		return req
	}

	for name, codec := range map[string]http.Codec{
		"JSON":    json.Codec,
		"msgpack": msgpack.Codec,
	} {
		Describe(name, func() {
			DescribeTable("Should refuse a channel with an index", func(
				ctx SpecContext,
				path string,
				isIndex bool,
				index uint32,
			) {
				first, second := UniqueChannelName(), UniqueChannelName()
				req := decode(
					codec,
					entry(first, telem.Float32T, false, 0),
					entry(second, telem.TimestampT, isIndex, index),
				)
				Expect(createChannels(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"%s: a new channel has no index", path,
					)),
					MatchError(ContainSubstring("frame.time(channel)")),
				))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchNames(first, second)).
					Exists(ctx, db)).To(BeFalse())
			},
				Entry("That is an index", "1.is_index", true, uint32(0)),
				Entry("On an index", "1.index", false, uint32(1048577)),
			)

			It("Should create a channel whose index fields are false and zero", func(
				ctx SpecContext,
			) {
				name := UniqueChannelName()
				req := decode(codec, entry(name, telem.Float32T, false, 0))
				Expect(req.RetrieveIfNameExists).To(BeTrue())
				res := MustSucceed(createChannels(AuthedCtx(ctx, u), req))
				Expect(res.Channels).To(ConsistOf(SatisfyAll(
					HaveField("Name", name),
					HaveField("DataType", telem.Float32T),
					HaveField("Virtual", false),
				)))
			})
		})
	}

	It("Should decode a request of a client that sends no index fields", func() {
		var req apichannel.CreateRequest
		Expect(json.Codec.Decode(
			[]byte(`{"channels":[{"name":"a","data_type":"float32"}]}`),
			&req,
		)).To(Succeed())
		Expect(req).To(Equal(apichannel.CreateRequest{
			Channels: []apichannel.Channel{{Name: "a", DataType: telem.Float32T}},
		}))
	})
})
