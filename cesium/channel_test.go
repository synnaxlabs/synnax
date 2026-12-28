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
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var db *cesium.DB
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				db = mustOpenDBOnFS(ctx, openFS())
			})
			Describe("Variable Channel Lifecycle", func() {
				It("Should delete a variable channel", func(ctx SpecContext) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV("a", "bb"),
						},
					), withIndex(idx, data, telem.StringT)...)).To(Succeed())
					Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
					Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
						HaveField("Key", data),
						HaveField("Deleted", false),
					)))
				})
			})
		})
	}
})

// syncHold holds each file sync from its arm until its release.
type syncHold struct {
	armed   atomic.Bool
	once    sync.Once
	held    chan struct{}
	release chan struct{}
}

func (h *syncHold) wait() {
	if !h.armed.Load() {
		return
	}
	h.once.Do(func() { close(h.held) })
	<-h.release
}

// syncsIn matches the sync of each file below the directory of key.
func syncsIn(key cesium.ChannelKey) Match {
	dir := channelKeyToPath(key) + "/"
	return func(c *Call) bool {
		return c.Op == OpSync && strings.HasPrefix(c.Path, dir)
	}
}
