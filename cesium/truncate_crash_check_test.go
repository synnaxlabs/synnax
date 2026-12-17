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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a crash at any step of the truncation of channels to their "+
	"index", func() {
	It("Should keep the cut bytes of each channel in a quarantine file", func(
		ctx SpecContext,
	) {
		const idx = cesium.ChannelKey(1)
		data := []cesium.ChannelKey{2, 3}
		// quarantined returns the bytes of each quarantine file of the channel.
		quarantined := func(disk xfs.FS, key cesium.ChannelKey) [][]byte {
			GinkgoHelper()
			names := filesEnding(disk, key, ".truncated")
			contents := make([][]byte, 0, len(names))
			for _, name := range names {
				contents = append(contents, MustSucceed(xfs.ReadFile(
					disk,
					strconv.Itoa(int(key))+"/"+name,
				)))
			}
			return contents
		}
		disk := crashBeforeIndexSave(ctx, idx, data...)
		m := &createImager{disk: disk}
		m.armed.Store(true)
		db, errs := openCollecting(ctx, createImageFS{FS: disk, m: m})
		m.armed.Store(false)
		Expect(errs()).To(BeEmpty())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(m.err).ToNot(HaveOccurred())
		Expect(m.images).ToNot(BeEmpty())
		cut := telem.NewSeriesV[int64](13, 14, 15).Data
		for _, img := range m.images {
			db, errs := openCollecting(ctx, img.disk)
			Expect(errs()).To(BeEmpty(), "an Open after a crash at the %s", img.step)
			for _, key := range data {
				Expect(quarantined(img.disk, key)).To(
					ContainElement(cut),
					"channel %d lost its cut bytes after a crash at the %s",
					key,
					img.step,
				)
			}
			Expect(db.Close(ctx)).To(Succeed())
		}
	})
})
