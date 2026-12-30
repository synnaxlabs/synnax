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
	"bytes"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
)

// Backup returns a backup of c, which holds its records and no samples.
func (c *Core) Backup(ctx context.Context) []byte {
	GinkgoHelper()
	var b bytes.Buffer
	Expect(c.Core.WriteBackup(ctx, &b)).To(Succeed())
	return b.Bytes()
}

// ServeRebuilt opens a Core as Serve does, which was rebuilt from backup. It has the
// records and the cluster key of the Core that made the backup.
func ServeRebuilt(ctx context.Context, name string, backup []byte) Core {
	GinkgoHelper()
	clocks := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	cfg := storage.LayerConfig{
		Dirname: GinkgoT().TempDir(),
		Version: "0.0.0",
		ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
			keys, err := clocks.Take(ctx, n)
			return keys.Uint32(), err
		},
	}
	keep := func(context.Context, kv.DB) error { return nil }
	Expect(storage.Rebuild(ctx, storage.RebuildConfig{
		Backup:       bytes.NewReader(backup),
		Confirm:      func() bool { return true },
		CheckStore:   keep,
		ChangeStore:  keep,
		WriteKeyFile: func() error { return nil },
		KeyFilename:  "secrets.key",
	}, cfg)).To(BeTrue())
	layer := MustOpenContext(storage.OpenLayer(ctx, cfg))
	StartRun(layer.Run)
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer})
	clocks.Bind(node.Channel)
	return serve(ctx, node, name, &line{})
}
