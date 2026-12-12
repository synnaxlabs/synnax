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
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// newCoreRackNode returns a node whose store holds the Core rack, with integration
// from its last boot, and devices on that rack. It returns the Core rack too.
func newCoreRackNode(
	ctx context.Context,
	integration string,
	devices ...device.Device,
) (testutil.Node, rack.Rack) {
	GinkgoHelper()
	probe := testutil.NewNode(ctx)
	probeLayer := MustOpenContext(svclayer.Open(ctx, probe))
	var coreRack rack.Rack
	Expect(probeLayer.Rack.NewRetrieve().
		Where(rack.MatchNames(fmt.Sprintf("Node %d", probe.Identity.HostKey))).
		Entry(&coreRack).
		Exec(ctx, probe.DB)).To(Succeed())
	node := testutil.NewNode(ctx)
	markApplied(ctx, node.DB, types.Name[rack.Rack](), lo.Map(
		rackversions.NewMigrations(rackversions.MigrationsConfig{}),
		func(m gorp.Migration, _ int) string { return m.Key() },
	)...)
	Expect(gorp.WrapWriter[rack.Key, rack.Rack](node.DB).Set(ctx, rack.Rack{
		Key:          coreRack.Key,
		Name:         coreRack.Name,
		Embedded:     true,
		Integrations: []string{integration},
	})).To(Succeed())
	markApplied(ctx, node.DB, types.Name[device.Device](), lo.Map(
		deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
		func(m gorp.Migration, _ int) string { return m.Key() },
	)...)
	for _, d := range devices {
		d.Rack = coreRack.Key
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(ctx, d)).
			To(Succeed())
	}
	return node, coreRack
}
