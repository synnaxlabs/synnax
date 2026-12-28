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
	"crypto/rsa"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// appSkew is how far in the past an App's JWT starts, for a Core whose clock is
	// ahead of GitHub's.
	appSkew = time.Minute
	// appLife is how long the JWT lives. GitHub refuses more than 10 minutes.
	appLife = 9 * time.Minute
	// appUsername is the user name of an installation token.
	appUsername = "x-access-token"
)

// App is a GitHub App.
type App struct {
	// ClientID is the client ID of the App.
	ClientID string
	// PrivateKey is the RSA private key of the App, as PEM.
	PrivateKey []byte
}

// Access is what a token lets its holder do with the contents of a repository.
type Access string

const (
	// Read is the right to fetch.
	Read Access = "read"
	// Write is the right to fetch and to push.
	Write Access = "write"
)

// Token is a password with an end.
type Token struct {
	Password
	// Expires is when the host stops to accept the token.
	Expires time.Time
}

// Token asks GitHub for a token of the App with access to the contents of repository
// and to nothing else. GitHub ends it after one hour. now is the time of the Core. It
// returns ErrCredential when GitHub refuses the App or the App lacks that access, and
// ErrRepository when the App is not installed on the repository.
func (a App) Token(
	ctx context.Context,
	client *http.Client,
	repository *url.URL,
	access Access,
	now time.Time,
) (Token, error) {
	owner, name, err := ParseGitHubPath(repository.Path)
	if err != nil {
		return Token{}, err
	}
	signed, err := a.sign(now)
	if err != nil {
		return Token{}, err
	}
	header := http.Header{
		"Accept":               {"application/vnd.github+json"},
		"Authorization":        {"Bearer " + signed},
		"X-Github-Api-Version": {"2022-11-28"},
	}
	root := githubAPI(repository)
	installation, err := call[struct {
		ID int64 `json:"id"`
	}](
		ctx, client, http.MethodGet,
		root+"/repos/"+owner+"/"+name+"/installation", header, nil,
	)
	if err != nil {
		return Token{}, errors.Wrapf(
			err,
			"find the installation of the GitHub App on %s/%s",
			owner,
			name,
		)
	}
	id := strconv.FormatInt(installation.ID, 10)
	token, err := call[struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}](
		ctx, client, http.MethodPost,
		root+"/app/installations/"+id+"/access_tokens", header,
		map[string]any{
			"repositories": []string{name},
			"permissions":  map[string]Access{"contents": access},
		},
	)
	if err != nil {
		return Token{}, errors.Wrap(err, "ask for a token of the GitHub App")
	}
	return Token{
		Password: Password{Username: appUsername, Password: token.Token},
		Expires:  token.ExpiresAt,
	}, nil
}

// sign returns the JWT that proves to GitHub that the Core holds the App's key.
func (a App) sign(now time.Time) (string, error) {
	block, err := pem.Read(bytes.NewReader(a.PrivateKey))
	if err != nil {
		return "", err
	}
	if block == nil {
		return "", errors.Wrap(ErrCredential, "the private key of the App is not PEM")
	}
	parsed, err := pem.ToPrivateKey(block)
	if err != nil {
		return "", errors.Wrapf(ErrCredential, "read the private key: %s", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return "", errors.Wrap(ErrCredential, "the private key of the App is not RSA")
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(jwt.Claims{
		Issuer:   a.ClientID,
		IssuedAt: jwt.NewNumericDate(now.Add(-appSkew)),
		Expiry:   jwt.NewNumericDate(now.Add(appLife)),
	}).Serialize()
}

// ParseGitHubPath returns the owner and the name of the repository at the path of a
// GitHub address. It returns a validation error for a path of another form.
func ParseGitHubPath(path string) (owner, name string, err error) {
	owner, name, ok := strings.Cut(
		strings.TrimSuffix(strings.Trim(path, "/"), ".git"),
		"/",
	)
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", errors.Wrap(
			validate.ErrValidation,
			"must end in the owner and the name of the repository on GitHub",
		)
	}
	return owner, name, nil
}

// githubAPI returns the root of the API of the GitHub that holds repository: GitHub
// itself, GitHub with data residency, or GitHub Enterprise Server.
func githubAPI(repository *url.URL) string {
	host := strings.ToLower(repository.Host)
	if isGitHubCloud(host) {
		return "https://api." + host
	}
	return "https://" + host + "/api/v3"
}

// isGitHubCloud reports whether GitHub itself runs the host with name, in lower case.
func isGitHubCloud(name string) bool {
	return name == "github.com" || strings.HasSuffix(name, ".ghe.com")
}
