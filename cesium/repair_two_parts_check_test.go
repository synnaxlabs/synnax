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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair check of a bad part beside a good part", func() {
	It("Should keep the samples and the delete of the good part after the repair",
		func(ctx SpecContext) {
			r := createPartRoot(ctx)
			Expect(r.write(ctx, 20, 21, 22)).To(Succeed())
			Expect(r.delete(ctx, 21, 22)).To(Succeed())
			second := checkpoint.PartName(2)
			for range 4 {
				if MustSucceed(r.Exists(second)) {
					break
				}
				r.switchLog(ctx)
			}
			Expect(r.Exists(second)).To(BeTrue())
			Expect(r.Exists(partFile)).To(BeTrue())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 20, 22}))
			r.close(ctx)
			r.fail(partFile)
			rep := MustSucceed(cesium.Repair(
				ctx,
				"",
				func(cesium.Report) bool { return true },
				cesium.WithFS(r.unreadFS), heldIdentity(r.unreadFS),
				cesium.WithPointerLog(),
				cesium.WithClock(r.clock),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithPartSize(telem.Byte),
			))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.BadParts).To(ConsistOf(HaveField("ID", uint64(1))))
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{20, 22}))
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{20, 22}))
			Expect(r.failures()).To(BeEmpty())
		},
	)
})
