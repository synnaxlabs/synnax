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

// DiskSize is the size of the disk of OpenOnDisk and ServeOnDisk.
const DiskSize = telem.Terabyte

// disk is a disk of DiskSize in memory with free bytes of free space.
type disk struct {
	vfs.FS
	free atomic.Uint64
}

// GetDiskUsage implements vfs.FS.
func (d *disk) GetDiskUsage(string) (vfs.DiskUsage, error) {
	return vfs.DiskUsage{TotalBytes: uint64(DiskSize), AvailBytes: d.free.Load()}, nil
}

// OpenOnDisk opens a Core as Open does, on an empty disk. setFree sets its free space,
// and returns once the Core knows.
func OpenOnDisk(ctx context.Context) (c Core, setFree func(telem.Size)) {
	GinkgoHelper()
	node, setFree := nodeOnDisk(ctx)
	return open(ctx, node), setFree
}

// ServeOnFS opens a Core as Serve does, whose samples are in fs.
func ServeOnFS(ctx context.Context, name string, fs xfs.FS) Core {
	GinkgoHelper()
	node, _ := nodeOn(ctx, storage.LayerConfig{
		Dirname: "data", Version: "0.0.0", KVFS: vfs.NewMem(), TSFS: fs,
	})
	return serve(ctx, node, name, &line{})
}

func nodeOnDisk(ctx context.Context) (n testutil.Node, setFree func(telem.Size)) {
	GinkgoHelper()
	d := &disk{FS: vfs.NewMem()}
	d.free.Store(uint64(DiskSize))
	n, layer := nodeOn(ctx, storage.LayerConfig{
		Dirname: "data", Version: "0.0.0", KVFS: d, TSFS: xfs.NewMem(),
	})
	return n, func(free telem.Size) {
		GinkgoHelper()
		d.free.Store(uint64(free))
		Eventually(func() telem.Size { return MustBeOK(layer.DiskSpace()).Free }).
			WithTimeout(15 * time.Second).
			Should(Equal(free))
		Eventually(layer.DiskFull).
			WithTimeout(15 * time.Second).
			Should(Equal(free <= MustBeOK(layer.DiskSpace()).Reserve))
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
