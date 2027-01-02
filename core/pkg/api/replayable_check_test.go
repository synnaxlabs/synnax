// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
)

var _ = Describe("Check: the replayable routes", func() {
	var routes []bind.Route
	BeforeEach(func() {
		var res connectivity.CheckResponse
		Expect(post(
			rootToken,
			"/api/v1/connectivity/check",
			connectivity.CheckRequest{},
			&res,
		)).To(Succeed())
		routes = res.ReplayableRoutes
		Expect(routes).ToNot(BeEmpty())
	})

	DescribeTable("Should list a route that only reads, with no key",
		func(path string) {
			Expect(routes).To(ContainElement(bind.Route{Path: path}))
		},
		Entry("the impact plan", "/impact/plan"),
		Entry("the group retrieve", "/group/retrieve"),
		Entry("the count of limited channels", "/channel/count-limited"),
		Entry("the count of channels in groups", "/channel/count-within"),
	)

	DescribeTable("Should not list a route that writes",
		func(path string) {
			Expect(routes).ToNot(ContainElement(HaveField("Path", path)))
		},
		Entry("the impact apply", "/impact/apply"),
		Entry("the group dispatch", "/group/dispatch"),
		Entry("the channel dispatch", "/channel/dispatch"),
	)
})
