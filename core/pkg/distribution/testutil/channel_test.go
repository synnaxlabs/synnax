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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
)

var _ = Describe("ChannelKeys", func() {
	It("Should return the key of each channel", func() {
		channels := []channel.Channel{
			{RawKey: channel.NewKey(node.Key(1), 1)},
			{RawKey: channel.NewKey(node.Key(1), 2)},
		}
		Expect(testutil.ChannelKeys(channels)).To(Equal(channel.Keys{
			channel.NewKey(node.Key(1), 1),
			channel.NewKey(node.Key(1), 2),
		}))
	})
})
