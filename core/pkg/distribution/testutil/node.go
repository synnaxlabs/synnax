// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil opens a memory-backed Core with a running distribution layer for
// specs.
package testutil

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"slices"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil"
)

// Node is a memory-backed Core: a running distribution layer and the storage layer it
// persists to.
type Node struct {
	// Layer is the distribution layer of the node.
	*distribution.Layer
	// Storage is the storage layer of the node.
	Storage *storage.Layer
	// ownedStorage is Storage when the Node opened it, and nil otherwise.
	ownedStorage io.Closer
	close        func() error
	records      *records
}

// Close stops the run of the distribution layer and closes it, then closes the storage
// layer if the Node opened it. It shadows the embedded Layer.Close.
func (n Node) Close() error {
	err := n.close()
	if n.ownedStorage != nil {
		err = errors.Join(err, n.ownedStorage.Close())
	}
	return err
}

// CreateChannels assigns keys to channels and records them for the framer. It returns
// the channels with their keys, in the same order as the input.
func (n Node) CreateChannels(
	ctx context.Context,
	channels []channel.Channel,
) ([]channel.Channel, error) {
	allocated := slices.Clone(channels)
	for i, ch := range allocated {
		if ch.Key().Assigned() {
			continue
		}
		keys, err := n.Channel.Allocate(ctx, 1, ch.Key().Free())
		if err != nil {
			return nil, err
		}
		allocated[i].RawKey = keys[0]
	}
	n.records.add(allocated)
	return allocated, nil
}

// NewNode opens a Node and registers its teardown via testutil.DeferClose. It must be
// called from within a Ginkgo node; use OpenNode from plain Go tests and benchmarks.
// The Node runs until the teardown, even when ctx ends first.
func NewNode(ctx context.Context, overrides ...distribution.LayerConfig) Node {
	ginkgo.GinkgoHelper()
	return testutil.DeferClose(openNode(ctx, ginkgo.GinkgoT().Context(), overrides...))
}

// NewUpgradedNode opens a Node as NewNode does, over the storage that a Core of v0.62
// left. Once the service layer opens on the Node, each key that the Node gives to a
// channel counts as one that the old Core gave (channel.Service.IssuedAtFirstOpen).
func NewUpgradedNode(ctx context.Context) Node {
	ginkgo.GinkgoHelper()
	store := testutil.DeferClose(
		storagetestutil.OpenLayer(ginkgo.GinkgoT().Context()),
	)
	value := binary.LittleEndian.AppendUint64(nil, math.MaxInt64)
	for _, counter := range []string{"leasedCounter", "counter.free", "counter.clock"} {
		record := "1.distribution.channel." + counter + ".firstOpen"
		gomega.Expect(store.KV.Set(ctx, []byte(record), value)).To(gomega.Succeed())
	}
	store.TS.SetRecordedClocks(nil)
	return NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
}

// OpenNode opens a Node. The overrides are layered on top of the base
// distribution.LayerConfig. The Node opens its own storage layer unless an override
// passes one, which the caller then closes and runs. The Node runs until Close or until
// ctx ends, so ctx must outlive the Node. The caller closes the returned Node.
func OpenNode(ctx context.Context, overrides ...distribution.LayerConfig) Node {
	ginkgo.GinkgoHelper()
	return openNode(ctx, ctx, overrides...)
}

func openNode(
	ctx context.Context,
	life context.Context,
	overrides ...distribution.LayerConfig,
) Node {
	ginkgo.GinkgoHelper()
	var (
		n      Node
		clocks *channel.ClockLease
	)
	for _, o := range overrides {
		if o.Storage != nil {
			n.Storage = o.Storage
		}
	}
	if n.Storage == nil {
		clocks = testutil.MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
			ErrorHandler: func(err error) { panic(err) },
		}))
		owned := storagetestutil.OpenLayer(life, storage.LayerConfig{
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		})
		n.Storage, n.ownedStorage = owned.Layer, owned
		// A new store records no index channel. The channel service of a whole Core
		// tells storage so, and a write of a stored channel fails until then.
		n.Storage.TS.SetRecordedClocks(nil)
	}
	addr := address.Address("localhost:0")
	cfg := distribution.LayerConfig{Storage: n.Storage, AdvertiseAddress: addr}
	cfgs := append([]distribution.LayerConfig{cfg}, overrides...)
	n.Layer = testutil.MustSucceed(distribution.OpenLayer(ctx, cfgs...))
	if clocks != nil {
		clocks.Bind(n.Channel)
	}
	n.records = &records{byKey: make(map[channel.Key]channel.Channel)}
	n.Framer.SetChannelResolver(n.records)
	n.Framer.SetClocks(n.records)
	stop := testutil.GoRun(life, n.Run)
	n.close = func() error { return errors.Join(stop(), n.Layer.Close(life)) }
	return n
}
