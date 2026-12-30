// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// disk is a disk of 1 TB in memory, which is empty while full is false.
type disk struct {
	vfs.FS
	full atomic.Bool
}

// GetDiskUsage implements vfs.FS.
func (d *disk) GetDiskUsage(string) (vfs.DiskUsage, error) {
	usage := vfs.DiskUsage{TotalBytes: uint64(telem.Terabyte)}
	if !d.full.Load() {
		usage.AvailBytes = usage.TotalBytes
	}
	return usage, nil
}

// OpenOnDisk opens a Core as Open does, on a disk that setFull fills and empties.
func OpenOnDisk(ctx context.Context) (c Core, setFull func(full bool)) {
	GinkgoHelper()
	node, setFull := nodeOnDisk(ctx)
	return open(ctx, node), setFull
}

func nodeOnDisk(ctx context.Context) (n testutil.Node, setFull func(full bool)) {
	GinkgoHelper()
	d := &disk{FS: vfs.NewMem()}
	n, layer := nodeOn(ctx, storage.LayerConfig{
		Dirname: "data", Version: "0.0.0", KVFS: d, TSFS: xfs.NewMem(),
	})
	return n, func(full bool) {
		GinkgoHelper()
		d.full.Store(full)
		Eventually(layer.DiskFull).WithTimeout(15 * time.Second).Should(Equal(full))
	}
}

// nodeOn opens a node on the storage that cfg describes.
func nodeOn(
	ctx context.Context,
	cfg storage.LayerConfig,
) (testutil.Node, *storage.Layer) {
	GinkgoHelper()
	clocks := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	cfg.ClockKeys = func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
		keys, err := clocks.Take(ctx, n)
		return keys.Uint32(), err
	}
	layer := MustOpenContext(storage.OpenLayer(ctx, cfg))
	StartRun(layer.Run)
	n := testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer})
	clocks.Bind(n.Channel)
	return n, layer
}
