// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"net/http"
)

// BackchannelLogoutPath is where a provider sends its logout tokens.
const BackchannelLogoutPath = "/api/v1/auth/oidc/backchannel-logout"

// maxLogoutBody is the largest logout request, in bytes, that the Core reads.
const maxLogoutBody = 64 << 10

// BackchannelLogout returns the handler of the requests that OpenID Connect
// Back-Channel Logout 1.0 defines: a form with the logout token in a POST request. It
// answers 200 when logOut succeeds. The standard sets 400 for each error, also one of
// the
// Core, so logOut must log its cause.
func BackchannelLogout(
	logOut func(ctx context.Context, token string) error,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxLogoutBody)
		err := r.ParseForm()
		if err == nil {
			err = logOut(r.Context(), r.PostForm.Get("logout_token"))
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
		}
	})
}
