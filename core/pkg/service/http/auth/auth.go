// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package auth defines the login that the Driver sends to an HTTP or WebSocket server:
// a bearer token, a user name and password for a Basic or Digest login, or an API key
// in
// a header or a query parameter.
package auth

import "github.com/synnaxlabs/synnax/pkg/service/secret"

// Secrets returns the keys of the secrets that a names.
func Secrets(a Auth) []secret.Key {
	switch v := a.Variant.(type) {
	case BearerAuth:
		return []secret.Key{v.Token}
	case BasicAuth:
		if v.Password == nil {
			return nil
		}
		return []secret.Key{*v.Password}
	case APIKeyHeaderAuth:
		return []secret.Key{v.Key}
	case APIKeyQueryParamAuth:
		return []secret.Key{v.Key}
	case DigestAuth:
		if v.Password == nil {
			return nil
		}
		return []secret.Key{*v.Password}
	default:
		return nil
	}
}
