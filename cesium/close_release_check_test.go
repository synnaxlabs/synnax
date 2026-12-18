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
	"path"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
)

var _ = Describe("Check: Close while a removal releases its index", func() {
	DescribeTable(
		"Should keep a deleted index that a data channel still names",
		func(
			ctx SpecContext,
			open func(SpecContext, xfs.FS, cesium.ChannelKey) *cesium.DB,
		) {
			disk := xfs.NewMem()
			idx, data := createIndexed(ctx, disk)
			other, otherData := createIndexed(ctx, disk)
			// The removal of otherData closes this file when it releases other.
			release := newOpHold(func(op, name string) bool {
				return op == "close" &&
					name == path.Join(channelKeyToPath(other), "index.domain")
			})
			DeferCleanup(release.release)
			db := open(ctx, opHoldFS{FS: disk, holds: []*opHold{release}}, data)
			Expect(db.Delete([]cesium.ChannelKey{idx, other})).To(Succeed())
			release.armed.Store(true)
			Expect(db.Delete([]cesium.ChannelKey{otherData})).To(Succeed())
			Eventually(release.held).Should(BeClosed())
			closed := make(chan error, 1)
			go func() { closed <- db.Close(ctx) }()
			// Close can wait for the held removal, and a spec cannot see that wait.
			Consistently(func() (bool, error) {
				return disk.Exists(channelKeyToPath(idx))
			}).WithTimeout(500 * time.Millisecond).Should(BeTrue())
			release.release()
			Eventually(closed).Should(Receive(Succeed()))
			Expect(disk.Exists(channelKeyToPath(idx))).To(BeTrue())
			Expect(disk.Exists(channelKeyToPath(other))).To(BeFalse())
		},
		Entry("when the data channel is open", func(
			ctx SpecContext,
			fs xfs.FS,
			_ cesium.ChannelKey,
		) *cesium.DB {
			return openDBOnFS(ctx, fs)
		}),
		Entry("when Open skipped the data channel", func(
			ctx SpecContext,
			fs xfs.FS,
			data cesium.ChannelKey,
		) *cesium.DB {
			GinkgoHelper()
			setMeta(fs, data, map[string]any{"data_type": ""})
			db, errs := openReporting(ctx, fs)
			Expect(errs).To(Receive(beMarked(cesium.ErrMetaInvalid)))
			return db
		}),
	)
})
