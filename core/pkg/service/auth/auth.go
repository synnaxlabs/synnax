// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package auth logs subjects in and keeps their sessions. A subject presents a [Proof];
// the [Authenticator] for its method checks it; the [Service] then issues a session
// token that every later request carries. Each method lives in its own package, such as
// password and apikey.
package auth

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ override.Zeroable = Credentials{}

// IsZero implements override.Zeroable.
func (c Credentials) IsZero() bool { return c == Credentials{} }

func (p Proof) method() (Method, error) {
	switch p.Variant.(type) {
	case PasswordProof:
		return MethodPassword, nil
	case APIKeyProof:
		return MethodAPIKey, nil
	case OIDCProof:
		return MethodOIDC, nil
	}
	return "", errors.Wrapf(
		validate.ErrValidation,
		"proof has no method: %T",
		p.Variant,
	)
}

// Identity is the subject a proof resolved to and the credential that proved it.
type Identity struct {
	// Subject is the user or rack that logged in.
	Subject resource.ID
	// Credential is the key of the credential record the proof matched.
	Credential uuid.UUID
	// Version is when the credential's secret was set.
	Version telem.TimeStamp
}

// NextVersion returns the version of a secret set at now that replaces a secret of
// version prev. It is always after prev, so a session of the old secret never matches.
func NextVersion(prev, now telem.TimeStamp) telem.TimeStamp { return max(now, prev+1) }

// Authenticator checks proofs for one [Method].
type Authenticator interface {
	// Authenticate checks the proof and returns the identity it proves. It returns
	// [ErrInvalidCredentials] when the proof matches no stored credential,
	// [ErrProviderRefused] when the provider refuses it, and [ErrAccountUnlinked] when
	// it proves a provider account that no user is linked to.
	Authenticate(ctx context.Context, proof Proof) (Identity, error)
	// Version returns the [Identity.Version] of the credential in snap. It returns an
	// error wrapping query.ErrNotFound when the authenticator holds no such credential,
	// and one wrapping [ErrInvalidCredentials] when the credential no longer logs in.
	Version(
		ctx context.Context,
		snap gorp.Snapshot,
		credential uuid.UUID,
	) (telem.TimeStamp, error)
}

// KeyAuthenticator is the [Authenticator] of API keys. It also records their last use.
type KeyAuthenticator interface {
	Authenticator
	// MarkUsed records in tx when each credential was used. It ignores a credential
	// that it does not hold, and may skip a use soon after the last one it stored.
	MarkUsed(ctx context.Context, tx gorp.Tx, uses map[uuid.UUID]telem.TimeStamp) error
}

// Authenticators holds the authenticator for each [Method]. A nil authenticator means
// the method is not accepted.
type Authenticators struct {
	Password Authenticator
	APIKey   KeyAuthenticator
	OIDC     Authenticator
}

var methods = []Method{MethodAPIKey, MethodOIDC, MethodPassword}

// Methods returns the accepted methods, sorted.
func (a Authenticators) Methods() []Method {
	return slices.DeleteFunc(slices.Clone(methods), func(m Method) bool {
		return a.get(m) == nil
	})
}

func (a Authenticators) get(m Method) Authenticator {
	switch m {
	case MethodPassword:
		return a.Password
	case MethodAPIKey:
		return a.APIKey
	case MethodOIDC:
		return a.OIDC
	default:
		return nil
	}
}
