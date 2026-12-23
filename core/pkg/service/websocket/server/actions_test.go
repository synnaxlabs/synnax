// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base server.Server
	BeforeEach(func() {
		base.SetDefaults()
		base.Key = uuid.New()
		base.Rack = 1
		base.Name = "Telemetry feed"
		base.Address = net.Address{Host: "feed.example.com", Port: new(uint16(8080))}
	})
	set := func(path []string, value any) server.Action {
		return server.NewSetAction(server.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(server.Reduce(
			base,
			server.NewCreateAction(server.CreatePayload{Server: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches a WebSocket server create",
			)),
		))
	})

	It("Should set the name and keep the address", func() {
		res := MustSucceed(server.Reduce(base, set([]string{"name"}, "Ground feed")))
		Expect(res.Name).To(Equal("Ground feed"))
		Expect(res.Address).To(Equal(base.Address))
	})

	It("Should set the port and keep the host", func() {
		res := MustSucceed(server.Reduce(base, set([]string{"address", "port"}, 6000)))
		Expect(res.Address).
			To(Equal(net.Address{Host: "feed.example.com", Port: new(uint16(6000))}))
	})

	It("Should remove the port and keep the host", func() {
		res := MustSucceed(server.Reduce(base, server.NewRemoveAction(
			server.RemovePayload{Path: []string{"address"}, Key: "port"},
		)))
		Expect(res.Address).To(Equal(net.Address{Host: "feed.example.com"}))
	})

	It("Should set the login", func() {
		token := uuid.New()
		res := MustSucceed(server.Reduce(base, set(
			[]string{"auth"},
			map[string]any{"type": "bearer", "token": token.String()},
		)))
		Expect(res.Auth).To(Equal(auth.Auth{Variant: auth.BearerAuth{Token: token}}))
	})

	It("Should replace the headers as one set", func() {
		base.Headers = []http.Header{{Name: "A", Value: "1"}}
		res := MustSucceed(server.Reduce(base, set(
			[]string{"headers"},
			[]any{map[string]any{"name": "B", "value": "2"}},
		)))
		Expect(res.Headers).To(Equal([]http.Header{{Name: "B", Value: "2"}}))
	})

	It("Should move the server to another rack", func() {
		res := MustSucceed(server.Reduce(base, set([]string{"rack"}, 2)))
		Expect(res.Rack).To(BeEquivalentTo(2))
	})

	It("Should replace the channels that read deploys made", func() {
		res := MustSucceed(server.Reduce(base, set(
			[]string{"reads"},
			map[string]any{
				"a#m": map[string]any{"channels": map[string]any{"/y": 4}},
			},
		)))
		Expect(res.Reads).To(Equal(map[string]server.ReadChannels{
			"a#m": {Channels: map[string]channel.Key{"/y": 4}},
		}))
		Expect(res.Address).To(Equal(base.Address))
	})

	It("Should replace the command channels that write deploys made", func() {
		res := MustSucceed(server.Reduce(
			base,
			set(
				[]string{"writes"},
				map[string]any{"t#f": map[string]any{"channel": 9}},
			),
		))
		Expect(
			res.Writes,
		).To(Equal(map[string]server.WriteChannel{"t#f": {Channel: 9}}))
	})

	It("Should set one read and keep the others", func() {
		base.Reads = map[string]server.ReadChannels{
			"a#m": {Channels: map[string]channel.Key{"/x": 3}},
		}
		res := MustSucceed(server.Reduce(base, set(
			[]string{"reads", "b#m"},
			map[string]any{"channels": map[string]any{"/y": 6}},
		)))
		Expect(res.Reads).To(Equal(map[string]server.ReadChannels{
			"a#m": {Channels: map[string]channel.Key{"/x": 3}},
			"b#m": {Channels: map[string]channel.Key{"/y": 6}},
		}))
	})

	It("Should refuse a set into one read", func() {
		base.Reads = map[string]server.ReadChannels{
			"a#m": {Channels: map[string]channel.Key{"/x": 3}},
		}
		Expect(server.Reduce(base, set([]string{"reads", "a#m", "channels"}, 4))).
			Error().To(MatchError(ContainSubstring("takes only a whole set")))
	})

	DescribeTable("Should reject an edit the server cannot take",
		func(act server.Action) {
			Expect(server.Reduce(base, act)).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("a remove of the required name", server.NewRemoveAction(
			server.RemovePayload{Key: "name"},
		)),
		Entry("a remove of the required host", server.NewRemoveAction(
			server.RemovePayload{Path: []string{"address"}, Key: "host"},
		)),
		Entry("an insert into a field that is not a list", server.NewInsertAction(
			server.InsertPayload{Path: []string{"address"}, Value: "x"},
		)),
		Entry("an insert into the headers, which change only as a whole",
			server.NewInsertAction(server.InsertPayload{
				Path:  []string{"headers"},
				Value: map[string]any{"name": "B", "value": "2"},
			}),
		),
		Entry("a move in a field that is not a list", server.NewMoveAction(
			server.MovePayload{Path: []string{"address"}, Key: "host"},
		)),
	)

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(server.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
