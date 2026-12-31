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
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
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
// client connects with d, uses the proxy of the environment, and follows a redirect of
// a GET only inside the origin of the first request. It fails with ErrSilent when the
// host is silent for too long. The caller closes its idle connections.
func NewClient(cfg *tls.Config, d Dialer) *http.Client {
	return &http.Client{
		CheckRedirect: checkRedirect,
		Transport: &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			TLSClientConfig: cfg,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				return d.dial(ctx, address)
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

// OpenHTTPSPush is OpenHTTPS for a push.
func OpenHTTPSPush(
	ctx context.Context,
	client *http.Client,
	repository *url.URL,
	credential Password,
) (*PushSession, error) {
	return newPushSession(ctx, &httpsReceiver{
		client: client, repository: repository, credential: credential,
	})
}

// httpsReceiver speaks to git-receive-pack on the host. The one of go-git never reads
// what the host says after its report, and never closes the answer.
type httpsReceiver struct {
	client     *http.Client
	repository *url.URL
	credential Password
}

var _ receiver = (*httpsReceiver)(nil)

// AdvertisedReferencesContext implements receiver.
func (r *httpsReceiver) AdvertisedReferencesContext(
	ctx context.Context,
) (_ *packp.AdvRefs, err error) {
	address := r.repository.JoinPath("info", "refs")
	address.RawQuery = "service=" + transport.ReceivePackServiceName
	res, err := r.do(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, res.Body.Close()) }()
	refs := packp.NewAdvRefs()
	if err = refs.Decode(res.Body); err != nil {
		return nil, err
	}
	transport.FilterUnsupportedCapabilities(refs.Capabilities)
	// A host can redirect to another address of its own, as GitLab does for one without
	// .git, but it takes a push only there.
	r.repository = res.Request.URL.JoinPath("..", "..")
	r.repository.RawQuery = ""
	return refs, nil
}

func (r *httpsReceiver) receivePack(
	ctx context.Context,
	write func(io.Writer) error,
	read func(io.Reader) error,
) (err error) {
	// Some hosts and proxies take no request of unknown length.
	var request bytes.Buffer
	if err = write(&request); err != nil {
		return err
	}
	address := r.repository.JoinPath(transport.ReceivePackServiceName)
	res, err := r.do(ctx, http.MethodPost, address, &request)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, res.Body.Close()) }()
	return read(io.LimitReader(res.Body, maxAnswer))
}

// do sends one request and returns an answer of success, whose body the caller closes.
func (r *httpsReceiver) do(
	ctx context.Context,
	method string,
	address *url.URL,
	body io.Reader,
) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, address.String(), body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(r.credential.Username, r.credential.Password)
	req.Header.Set("User-Agent", capability.DefaultAgent())
	if method == http.MethodPost {
		const content = "application/x-" + transport.ReceivePackServiceName
		req.Header.Set("Accept", content+"-result")
		req.Header.Set("Content-Type", content+"-request")
	}
	res, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if err = githttp.NewErr(res); err != nil {
		return nil, err
	}
	return res, nil
}

// Close implements receiver. Each answer closes its own connection.
func (*httpsReceiver) Close() error { return nil }
