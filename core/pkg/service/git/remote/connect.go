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
	"context"
	"crypto/tls"
	"net/http"
	"net/url"
	"time"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	servicetls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// tokenMargin is how long before a token of a GitHub App ends that the Core asks for
// the next one.
const tokenMargin = 5 * time.Minute

// target is what a fetch or a push needs, read in one snapshot.
type target struct {
	remote Remote
	url    *url.URL
	// secret is the value of the secret of the credential.
	secret []byte
	// tls is nil for a remote over SSH.
	tls *tls.Config
	// head is the commit that the last fetch brought, or none.
	head git.Hash
}

// read reads the remote and its credential. It returns false when the Core has no
// remote. It returns the remote beside an error in its credential.
func (s *Service) read(ctx context.Context) (t target, exists bool, err error) {
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		err := s.NewRetrieve().Entry(&t.remote).Exec(ctx, snap)
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		exists = true
		if t.url, err = url.Parse(t.remote.URL); err != nil {
			return err
		}
		key := credential(t.remote)
		values, err := s.cfg.Secret.Reveal(ctx, snap, key)
		if err != nil {
			return err
		}
		t.secret = values[key]
		if settings, ok := transport(t.remote); ok {
			if t.tls, err = servicetls.ClientConfig(
				ctx,
				snap,
				s.cfg.Certificate,
				settings,
			); err != nil {
				return err
			}
		}
		t.head, err = s.cfg.Git.NewReader(snap).RemoteHead(ctx, t.remote.Branch)
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		return err
	})
	return t, exists, err
}

// credential returns the key of the secret that r connects with.
func credential(r Remote) secret.Key {
	switch auth := r.Auth.Variant.(type) {
	case GithubAppAuth:
		return auth.PrivateKey
	case GitlabTokenAuth:
		return auth.Token
	case TokenAuth:
		return auth.Token
	case SSHAuth:
		return auth.PrivateKey
	default:
		return secret.Key{}
	}
}

// cachedToken is a token of a GitHub App with what the Core asked it for.
type cachedToken struct {
	host.Token
	url, clientID, privateKey string
	access                    host.Access
}

// connect opens a session with the remote through viaSSH or viaHTTPS. access is what
// the session does. client is nil for a remote over SSH.
func (f *fetcher) connect[S any](
	ctx context.Context,
	client *http.Client,
	t target,
	access host.Access,
	viaSSH func(context.Context, *url.URL, host.Key, host.Dialer) (S, error),
	viaHTTPS func(
		context.Context, *http.Client, *url.URL, host.Password,
	) (S, error),
) (session S, err error) {
	var password host.Password
	switch auth := t.remote.Auth.Variant.(type) {
	case SSHAuth:
		return viaSSH(
			ctx,
			t.url,
			host.Key{Private: t.secret, Host: auth.HostKey},
			host.Dialer{Silence: f.cfg.Silence},
		)
	case GithubAppAuth:
		if password, err = f.appToken(
			ctx, client, t, auth.ClientID, access,
		); err != nil {
			return session, err
		}
	case GitlabTokenAuth:
		// GitLab reads only the token and takes any user name.
		password = host.Password{Username: "oauth2", Password: string(t.secret)}
	case TokenAuth:
		password = host.Password{Username: auth.Username, Password: string(t.secret)}
	}
	session, err = viaHTTPS(ctx, client, t.url, password)
	if errors.Is(err, host.ErrCredential) {
		// GitHub can end the token of an App early, so the next fetch asks for another.
		f.token = cachedToken{}
	}
	return session, err
}

// appToken returns the token of the App in t, and asks GitHub for one when the last one
// is about to end or was for something else.
func (f *fetcher) appToken(
	ctx context.Context,
	client *http.Client,
	t target,
	clientID string,
	access host.Access,
) (host.Password, error) {
	next := cachedToken{
		url:        t.remote.URL,
		clientID:   clientID,
		privateKey: string(t.secret),
		access:     access,
	}
	now := f.cfg.Now().Time()
	if f.token.url == next.url && f.token.clientID == next.clientID &&
		f.token.privateKey == next.privateKey &&
		(f.token.access == next.access || f.token.access == host.Write) &&
		now.Before(f.token.Expires.Add(-tokenMargin)) {
		return f.token.Password, nil
	}
	app := host.App{ClientID: clientID, PrivateKey: t.secret}
	var err error
	if next.Token, err = app.Token(ctx, client, t.url, access, now); err != nil {
		return host.Password{}, err
	}
	f.token = next
	return next.Password, nil
}
