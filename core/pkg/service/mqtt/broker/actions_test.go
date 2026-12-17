// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base broker.Broker
	BeforeEach(func() {
		base = broker.Broker{
			Key:       uuid.New(),
			Rack:      1,
			Name:      "Plant Broker",
			Address:   net.Address{Host: "mqtt.example.com"},
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			Auth:      broker.Auth{Variant: broker.NoneAuth{}},
			KeepAlive: 30 * telem.Second,
			Writes: []broker.Write{{Variant: broker.PlainWrite{
				Topic:   "plant/valve",
				Field:   uuid.New(),
				Channel: 4,
			}}},
		}
	})
	set := func(path []string, value any) broker.Action {
		return broker.NewSetAction(broker.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(broker.Reduce(
			base,
			broker.NewCreateAction(broker.CreatePayload{Broker: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches an MQTT broker create",
			)),
		))
	})

	It("Should set the name and keep the other fields", func() {
		res := MustSucceed(broker.Reduce(base, set([]string{"name"}, "Mixer Broker")))
		Expect(res.Name).To(Equal("Mixer Broker"))
		Expect(res.Address).To(Equal(base.Address))
		Expect(res.Writes).To(Equal(base.Writes))
	})

	It("Should set the port and remove it again", func() {
		res := MustSucceed(broker.Reduce(
			base,
			set([]string{"address", "port"}, 8883),
		))
		Expect(res.Address.Port).To(HaveValue(Equal(uint16(8883))))
		res = MustSucceed(broker.Reduce(res, broker.NewRemoveAction(
			broker.RemovePayload{Path: []string{"address"}, Key: "port"},
		)))
		Expect(res.Address.Port).To(BeNil())
	})

	It("Should set the keep alive interval", func() {
		res := MustSucceed(broker.Reduce(
			base,
			set([]string{"keep_alive"}, 60*telem.Second),
		))
		Expect(res.KeepAlive).To(Equal(60 * telem.Second))
	})

	It("Should change the transport by its type", func() {
		res := MustSucceed(broker.Reduce(base, set(
			[]string{"transport"},
			map[string]any{
				"type":         "tls",
				"server_trust": map[string]any{"type": "validation_disabled"},
			},
		)))
		Expect(res.Transport.Variant).To(Equal(tls.TLSTransport{
			ServerTrust: tls.ServerTrust{Variant: tls.ValidationDisabledServerTrust{}},
		}))
	})

	It("Should remove the password of a user name login", func() {
		password := uuid.New()
		base.Auth = broker.Auth{Variant: broker.UsernameAuth{
			Username: "op",
			Password: &password,
		}}
		res := MustSucceed(broker.Reduce(base, broker.NewRemoveAction(
			broker.RemovePayload{
				Path: []string{"auth"},
				Key:  "password",
				Guards: []patch.Guard{
					{Path: []string{"auth", "type"}, Value: "username"},
				},
			},
		)))
		Expect(res.Auth.Variant).To(Equal(broker.UsernameAuth{Username: "op"}))
	})

	It("Should ignore a set guarded for another login type", func() {
		res := MustSucceed(broker.Reduce(base, broker.NewSetAction(broker.SetPayload{
			Path:  []string{"auth", "username"},
			Value: "op",
			Guards: []patch.Guard{
				{Path: []string{"auth", "type"}, Value: "username"},
			},
		})))
		Expect(res).To(Equal(base))
	})

	It("Should set the Sparkplug groups and keep the mode", func() {
		res := MustSucceed(broker.Reduce(
			base,
			set([]string{"sparkplug", "groups"}, []string{"plant"}),
		))
		Expect(res.Sparkplug.Groups).To(Equal([]string{"plant"}))
		Expect(res.Sparkplug.Mode).To(Equal(base.Sparkplug.Mode))
	})

	It("Should replace the edge commands and keep the writes", func() {
		res := MustSucceed(broker.Reduce(base, set(
			[]string{"edge_commands"},
			[]map[string]any{{
				"group":     "plant",
				"edge_node": "core",
				"tag":       "valve",
				"channel":   5,
			}},
		)))
		Expect(res.EdgeCommands).To(Equal([]broker.EdgeCommand{
			{Group: "plant", EdgeNode: "core", Tag: "valve", Channel: 5},
		}))
		Expect(res.Writes).To(Equal(base.Writes))
	})

	DescribeTable("Should reject a list edit of the bindings",
		func(act broker.Action) {
			Expect(broker.Reduce(base, act)).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("an insert into the reads", broker.NewInsertAction(broker.InsertPayload{
			Path:  []string{"reads"},
			Value: map[string]any{"type": "plain", "topic": "plant/temp"},
		})),
		Entry("a move in the writes", broker.NewMoveAction(broker.MovePayload{
			Path: []string{"writes"},
			Key:  "0",
		})),
	)

	It("Should reject a path past the rack", func() {
		Expect(broker.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(broker.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
