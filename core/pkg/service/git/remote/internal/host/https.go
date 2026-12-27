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
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http/outbound"
)

// maxRedirects bounds the redirects that one request follows.
const maxRedirects = 5

// ErrRedirect is returned when the host sends a request to another host. The client
// does not follow, because the new host would then choose what the Core fetches.
var ErrRedirect = errors.New("the host redirects to another address")

// NewClient returns an HTTP client for one host, which it trusts as cfg says. The
// client uses the proxy of the environment, follows a redirect of a GET only inside the
// origin of the first request, and fails with ErrSilent when the host is silent for the
// given time. The caller closes its idle connections.
func NewClient(cfg *tls.Config, silence time.Duration) *http.Client {
	return &http.Client{
		CheckRedirect: checkRedirect,
		Transport: &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			TLSClientConfig: cfg,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				return dial(ctx, silence, address)
			},
		},
	}
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errors.Newf("over %d redirects", maxRedirects)
	}
	to := outbound.Origin(req.URL)
	if via[0].Method != http.MethodGet || to != outbound.Origin(via[0].URL) {
		return errors.Wrap(ErrRedirect, to)
	}
	return nil
}

// Password is a user name and a password or token.
type Password struct {
	Username string
	Password string
}

// OpenHTTPS opens a session with the repository at the address repository, over the
// client from NewClient.
func OpenHTTPS(
	ctx context.Context,
	client *http.Client,
	repository *url.URL,
	credential Password,
) (*Session, error) {
	endpoint, err := transport.NewEndpoint(repository.String())
	if err != nil {
		return nil, err
	}
	// checkRedirect sets the rule for redirects.
	git := githttp.NewClientWithOptions(client, &githttp.ClientOptions{
		RedirectPolicy: githttp.FollowRedirects,
	})
	p, err := git.NewUploadPackSession(
		endpoint,
		&githttp.BasicAuth{
			Username: credential.Username,
			Password: credential.Password,
		},
	)
	if err != nil {
		return nil, err
	}
	return newSession(ctx, p)
}
