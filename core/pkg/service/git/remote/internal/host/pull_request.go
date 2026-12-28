// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host

import (
	"net/url"
	"strings"
)

// PullRequestURL returns the address of the page on which a person opens a pull request
// from branch into another one, or "" when it knows none. GitHub documents that
// address, and isGitHub names a GitHub Enterprise Server. Other hosts can print it in
// words, what they say about a push. Only an address on the host of repository counts.
func PullRequestURL(
	repository *url.URL,
	isGitHub bool,
	into, branch, words string,
) string {
	name := pageHost(strings.ToLower(repository.Hostname()))
	if !isGitHub && !isGitHubCloud(name) {
		for word := range strings.FieldsSeq(words) {
			page, err := url.Parse(word)
			if err == nil && page.Scheme == "https" &&
				strings.EqualFold(page.Hostname(), name) {
				return page.String()
			}
		}
		return ""
	}
	owner, repo, err := ParseGitHubPath(repository.Path)
	if err != nil {
		return ""
	}
	page := url.URL{
		Scheme: "https",
		Host:   name,
		Path: "/" + owner + "/" + repo + "/compare/" +
			into + "..." + branch,
		RawQuery: "quick_pull=1",
	}
	if repository.Scheme == "https" {
		page.Host = repository.Host
	}
	return page.String()
}

// pageHost returns the host with the pages of the repositories on the host with name,
// in lower case. The two differ where a service takes SSH on the port of HTTPS.
func pageHost(name string) string {
	switch name {
	case "ssh.github.com":
		return "github.com"
	case "altssh.gitlab.com":
		return "gitlab.com"
	case "altssh.bitbucket.org":
		return "bitbucket.org"
	default:
		return name
	}
}
