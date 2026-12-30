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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/testutil"
)

var _ = Describe("Test Util Test", func() {
	Describe("GenerateChannelKey", func() {
		It("Should generate a unique channel key every time it is called", func() {
			var (
				keys = make([]channel.Key, 1000)
				wg   = sync.WaitGroup{}
			)
			wg.Add(1000)
			for i := range 1000 {
				go func() {
					defer wg.Done()
					keys[i] = testutil.GenerateChannelKey()
				}()
			}

			wg.Wait()

			Expect(keys).To(HaveLen(1000))
			Expect(lo.Uniq(keys)).To(HaveLen(1000))
		})
	})

	Describe("Version", func() {
		It("Should give each data type the version", func() {
			version := testutil.Version(3)
			Expect(version(0)).To(Equal(uint16(3)))
			Expect(version(255)).To(Equal(uint16(3)))
		})
	})
})
