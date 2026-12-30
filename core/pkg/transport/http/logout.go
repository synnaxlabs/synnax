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
	"encoding/json"
	"net/http"
)

// BackchannelLogoutPath is where a provider sends its logout tokens.
const BackchannelLogoutPath = "/api/v1/auth/oidc/backchannel-logout"

// maxLogoutBody is the largest logout request, in bytes, that the Core reads.
const maxLogoutBody = 64 << 10

// BackchannelLogout returns the handler of the requests that OpenID Connect
// Back-Channel Logout 1.0 defines: a form with the logout token in a POST request. It
// answers 200 when logOut accepts the token and 400 when it returns an error.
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
		if err == nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		// a provider that closed the connection reads no answer
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_request"})
	})
}
