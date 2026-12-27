// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/net"
)

const socketRead = "entry#message"

// newSocket returns a UDP socket with a read whose deploy made ch. A delete of ch
// removes it from the socket.
func newSocket(layer *service.Layer, ch channel.Key) socket.Socket {
	return socket.Socket{
		Rack:  layer.Rack.EmbeddedKey,
		Name:  "Telemetry downlink " + uuid.New().String(),
		Local: net.BindAddress{Port: new(uint16(5020))},
		Reads: map[string]socket.ReadChannels{
			socketRead: {Channels: map[string]channel.Key{"/rpm": ch}},
		},
	}
}

func createSocket(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	ch channel.Key,
) socket.Socket {
	GinkgoHelper()
	s := newSocket(layer, ch)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.UDP.Sockets.NewWriter(tx).Create(ctx, &s)
	})).To(Succeed())
	return s
}

// readChannelsOf returns the channels of the read of the socket with key k.
func readChannelsOf(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	k socket.Key,
) map[string]channel.Key {
	GinkgoHelper()
	var s socket.Socket
	Expect(layer.UDP.Sockets.NewRetrieve().
		Where(socket.MatchKeys(k)).
		Entry(&s).
		Exec(ctx, db)).To(Succeed())
	return s.Reads[socketRead].Channels
}
