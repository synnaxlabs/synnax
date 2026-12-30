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
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/kv"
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
	cfg := storage.LayerConfig{Dirname: GinkgoT().TempDir(), Version: "0.0.0"}
	keep := func(context.Context, kv.DB) error { return nil }
	Expect(storage.Rebuild(ctx, storage.RebuildConfig{
		Backup:       bytes.NewReader(backup),
		Confirm:      func() bool { return true },
		CheckStore:   keep,
		ChangeStore:  keep,
		WriteKeyFile: func() error { return nil },
		KeyFilename:  "secrets.key",
	}, cfg)).To(BeTrue())
	node, _ := nodeOn(ctx, cfg)
	return serve(ctx, node, name, &line{})
}
