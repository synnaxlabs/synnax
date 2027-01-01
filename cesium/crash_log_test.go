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
	"context"
	"fmt"
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	. "github.com/synnaxlabs/x/testutil"
)

// runLog runs the harness on the pointer log, where a commit is durable once its writer
// closes, and returns its counts. A refusal is allowed only where the profile allows
// one, and only with the corruption error. NewCorruption allows no refused Open.
func runLog(
	ctx context.Context,
	ack crash.Ack,
	profile crash.Profile,
	ordered bool,
) crash.Result {
	GinkgoHelper()
	return runLogOn(ctx, openCrashEngine, ack, profile, ordered)
}

// runLogOn runs the harness as runLog does, on the engines of open.
func runLogOn(
	ctx context.Context,
	open func(
		ack crash.Ack,
		opts ...func() cesium.Option,
	) func(context.Context, xfs.FS) (crash.Engine, error),
	ack crash.Ack,
	profile crash.Profile,
	ordered bool,
) crash.Result {
	GinkgoHelper()
	opts := []func() cesium.Option{
		func() cesium.Option { return cesium.WithRandom(rand.NewPCG(1, 2)) },
		// The smallest log keeps the scan of the log at each recovery short.
		func() cesium.Option {
			return cesium.WithLogDeleteReserve(log.MinDeleteReserve)
		},
		func() cesium.Option { return cesium.WithLogFileSize(8 * log.MinDeleteReserve) },
	}
	if faultsReads(profile) {
		opts = append(opts, cesium.WithReadsChecked)
	}
	return MustSucceed(crash.Run(ctx, crash.Config{
		Open:           open(ack, opts...),
		Commits:        8,
		Stride:         1,
		Profile:        profile,
		EntriesOrdered: ordered,
		Corrupt: func(err error) bool {
			// A torn tail does not refuse the open: Open hands it to the error handler
			// and goes on.
			if profile == crash.NewCorruption && errors.Is(err, errOpenRefused) {
				return false
			}
			return errors.Is(err, place.ErrCorrupt)
		},
	}))
}

// faultsReads reports whether profile corrupts or faults the bytes that a read returns.
// An unchecked read gives those bytes back as data, so the rule against wrong data
// holds under such a profile only with checked reads.
func faultsReads(profile crash.Profile) bool {
	switch profile {
	case crash.OldCorruption,
		crash.NewCorruption,
		crash.OneTimeReadFaults,
		crash.RepeatedReadFaults,
		crash.Mixed:
		return true
	case crash.Strict, crash.Partial, crash.SyncErrors, crash.FullDisk:
		return false
	default:
		panic(fmt.Sprintf("crash profile %d", profile))
	}
}

var _ = DescribeTable("Crash harness, pointer log",
	func(ctx SpecContext, ack crash.Ack, profile crash.Profile, ordered bool) {
		runLog(ctx, ack, profile, ordered)
	},
	Entry("Durable, Strict", crash.Durable, crash.Strict, false),
	Entry("Durable, Partial", crash.Durable, crash.Partial, false),
	Entry("Durable, OldCorruption", crash.Durable, crash.OldCorruption, false),
	Entry("Durable, NewCorruption", crash.Durable, crash.NewCorruption, false),
	Entry(
		"Durable, RepeatedReadFaults",
		crash.Durable,
		crash.RepeatedReadFaults,
		false,
	),
)

// Mixed joins the faults of Partial, SyncErrors, FullDisk, and OneTimeReadFaults, and
// stands in for their entries, so each of its runs must fire each of the four.
var _ = DescribeTable("Crash harness, pointer log, Mixed",
	func(ctx SpecContext, ack crash.Ack, ordered bool) {
		res := runLog(ctx, ack, crash.Mixed, ordered)
		Expect(res.Unsynced).To(BeNumerically(">", 0), "unsynced images")
		Expect(res.SyncErrors).To(BeNumerically(">", 0), "sync errors")
		Expect(res.FullDisk).To(BeNumerically(">", 0), "full disk")
		Expect(res.ReadFaults).To(BeNumerically(">", 0), "read faults")
	},
	Entry("Durable", crash.Durable, false),
	Entry("Durable, ordered", crash.Durable, true),
	Entry("Visible", crash.Visible, false),
)
