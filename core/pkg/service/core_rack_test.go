// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// newCoreRackNode returns a node whose store holds the Core rack, with integration
// from its last boot, and devices on that rack. It returns the Core rack too.
func newCoreRackNode(
	ctx context.Context,
	integration rack.Integration,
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
	markChainApplied(
		ctx,
		node.DB,
		types.Name[rack.Rack](),
		rackversions.NewMigrations(rackversions.MigrationsConfig{}),
	)
	Expect(gorp.WrapWriter[rack.Key, *rack.Rack](node.DB).Set(ctx, &rack.Rack{
		Key:          coreRack.Key,
		Name:         coreRack.Name,
		Embedded:     true,
		Integrations: []rack.Integration{integration},
	})).To(Succeed())
	if len(devices) > 0 {
		storeLegacyDevices(ctx, node.DB, coreRack.Key, devices...)
	}
	return node, coreRack
}

// newLegacyDeviceNode returns a node whose store holds devices on the embedded rack of
// a fresh node, and the key of that rack.
func newLegacyDeviceNode(
	ctx context.Context,
	devices ...device.Device,
) (testutil.Node, rack.Key) {
	GinkgoHelper()
	probe := testutil.NewNode(ctx)
	rackKey := MustOpenContext(svclayer.Open(ctx, probe)).Rack.EmbeddedKey
	node := testutil.NewUpgradedNode(ctx)
	storeLegacyDevices(ctx, node.DB, rackKey, devices...)
	return node, rackKey
}

// cutPolicies stores, in the store of node, a retrieve policy on the legacy device of
// key and one on every device. It opens a layer on node and returns the objects of
// each policy after the cut.
func cutPolicies(
	ctx context.Context,
	node testutil.Node,
	key string,
) (one, every []resource.ID) {
	GinkgoHelper()
	oneKey := storeRetrievePolicy(ctx, node.DB, device.Device{Key: key}.ResourceID())
	everyKey := storeRetrievePolicy(
		ctx,
		node.DB,
		resource.ID{Type: resource.TypeDevice},
	)
	layer := MustOpenContext(svclayer.Open(ctx, node))
	return policyObjects(ctx, layer, node.DB, oneKey),
		policyObjects(ctx, layer, node.DB, everyKey)
}

// storeLegacyDevices marks the whole device chain as applied and stores devices on
// rackKey.
func storeLegacyDevices(
	ctx context.Context,
	db *gorp.DB,
	rackKey rack.Key,
	devices ...device.Device,
) {
	GinkgoHelper()
	markChainApplied(
		ctx,
		db,
		types.Name[device.Device](),
		deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
	)
	for _, d := range devices {
		d.Rack = rackKey
		Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &d)).
			To(Succeed())
	}
}

// markChainApplied marks every migration of chain as applied in namespace.
func markChainApplied(
	ctx context.Context,
	db *gorp.DB,
	namespace string,
	chain []gorp.Migration,
) {
	GinkgoHelper()
	markApplied(
		ctx,
		db,
		namespace,
		lo.Map(chain, func(m gorp.Migration, _ int) string { return m.Key() })...,
	)
}
