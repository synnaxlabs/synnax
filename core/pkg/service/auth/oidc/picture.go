// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oidc

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http/outbound"
	"golang.org/x/oauth2"
)

// ErrNoPicture is returned for an account that has no picture at its provider.
var ErrNoPicture = errors.New("the account has no picture")

// maxAnswerInError is how many bytes of a provider's answer an error repeats.
const maxAnswerInError = 200

// login is what the Core keeps of a login, in memory, to read the account's picture.
type login struct {
	provider *gooidc.Provider
	// token is the access token.
	token string
}

// CopyPicture hands account to [ServiceConfig.CopyPicture], unless the pictures of its
// provider are disabled or the provider has no way to send one. Authenticate calls it.
// Call it after the commit of any other transaction that logs an account in.
func (s *Service) CopyPicture(link Link, account Account) {
	if s.cfg.CopyPicture == nil || s.providers[account.Provider].PicturesDisabled {
		return
	}
	if account.picture == "" && account.login.provider.UserInfoEndpoint() == "" {
		return
	}
	s.cfg.CopyPicture(link, account)
}

// DownloadPicture downloads the picture of an account that Verify returned, in the
// format that its provider serves. It asks the userinfo endpoint for a picture that
// the ID token did not name, and returns [ErrNoPicture] when that names none either.
// The picture's URL comes from outside, so only the provider itself can be on a private
// network. It takes at most 10 seconds and 5 MB.
func (a Account) DownloadPicture(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	issuer, err := url.Parse(a.Issuer)
	if err != nil {
		return nil, err
	}
	trusted := []*url.URL{issuer}
	var userInfo *url.URL
	if raw := a.login.provider.UserInfoEndpoint(); raw != "" {
		if userInfo, err = url.Parse(raw); err != nil {
			return nil, err
		}
		// The discovery document names the endpoint, so it can be on site too, but
		// plain HTTP is only for the issuer.
		onSite := *userInfo
		onSite.Scheme = "https"
		trusted = append(trusted, &onSite)
	}
	client, err := outbound.NewClient(outbound.ClientConfig{Trusted: trusted})
	if err != nil {
		return nil, err
	}
	picture := a.picture
	if picture == "" {
		if userInfo == nil {
			return nil, errors.Newf(
				"provider %q sent no picture claim and has no userinfo endpoint",
				a.Provider,
			)
		}
		if picture, err = a.askPicture(ctx, client); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, picture, http.NoBody)
	if err != nil {
		return nil, err
	}
	// Some providers, such as Microsoft, serve pictures from the server of the userinfo
	// endpoint and need the token there. No other server gets it.
	if userInfo != nil && outbound.Origin(req.URL) == outbound.Origin(userInfo) {
		req.Header.Set("Authorization", "Bearer "+a.login.token)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(res.Body)
	if err = errors.Combine(err, res.Body.Close()); err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, errors.Newf("the picture's server answered %s", res.Status)
	}
	return data, nil
}

// askPicture asks the userinfo endpoint for the `picture` claim.
func (a Account) askPicture(ctx context.Context, client *http.Client) (string, error) {
	info, err := a.login.provider.UserInfo(
		gooidc.ClientContext(ctx, client),
		oauth2.StaticTokenSource(&oauth2.Token{AccessToken: a.login.token}),
	)
	if err != nil {
		return "", a.login.cut(err)
	}
	// OpenID Connect requires this check, since the answer need not be signed.
	if info.Subject != a.ID {
		return "", errors.New("the userinfo answer is about another account")
	}
	var claims struct {
		Picture string `json:"picture"`
	}
	if err = info.Claims(&claims); err != nil {
		return "", err
	}
	if claims.Picture == "" {
		return "", ErrNoPicture
	}
	return claims.Picture, nil
}

// cut shortens an error that repeats the provider's whole answer, and takes the token
// out of it, so a log holds neither.
func (l login) cut(err error) error {
	if _, ok := errors.AsType[*url.Error](err); ok {
		return err
	}
	msg := strings.ReplaceAll(err.Error(), l.token, "[token]")
	return errors.New(strings.ToValidUTF8(msg[:min(len(msg), maxAnswerInError)], ""))
}
