// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/x/net"
)

var _ = Describe("NewBrokerKey", func() {
	DescribeTable("Should name one broker by one key",
		func(addr net.Address, expected cluster.BrokerKey) {
			Expect(cluster.NewBrokerKey(addr)).To(Equal(expected))
		},
		Entry("a lowercased host",
			net.Address{Host: "Kafka.Local", Port: new(uint16(9093))},
			cluster.BrokerKey{Host: "kafka.local", Port: 9093},
		),
		Entry("the default port",
			net.Address{Host: "kafka"},
			cluster.BrokerKey{Host: "kafka", Port: 9092},
		),
		Entry("an unmapped IPv4-mapped address",
			net.Address{Host: "::ffff:10.0.0.1", Port: new(uint16(9092))},
			cluster.BrokerKey{Host: "10.0.0.1", Port: 9092},
		),
	)
})
