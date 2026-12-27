// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
)

// readsOf matches each ReadAt of the file at path.
func readsOf(path string) Match {
	return func(c *Call) bool { return c.Op == OpReadAt && c.Path == path }
}

// badRead is a rule that passes the bytes from at on to damage, in the first ReadAt of
// the file at path that covers at.
func badRead(path string, at int64, damage func(b []byte)) (Match, Do) {
	var done atomic.Bool
	return readsOf(path), func(c *Call, next func() error) error {
		err := next()
		if at >= c.Offset && at < c.Offset+int64(len(c.Data)) &&
			done.CompareAndSwap(false, true) {
			damage(c.Data[at-c.Offset:])
		}
		return err
	}
}

// flipByte damages the first byte of b.
func flipByte(b []byte) { b[0] ^= 0xFF }

// zeroBytes damages each byte of b.
func zeroBytes(b []byte) { clear(b) }

// unsteady returns fs with a file at path whose reads never agree: each one flips its
// bytes by another mask.
func unsteady(fs xfs.FS, path string) xfs.FS {
	GinkgoHelper()
	var reads atomic.Int64
	disk := Intercept(fs)
	disk.Add(readsOf(path), func(c *Call, next func() error) error {
		err := next()
		mask := byte(reads.Add(1))
		for i := range c.Data {
			c.Data[i] ^= mask
		}
		return err
	})
	return disk
}
