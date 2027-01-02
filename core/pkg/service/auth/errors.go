// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth

import (
	"strings"

	"github.com/synnaxlabs/x/errors"
)

var (
	// ErrAuth is the base error for all authentication related errors.
	ErrAuth = errors.New("auth error")
	// ErrInvalidCredentials is returned when the supplied credentials do not
	// match a registered entity.
	ErrInvalidCredentials = errors.Wrap(ErrAuth, "invalid credentials")
	// errUserDisabled is returned when a right proof belongs to a disabled user.
	errUserDisabled = errors.Wrap(ErrAuth, "the user is disabled")
	// ErrAccountUnlinked is returned when a provider proves an account that no user has
	// linked, and the login may not create a user.
	ErrAccountUnlinked = errors.Wrap(ErrAuth, "no user is linked to the account")
	// ErrProviderRefused is returned when a provider rejects the code of a login, or
	// gives no valid ID token for it.
	ErrProviderRefused = errors.Wrap(ErrAuth, "the provider refused the login")
	// ErrMissingCredentials is returned when a request carries no token or cookie.
	ErrMissingCredentials = errors.Wrap(ErrAuth, "missing credentials")
	// ErrRepeatedUsername is returned when a username is already taken.
	ErrRepeatedUsername = errors.Wrap(ErrAuth, "username already exists")
	// ErrPasswordExists is returned when a user that already has a password is given a
	// first one.
	ErrPasswordExists = errors.Wrap(ErrAuth, "password already exists")
	// ErrInvalidToken is returned when a bearer token fails validation.
	ErrInvalidToken = errors.Wrap(ErrAuth, "invalid token")
	// ErrExpiredToken is returned when a bearer token has expired.
	ErrExpiredToken = errors.Wrap(ErrAuth, "expired token")
	// ErrSessionEnded closes a stream whose session was revoked or timed out while the
	// stream was open.
	ErrSessionEnded = errors.Wrap(ErrInvalidToken, "session ended")
	// errSessionRevoked is returned when a person ended the session of a token. A
	// client must not log in again with a password it holds.
	errSessionRevoked = errors.Wrap(ErrInvalidToken, "session revoked")
	// errPasswordChanged is returned when a session ended because the password that
	// opened it changed.
	errPasswordChanged = errors.Wrap(ErrInvalidToken, "password changed")
	// ErrAccessDenied is returned when a subject does not have permission to
	// perform an action on a resource.
	ErrAccessDenied = errors.Wrap(ErrAuth, "access denied")
	// ErrBusy is returned when too many password checks run at once. The caller can
	// try again later.
	ErrBusy = errors.Wrap(ErrAuth, "too many password checks at once")
)

const (
	errorType              = "sy.auth"
	invalidCredentialsType = errorType + ".invalid-credentials"
	userDisabledType       = errorType + ".user_disabled"
	accountUnlinkedType    = errorType + ".account_unlinked"
	providerRefusedType    = errorType + ".provider_refused"
	missingCredentialsType = errorType + ".missing_credentials"
	invalidTokenType       = errorType + ".invalid_token"
	sessionRevokedType     = invalidTokenType + ".session_revoked"
	passwordChangedType    = invalidTokenType + ".password_changed"
	sessionEndedType       = errorType + ".session_ended"
	expiredTokenType       = errorType + ".expired_token"
	repeatedUsernameType   = errorType + ".repeated-username"
	passwordExistsType     = errorType + ".password_exists"
	accessDeniedType       = errorType + ".access_denied"
	busyType               = errorType + ".busy"
)

// wrap decodes data into ref. The sentinel text that data ends with is not repeated.
func wrap(ref error, data string) error {
	if data == ref.Error() {
		return ref
	}
	if detail, ok := strings.CutSuffix(data, ": "+ref.Error()); ok {
		return errors.Wrap(ref, detail)
	}
	return errors.Wrap(ref, data)
}

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	if errors.CheapIs(err, ErrSessionEnded) {
		return errors.Payload{
			Type: sessionEndedType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, errSessionRevoked) {
		return errors.Payload{Type: sessionRevokedType, Data: err.Error()}, true
	}
	if errors.CheapIs(err, errPasswordChanged) {
		return errors.Payload{Type: passwordChangedType, Data: err.Error()}, true
	}
	if errors.CheapIs(err, ErrInvalidToken) {
		return errors.Payload{
			Type: invalidTokenType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrInvalidCredentials) {
		return errors.Payload{
			Type: invalidCredentialsType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, errUserDisabled) {
		return errors.Payload{
			Type: userDisabledType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrAccountUnlinked) {
		return errors.Payload{
			Type: accountUnlinkedType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrProviderRefused) {
		return errors.Payload{
			Type: providerRefusedType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrMissingCredentials) {
		return errors.Payload{
			Type: missingCredentialsType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrExpiredToken) {
		return errors.Payload{
			Type: expiredTokenType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrRepeatedUsername) {
		return errors.Payload{
			Type: repeatedUsernameType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrPasswordExists) {
		return errors.Payload{
			Type: passwordExistsType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrAccessDenied) {
		return errors.Payload{
			Type: accessDeniedType,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrBusy) {
		return errors.Payload{Type: busyType, Data: err.Error()}, true
	}
	if errors.CheapIs(err, ErrAuth) {
		return errors.Payload{Type: errorType, Data: err.Error()}, true
	}
	return errors.Payload{}, false
}

func decode(_ *errors.Codec, p errors.Payload) (error, bool) {
	switch p.Type {
	case invalidCredentialsType:
		return wrap(ErrInvalidCredentials, p.Data), true
	case userDisabledType:
		return wrap(errUserDisabled, p.Data), true
	case accountUnlinkedType:
		return wrap(ErrAccountUnlinked, p.Data), true
	case providerRefusedType:
		return wrap(ErrProviderRefused, p.Data), true
	case missingCredentialsType:
		return wrap(ErrMissingCredentials, p.Data), true
	case invalidTokenType:
		return wrap(ErrInvalidToken, p.Data), true
	case sessionRevokedType:
		return wrap(errSessionRevoked, p.Data), true
	case passwordChangedType:
		return wrap(errPasswordChanged, p.Data), true
	case sessionEndedType:
		return wrap(ErrSessionEnded, p.Data), true
	case repeatedUsernameType:
		return wrap(ErrRepeatedUsername, p.Data), true
	case passwordExistsType:
		return wrap(ErrPasswordExists, p.Data), true
	case expiredTokenType:
		return wrap(ErrExpiredToken, p.Data), true
	case accessDeniedType:
		return wrap(ErrAccessDenied, p.Data), true
	case busyType:
		return wrap(ErrBusy, p.Data), true
	}
	if strings.HasPrefix(p.Type, errorType) {
		return wrap(ErrAuth, p.Data), true
	}
	return nil, false
}

// ErrorProvider encodes and decodes auth errors for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
