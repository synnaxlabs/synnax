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
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair check of two parts whose segments touch", func() {
	It("Should keep both segments when no head passes", func(ctx SpecContext) {
		r := createPartRoot(ctx)
		// One sample a nanosecond after the last sample of part 1, in a new segment.
		at := 12*telem.SecondTS + 1
		Expect(write(ctx, r.db, at, telem.MultiFrame(
			[]cesium.ChannelKey{1, 2},
			[]telem.Series{telem.NewSeriesV(at), telem.NewSeriesV[int64](12)},
		), partChannels...)).To(Succeed())
		second := checkpoint.PartName(2)
		for range 4 {
			if MustSucceed(r.Exists(second)) {
				break
			}
			r.switchLog(ctx)
		}
		Expect(r.Exists(second)).To(BeTrue())
		Expect(r.Exists(partFile)).To(BeTrue())
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 12}))
		// The caller still holds the identity once the heads are lost, as a Core does.
		held := r.db.Identity().DB
		r.close(ctx)
		for _, info := range MustSucceed(r.List("")) {
			if !strings.HasSuffix(info.Name(), ".head") {
				continue
			}
			f := MustSucceed(r.Open(info.Name(), os.O_RDWR))
			b := make([]byte, 1)
			MustSucceed(f.ReadAt(b, 40))
			b[0] ^= 0xFF
			MustSucceed(f.WriteAt(b, 40))
			Expect(f.Close()).To(Succeed())
		}
		rep := MustSucceed(cesium.Repair(
			ctx,
			"",
			func(cesium.Report) bool { return true },
			cesium.WithFS(r.unreadFS), cesium.WithIdentity(held),
			cesium.WithPointerLog(),
			cesium.WithClock(r.clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		))
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.Unrecovered).To(BeEmpty())
		Expect(rep.Removed).To(BeEmpty())
		r.open(ctx)
		Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 12}))
		Expect(r.failures()).To(BeEmpty())
	})
})
