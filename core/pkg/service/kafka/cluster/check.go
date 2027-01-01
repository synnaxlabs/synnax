// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Integration is the name that a rack lists in its integrations when it runs Kafka.
const Integration = "kafka"

// defaultPort is the port of a broker with no port.
const defaultPort uint16 = 9092

// BrokerKey identifies a broker: two addresses with one key name the same broker.
type BrokerKey struct {
	Host string
	Port uint16
}

// NewBrokerKey returns the key of b, with its host lowercased or its IP unmapped, and
// its port defaulted.
func NewBrokerKey(b net.Address) BrokerKey {
	k := BrokerKey{Host: strings.ToLower(b.Host), Port: defaultPort}
	if ip, err := netip.ParseAddr(b.Host); err == nil {
		k.Host = ip.Unmap().String()
	}
	if b.Port != nil {
		k.Port = *b.Port
	}
	return k
}

// validateFields validates c and refuses a broker with the natural key of another.
func validateFields(c *Cluster) error {
	if err := c.Validate(); err != nil {
		return err
	}
	v := validate.New()
	brokers := make(set.Set[BrokerKey], len(c.Brokers))
	for i, b := range c.Brokers {
		k := NewBrokerKey(b)
		v.Ternaryf(
			fmt.Sprintf("brokers.%d", i),
			brokers.Contains(k),
			"duplicates the broker %s:%d",
			k.Host,
			k.Port,
		)
		brokers.Add(k)
	}
	return v.Error()
}
