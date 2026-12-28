// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host_test

import (
	"net/url"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("PullRequestURL", func() {
	const github = "https://github.com/fridge/rig/compare/main...synnax/ab12?quick_pull=1"
	page := func(repository string, isGitHub bool, into, words string) string {
		GinkgoHelper()
		return host.PullRequestURL(
			MustSucceed(url.Parse(repository)), isGitHub, into, "synnax/ab12", words,
		)
	}

	DescribeTable("Should give the page of GitHub",
		func(repository string, isGitHub bool, expected string) {
			Expect(page(repository, isGitHub, "main", "")).To(Equal(expected))
		},
		Entry("over HTTPS", "https://github.com/fridge/rig.git", false, github),
		Entry("over SSH", "ssh://git@github.com:22/fridge/rig.git", false, github),
		Entry("over SSH on the port of HTTPS",
			"ssh://git@ssh.github.com:443/fridge/rig.git", false, github),
		Entry(
			"with data residency",
			"https://fridge.ghe.com/fridge/rig",
			false,
			"https://fridge.ghe.com/fridge/rig/compare/main...synnax/ab12?quick_pull=1",
		),
		Entry("of an own server", "https://git.example.com:8443/fridge/rig.git", true,
			"https://git.example.com:8443/fridge/rig/compare/main...synnax/ab12"+
				"?quick_pull=1"),
		Entry("for a path of another form", "https://github.com/rig.git", false, ""),
	)

	It("Should escape the name of a branch", func() {
		Expect(page("https://github.com/fridge/rig.git", false, "rig#1?", "")).
			To(HaveSuffix("/compare/rig%231%3F...synnax/ab12?quick_pull=1"))
	})

	DescribeTable("Should give the page that another host names",
		func(words, expected string) {
			Expect(
				page("ssh://git@git.example.com/fridge/rig.git", false, "main", words),
			).
				To(Equal(expected))
		},
		Entry("in a sentence",
			"To create a merge request, visit: https://git.example.com/new?b=ab12 Bye",
			"https://git.example.com/new?b=ab12"),
		Entry("of another host", "See https://ads.example.org/new", ""),
		Entry("with no TLS", "See http://git.example.com/new", ""),
		Entry("that is no address", "See https://%zz and git.example.com", ""),
		Entry("in no words", "", ""),
	)

	DescribeTable("Should give the page of a service over SSH on the port of HTTPS",
		func(repository, words, expected string) {
			Expect(page(repository, false, "main", words)).To(Equal(expected))
		},
		Entry("of GitLab",
			"ssh://git@altssh.gitlab.com:443/fridge/rig.git",
			"visit: https://gitlab.com/fridge/rig/-/merge_requests/new",
			"https://gitlab.com/fridge/rig/-/merge_requests/new"),
		Entry("of Bitbucket",
			"ssh://git@altssh.bitbucket.org:443/fridge/rig.git",
			"visit: https://bitbucket.org/fridge/rig/pull-requests/new",
			"https://bitbucket.org/fridge/rig/pull-requests/new"),
	)
})
