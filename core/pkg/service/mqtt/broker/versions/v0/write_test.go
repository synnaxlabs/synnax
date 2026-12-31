// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	broker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker/versions/v0"
	net "github.com/synnaxlabs/x/net/versions/v0"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ValidateWrite", func() {
	newBroker := func() broker.Broker {
		var b broker.Broker
		b.SetDefaults()
		b.Rack = 1
		b.Name = "Plant Broker"
		b.Address = net.Address{Host: "mqtt.example.com"}
		return b
	}

	DescribeTable("Should reject an invalid broker",
		func(change func(*broker.Broker), path string) {
			b := newBroker()
			change(&b)
			Expect(b.ValidateWrite()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("a schema violation", func(b *broker.Broker) { b.Name = "" }, "name"),
		Entry("a keep alive of a fraction of a second", func(b *broker.Broker) {
			b.KeepAlive = 1500 * telem.Millisecond
		}, "keep_alive"),
		Entry("a Sparkplug group with a wildcard", func(b *broker.Broker) {
			b.Sparkplug.Groups = []string{"Plant", "+"}
		}, "groups"),
		Entry("a Sparkplug group with a slash", func(b *broker.Broker) {
			b.Sparkplug.Groups = []string{"Plant/A"}
		}, "groups"),
		Entry("an empty Sparkplug group", func(b *broker.Broker) {
			b.Sparkplug.Groups = []string{""}
		}, "groups"),
		Entry("a client ID with NUL", func(b *broker.Broker) {
			b.ClientID = new("core\x00")
		}, "client_id"),
		Entry("a duplicate Sparkplug group", func(b *broker.Broker) {
			b.Sparkplug.Groups = []string{"Plant", "Plant"}
		}, "groups.1"),
	)
})
