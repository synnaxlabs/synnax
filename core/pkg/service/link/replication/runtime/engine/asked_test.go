// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
)

var _ = Describe("Asked", func() {
	all := func(channel.Key) bool { return true }

	It("Should hold the channels that it got", func() {
		a := engine.NewAsked(3, 1)
		a.Add(2, 3)
		Expect(a.Keep(all)).To(Equal(channel.Keys{1, 2, 3}))
		Expect(a.Contains(2)).To(BeTrue())
		Expect(a.Contains(4)).To(BeFalse())
	})

	It("Should drop the channels that are not kept", func() {
		a := engine.NewAsked(1, 2, 3)
		Expect(a.Keep(func(key channel.Key) bool { return key != 2 })).
			To(Equal(channel.Keys{1, 3}))
		Expect(a.Keep(all)).To(Equal(channel.Keys{1, 3}))
	})
})
