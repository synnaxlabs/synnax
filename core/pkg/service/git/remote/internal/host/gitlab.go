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
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/synnaxlabs/x/errors"
)

// GitLabExpiry asks the GitLab that holds repository when token expires. It returns
// the zero time for a token with no end.
func GitLabExpiry(
	ctx context.Context,
	client *http.Client,
	repository *url.URL,
	token string,
) (time.Time, error) {
	self, err := call[struct {
		ExpiresAt *string `json:"expires_at"`
	}](
		ctx, client, http.MethodGet,
		"https://"+repository.Host+"/api/v4/personal_access_tokens/self",
		http.Header{"Private-Token": {token}}, nil,
	)
	if err != nil {
		return time.Time{}, errors.Wrap(err, "ask when the GitLab token expires")
	}
	if self.ExpiresAt == nil {
		return time.Time{}, nil
	}
	return time.Parse(time.DateOnly, *self.ExpiresAt)
}
