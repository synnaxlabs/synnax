// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DescribeGroups", func() {
	var (
		env *testutil.Services
		svc *port.Service
		tx  gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env = testutil.OpenServices(ctx)
		svc = MustOpen(port.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx = DeferClose(env.DB.OpenTx())
	})
	testutil.DescribeGroups("port", func() testutil.Groups[port.Key, port.Action] {
		return testutil.Groups[port.Key, port.Action]{
			Tx:    tx,
			Racks: env.Rack,
			Create: func(
				ctx context.Context,
				g *group.Key,
			) (port.Key, rack.Key, error) {
				p := port.Port{
					Rack:  env.Rack.EmbeddedKey,
					Name:  "GPS receiver",
					Path:  "/dev/ttyUSB0",
					Group: g,
					Line: port.Line{
						BaudRate:    9600,
						DataBits:    8,
						Parity:      port.ParityNone,
						StopBits:    port.StopBitsOne,
						FlowControl: port.FlowControlNone,
					},
				}
				if err := svc.NewWriter(tx).Create(ctx, &p); err != nil {
					return uuid.Nil(), 0, err
				}
				return p.Key, p.Rack, nil
			},
			Apply: svc.NewWriter(tx).Apply,
			Set: func(path string, value any) port.Action {
				return port.NewSetAction(
					port.SetPayload{Path: []string{path}, Value: value},
				)
			},
			Group: func(ctx context.Context, key port.Key) *group.Key {
				GinkgoHelper()
				var p port.Port
				Expect(svc.NewRetrieve().
					Where(port.MatchKeys(key)).
					Entry(&p).
					Exec(ctx, tx)).To(Succeed())
				return p.Group
			},
		}
	})
})
