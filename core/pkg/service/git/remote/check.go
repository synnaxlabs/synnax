// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote

import (
	"net/url"
	"path"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// check returns a validation error with the path of a field when r passes the rules of
// the schema but cannot work. No error repeats the URL, which can hold a password that
// a person put there.
func check(r Remote) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return errors.Join(
		validate.PathedError(checkBranch(r.Branch), "branch"),
		validate.PathedError(checkFolder(r.Folder), "folder"),
		checkAuth(r),
	)
}

func checkBranch(branch string) error {
	if plumbing.NewBranchReferenceName(branch).Validate() != nil {
		return validate.Errorf("%q is not a branch name that Git accepts", branch)
	}
	return nil
}

func checkFolder(folder string) error {
	if folder == "" {
		return nil
	}
	if path.Clean(folder) != folder || path.IsAbs(folder) ||
		folder == "." || folder == ".." || strings.HasPrefix(folder, "../") ||
		strings.Contains(folder, "\\") {
		return validate.Errorf(
			"must be a path from the root of the repository, such as synnax/config",
		)
	}
	return nil
}

func checkAuth(r Remote) error {
	u, err := url.Parse(r.URL)
	if err != nil {
		return validate.PathedError(validate.Errorf("must be a valid address"), "url")
	}
	switch auth := r.Auth.Variant.(type) {
	case SSHAuth:
		if u.Scheme != "ssh" {
			return validate.PathedError(
				validate.Errorf("must start with ssh:// for a key"), "url",
			)
		}
		if _, err := host.ParseHostKey(auth.HostKey); err != nil {
			return validate.PathedError(err, "auth", "host_key")
		}
		return nil
	case GithubAppAuth:
		if _, _, err := host.ParseGitHubPath(u.Path); err != nil {
			return validate.PathedError(err, "url")
		}
	}
	if u.Scheme != "https" {
		return validate.PathedError(
			validate.Errorf("must start with https:// for a token or a GitHub App"),
			"url",
		)
	}
	return nil
}
