// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	tcpserver "github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	udpsocket "github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/net"
)

var _ = Describe("Rack outages", func() {
	It("Should copy the outage of a rack onto its typed devices", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		layer := svclayer.Start(ctx, node)
		r := rack.Rack{
			Name:         "Remote rack",
			Integrations: []rack.Integration{rack.IntegrationRTSP},
		}
		server := tcpserver.Server{
			Name:    "PLC",
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
		}
		socket := udpsocket.Socket{
			Name:  "Telemetry downlink",
			Local: net.BindAddress{Port: new(uint16(5020))},
		}
		var c camera.Camera
		c.SetDefaults()
		c.Name = "Flame Trench Camera"
		c.Address = net.Address{Host: "10.0.0.6"}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			server.Rack = r.Key
			socket.Rack = r.Key
			c.Rack = r.Key
			if err := layer.TCP.Servers.NewWriter(tx).Create(ctx, &server); err != nil {
				return err
			}
			if err := layer.UDP.Sockets.NewWriter(tx).Create(ctx, &socket); err != nil {
				return err
			}
			return layer.RTSP.Cameras.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		for _, owner := range []resource.ID{
			tcpserver.ResourceID(server.Key),
			udpsocket.ResourceID(socket.Key),
			camera.ResourceID(c.Key),
		} {
			Eventually(func(g Gomega) {
				var s status.Status[any]
				g.Expect(layer.Status.NewRetrieve[any]().
					Where(status.MatchOwners[any](owner)).
					Entry(&s).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(s.Variant).To(Equal(status.VariantWarning))
				g.Expect(s.Message).To(Equal("Driver not running"))
			}).WithTimeout(30*time.Second).Should(Succeed(), owner.String())
		}
	})
})
