// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin"
)

// DescribePlugin adds the specs that p has name, domains, and requires. A nil requires
// matches a plugin with no dependencies.
func DescribePlugin(p plugin.Plugin, name string, domains, requires []string) {
	ginkgo.GinkgoHelper()
	ginkgo.Describe("Plugin Interface", func() {
		ginkgo.It("Should have its name, domains, and dependencies", func() {
			gomega.Expect(p.Name()).To(gomega.Equal(name))
			gomega.Expect(p.Domains()).To(gomega.Equal(domains))
			if requires == nil {
				gomega.Expect(p.Requires()).To(gomega.BeNil())
				return
			}
			gomega.Expect(p.Requires()).To(gomega.Equal(requires))
		})
	})
}
