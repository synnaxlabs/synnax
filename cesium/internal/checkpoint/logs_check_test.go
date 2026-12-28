// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: logs while heads fail", func() {
	It("Should keep a complete older head and its logs after a failed head whose "+
		"removal failed", func() {
		fs := Intercept(xfs.NewMem())
		for _, g := range []uint64{1, 2, 3} {
			Expect(log.Prepare(fs, g, logSize)).To(Succeed())
		}
		Expect(checkpoint.Write(fs, db, 1, &state.Snapshot{Sequence: 1})).To(Succeed())
		failSync(fs, named(checkpoint.Name(2)), 1)
		var removed atomic.Bool
		fs.Add(
			func(c *Call) bool {
				return c.Op == OpRemove && c.Path == checkpoint.Name(2)
			},
			func(_ *Call, next func() error) error {
				if removed.CompareAndSwap(false, true) {
					return errRemove
				}
				return next()
			},
		)
		// head runs an owner over fs for the head of generation until Close, and
		// returns the error that the owner reports for that head.
		head := func(generation uint64) error {
			GinkgoHelper()
			failed := &calls{}
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   failed.on,
				Executor:   goExec,
			}))
			c.Head(generation, sample(2))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			c.Run(ctx)
			failed.mu.Lock()
			defer failed.mu.Unlock()
			for _, g := range failed.generations {
				Expect(g).To(Equal(generation))
			}
			return errors.Join(failed.errs...)
		}
		Expect(head(2)).To(MatchError(errSync))
		Expect(head(3)).To(Succeed())
		Expect(readErr(fs, 3)).To(Succeed())
		// Recovery falls back to the head before the newest when the newest fails on
		// two reads. One older head must pass, with every log from it on.
		var passed []uint64
		for _, g := range []uint64{1, 2} {
			if readErr(fs, g) == nil {
				passed = append(passed, g)
			}
		}
		Expect(passed).ToNot(BeEmpty())
		for g := passed[len(passed)-1]; g <= 3; g++ {
			Expect(MustSucceed(fs.Exists(log.Name(g)))).To(BeTrue())
		}
	})
})
