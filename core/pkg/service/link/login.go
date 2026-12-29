// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"context"
	"strings"
	"uuid"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

const (
	checkPath   = "/api/v1/connectivity/check"
	loginPath   = "/api/v1/auth/session/create"
	renewPath   = "/api/v1/auth/session/renew"
	logoutPath  = "/api/v1/auth/session/delete"
	connectPath = "/api/v1/link/connect"
)

// NewErrorCodec returns the codec of the errors with which another Core answers the
// calls over a link. It knows each error that a user of a link looks for by its type.
func NewErrorCodec() *errors.Codec {
	return errors.NewCodec(
		freighter.ErrorProvider(),
		query.ErrorProvider(),
		// An overlap and a held time are also validation errors, and must decode as
		// what they are.
		cesium.ErrorProvider(),
		control.ErrorProvider(),
		storage.ErrorProvider(),
		validate.ErrorProvider(),
		auth.ErrorProvider(),
		license.ErrorProvider(),
	)
}

type checkResponse struct {
	NodeVersion string    `json:"node_version"`
	ClusterKey  uuid.UUID `json:"cluster_key"`
}

// checkRelease returns what the Core that client calls, which people here call name,
// says about itself. It returns a releaseError too when that Core runs another minor
// release than ours.
func checkRelease(
	ctx context.Context,
	client *http.Client,
	name, ours string,
) (checkResponse, error) {
	res, err := client.Send[struct{}, checkResponse](ctx, checkPath, "", struct{}{})
	if err != nil {
		return checkResponse{}, err
	}
	if minor(res.NodeVersion) != minor(ours) {
		err = newReleaseError(name, res.NodeVersion, ours)
	}
	return res, err
}

// minor returns the major and the minor of a semantic version, such as "0.63".
func minor(version string) string {
	major, rest, _ := strings.Cut(version, ".")
	minor, _, _ := strings.Cut(rest, ".")
	return major + "." + minor
}

type (
	loginRequest struct {
		Proof auth.Proof  `json:"proof"`
		Scope *auth.Scope `json:"scope"`
	}
	loginResponse struct {
		Token   string `json:"token"`
		Session struct {
			Key   auth.SessionKey `json:"key"`
			Scope *auth.Scope     `json:"scope"`
		} `json:"session"`
		// User is nil when the API key is the key of a rack.
		User *user.User `json:"user"`
	}
	logoutRequest struct {
		Keys []auth.SessionKey `json:"keys"`
	}
)

// openedSession is a session of this Core on another one.
type openedSession struct {
	token string
	key   auth.SessionKey
	// user is the user on the other Core that logged in.
	user user.User
}

// logIn logs in to the Core that client calls and returns a session that scope narrows,
// unless it is nil. It ends each session that it refuses, so none stays open on the
// other Core.
func logIn(
	ctx context.Context,
	client *http.Client,
	key []byte,
	scope *auth.Scope,
) (openedSession, error) {
	res, err := client.Send[loginRequest, loginResponse](
		ctx, loginPath, "", loginRequest{
			Proof: auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: string(key)},
			}},
			Scope: scope,
		},
	)
	if err != nil {
		return openedSession{}, err
	}
	session := openedSession{token: res.Token, key: res.Session.Key}
	if err = res.check(scope); err != nil {
		return openedSession{}, errors.Combine(err, logOut(ctx, client, session))
	}
	session.user = *res.User
	return session, nil
}

// check returns why this Core refuses the session that it asked for with scope. The key
// of a rack opens one with no user, and a Core that does not know scopes opens one
// without the scope.
func (r loginResponse) check(scope *auth.Scope) error {
	if r.User == nil {
		return errors.New("the API key of the link is not the key of a user")
	}
	got := r.Session.Scope
	if scope != nil && (got == nil || got.Name != scope.Name ||
		len(got.Permissions) != len(scope.Permissions)) {
		return errors.New("the other Core opened a session with too many rights")
	}
	return nil
}

// logOut ends session on the Core that client calls.
func logOut(ctx context.Context, client *http.Client, session openedSession) error {
	_, err := client.Send[logoutRequest, struct{}](
		ctx, logoutPath, session.token,
		logoutRequest{Keys: []auth.SessionKey{session.key}},
	)
	return err
}
