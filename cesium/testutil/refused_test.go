// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AppendRefusedSeal", func() {
	It("Should append an entry that an open refuses and a repair lists", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fs)))
		id := cesium.WithIdentity(db.Identity().DB)
		Expect(db.Close(ctx)).To(Succeed())
		testutil.AppendRefusedSeal(fs)
		Expect(cesium.Open(ctx, "", cesium.WithFS(fs), id)).Error().
			To(MatchError(cesium.ErrRecordRefused))
		rep := MustSucceed(cesium.Repair(
			ctx,
			"",
			func(cesium.Report) bool { return false },
			cesium.WithFS(fs),
			id,
		))
		Expect(rep.BadFrames).To(BeEmpty())
		Expect(rep.Skipped).To(HaveExactElements(HaveField("Kind", "Seal")))
	})
})
