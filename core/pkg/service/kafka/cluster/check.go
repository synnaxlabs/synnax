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
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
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

// validateFields validates c and refuses a broker or read with the natural key of
// another of its list.
func validateFields(c *Cluster) error {
	if err := c.Validate(); err != nil {
		return err
	}
	v := validate.New("Cluster")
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
	type read struct {
		topic, recordKey, pointer string
		keyed                     bool
		message                   icd.MessageKey
	}
	reads := make(set.Set[read], len(c.Reads))
	for i, r := range c.Reads {
		k := read{topic: r.Topic, pointer: r.Pointer, message: r.Message}
		if r.RecordKey != nil {
			k.recordKey, k.keyed = *r.RecordKey, true
		}
		v.Ternaryf(
			fmt.Sprintf("reads.%d", i),
			reads.Contains(k),
			"duplicates the read of %q from topic %s",
			r.Pointer,
			r.Topic,
		)
		reads.Add(k)
	}
	return v.Error()
}

// checkRack refuses a rack that does not run the Kafka integration.
func (w Writer) checkRack(ctx context.Context, c Cluster) error {
	var r rack.Rack
	if err := w.racks.NewRetrieve().
		Where(rack.MatchKeys(c.Rack)).
		Entry(&r).
		Exec(ctx, w.tx); errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: rack %d does not exist",
			c.Rack,
		)
	} else if err != nil {
		return err
	}
	if !slices.Contains(r.Integrations, Integration) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: %s does not run the %s integration",
			r.Name,
			Integration,
		)
	}
	return nil
}

// checkClientCertificate refuses a client certificate that is missing or holds no
// private key.
func (w Writer) checkClientCertificate(ctx context.Context, c Cluster) error {
	t, ok := c.Transport.Variant.(TLSTransport)
	if !ok {
		return nil
	}
	err := tls.Validate(ctx, w.tx, w.certs, t.TLS)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"transport.client_certificate: certificate %s does not exist",
			*t.ClientCertificate,
		)
	}
	if !errors.Is(err, validate.ErrValidation) {
		return err
	}
	return validate.PathedError(err, "transport")
}
