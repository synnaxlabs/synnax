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

// Authenticator checks proofs for one [Method].
type Authenticator interface {
	// Authenticate checks the proof and returns the identity it proves. It returns
	// [ErrInvalidCredentials] when the proof matches no stored credential.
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

// Confirmer is an [Authenticator] that keeps the replaced secret of a credential until
// the session opened with its new secret handles a request.
type Confirmer interface {
	// Confirm ends the replaced secret of the credential when session is the session
	// opened with its new secret. It writes only when it ends a secret.
	Confirm(ctx context.Context, credential, session uuid.UUID) error
}

// Authenticators holds the authenticator for each [Method]. A nil authenticator means
// the method is not accepted.
type Authenticators struct {
	Password Authenticator
	APIKey   Authenticator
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
