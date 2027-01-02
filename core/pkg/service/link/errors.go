// Copyright 2027 Synnax Labs, Inc.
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
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
)

// ErrDown is returned for a call that never left this Core: its link was down, or this
// Core could not log in to the other one. The text of the error names the cause.
var ErrDown = errors.New("the link is down, so the call was not sent")

var (
	// errConnecting is the cause of a link that this Core has not tried to open yet.
	errConnecting = errors.New("this Core has not connected yet")
	// errWaiting is the cause of a link that the other Core opens and has not opened.
	errWaiting = errors.New("the other Core has not connected yet")
	// errNameless is returned while this Core has no name to log in with.
	errNameless = errors.New("this Core has no name: name it first")
)

const (
	errorType   = "sy.link"
	downType    = errorType + ".down"
	releaseType = errorType + ".release"
)

// unsentError is an ErrDown with the text of its cause.
type unsentError string

// Error implements error.
func (e unsentError) Error() string { return string(e) }

// Unwrap returns ErrDown.
func (unsentError) Unwrap() error { return ErrDown }

// releaseError is an ErrDown for a call that a Core of another minor release does not
// get. Clients see it as a type of its own.
type releaseError struct {
	unsentError
	// name is the other Core. It runs theirs, and this Core runs ours. All are empty in
	// an error that came from another Core.
	name, theirs, ours string
}

func newReleaseError(name, theirs, ours string) error {
	e := releaseError{name: name, theirs: theirs, ours: ours}
	e.unsentError = unsentError(e.describe(""))
	return e
}

// describe returns the text of e on a Core with the name here, or with none when here
// is empty. Its caller is on this Core, but people on other Cores read a status.
func (e releaseError) describe(here string) string {
	if here == "" {
		here = "this Core"
	}
	return e.name + " runs " + e.theirs + " and " + here + " runs " + e.ours +
		". Between two minor releases, a link passes only an update. Update the Core " +
		"that has the older release."
}

// limitedError is the releaseError of a link that is up and passes only an update.
type limitedError struct{ error }

// Unwrap returns the releaseError.
func (e limitedError) Unwrap() error { return e.error }

// IsDisconnected reports whether err is an ErrDown only because the link has no
// connection. It is false for a cause that needs a person, such as a refused key.
func IsDisconnected(err error) bool {
	_, isCaused := errors.AsType[unsentError](err)
	_, isRelease := errors.AsType[releaseError](err)
	return errors.Is(err, ErrDown) && !isCaused && !isRelease
}

// openedError is why a link that was open ended. The other Core was on then, so only a
// goodbye makes the link shut down.
type openedError struct{ error }

// Unwrap returns the cause of the end.
func (e openedError) Unwrap() error { return e.error }

// isEnd reports whether cause says only that a connection ended or did not open.
func isEnd(cause error) bool {
	failed, isNet := errors.AsType[*net.OpError](cause)
	return isNet && failed.Op != "remote error" || errors.IsAny(
		cause, io.EOF, io.ErrUnexpectedEOF, net.ErrClosed, conn.ErrStale,
	)
}

// wasOpen reports whether cause is the end of a link that was open.
func wasOpen(cause error) bool {
	_, ok := errors.AsType[openedError](cause)
	return ok
}

// isUnanswered reports whether cause says only that nobody answered, which is what a
// Core that is off looks like.
func isUnanswered(cause error) bool {
	return !wasOpen(cause) && (isEnd(cause) || errors.IsAny(
		cause, errConnecting, errWaiting, context.DeadlineExceeded,
	))
}

// describe returns how bad cause is for l, why l is not connected, and what to do now.
// here is the name of this Core, or empty when it has none. A cause that lasts until a
// person repairs the link is an error. The text of one cause is the same at each try.
func describe(cause error, l Link, here string) (status.Variant, string) {
	var (
		release, isRelease    = errors.AsType[releaseError](cause)
		name                  = l.Name
		self                  = lo.CoalesceOrEmpty(here, "This Core")
		failed, isNet         = errors.AsType[*net.OpError](cause)
		invalid, isInvalid    = errors.AsType[x509.CertificateInvalidError](cause)
		_, isUntrusted        = errors.AsType[x509.UnknownAuthorityError](cause)
		_, isForAnotherServer = errors.AsType[x509.HostnameError](cause)
		_, isPlaintext        = errors.AsType[tls.RecordHeaderError](cause)
	)
	switch {
	case isRelease && release.name != "":
		return status.VariantWarning, release.describe(here)
	case errors.Is(cause, conn.ErrShutDown):
		next := "This link opens again on its own when " + name + " is on."
		if isAnswered(l) {
			next = "It opens this link again when it is on. If the link then stays " +
				"closed, look at it on " + name + "."
		}
		return status.VariantDisabled, name + " said that it shut down. " + next
	case errors.Is(cause, auth.ErrInvalidCredentials):
		return status.VariantError, name + " refused the API key of this link. Give " +
			"the link a new API key."
	case errors.Is(cause, auth.ErrUserDisabled):
		return status.VariantError, "The user of this link is disabled on " + name +
			". This link opens again on its own when the user is enabled."
	case errors.Is(cause, errNameless):
		return status.VariantError, "This Core has no name. Name it first."
	case isUntrusted:
		return status.VariantError, self + " does not trust the certificate of " + name +
			". Add the CA certificate of " + name + " to this link."
	case isForAnotherServer:
		return status.VariantError, "The certificate of " + name + " is for another " +
			"address. Give this link an address in the certificate, or " + name +
			" a certificate for this address."
	case isInvalid && invalid.Reason == x509.Expired:
		return status.VariantError, "The certificate of " + name + " is not valid " +
			"now. Renew it, and check the clocks of both Cores."
	case isPlaintext:
		return status.VariantError, "The port of " + name + " does not use TLS. " +
			"Check the port, or set the encryption of this link to None."
	case errors.Is(cause, freighter.ErrRequiresTLS):
		return status.VariantError, name + " uses TLS. Set this link to TLS."
	case errors.Is(cause, context.DeadlineExceeded), isNet && failed.Op == "dial":
		if route, ok := l.Route.Variant.(DialRoute); ok && !wasOpen(cause) {
			return status.VariantWarning, self + " cannot reach " + name + " at " +
				xnet.HostPort(route.Address, defaultPort) +
				". Check the address, and that " + name + " is on."
		}
		return status.VariantWarning, name + " did not answer in time. " +
			reopening(l, "This link opens again on its own.")
	case errors.Is(cause, errWaiting):
		return status.VariantWarning, name + " has not connected yet. " +
			openedBy(name)
	case isEnd(cause):
		return status.VariantWarning, "The connection to " + name + " ended. " +
			reopening(l, "It opens again on its own.")
	default:
		return status.VariantWarning, cause.Error()
	}
}

// reopening returns what to expect of l after its connection ended: dialed when this
// Core opens l. When the other Core opens l, only that Core knows why l stays closed.
func reopening(l Link, dialed string) string {
	if isAnswered(l) {
		return openedBy(l.Name)
	}
	return dialed
}

// isAnswered reports whether the other Core opens l.
func isAnswered(l Link) bool {
	_, ok := l.Route.Variant.(AnswerRoute)
	return ok
}

// openedBy says that the Core with the given name opens a link, and where to look.
func openedBy(name string) string {
	return name + " opens this link. If it stays closed, look at the link on " + name +
		"."
}

// interruptedError is a freighter.ErrInterrupted that names the Core that may have
// acted on the call.
type interruptedError struct{ name string }

// Error implements error.
func (e interruptedError) Error() string {
	return "the link to " + e.name + " ended during the call, so " + e.name +
		" may have acted on it"
}

// Unwrap returns freighter.ErrInterrupted.
func (interruptedError) Unwrap() error { return freighter.ErrInterrupted }

// nameError puts the name of the other Core in err, an error of a call through a link.
func nameError(err error, name string) error {
	switch {
	case errors.Is(err, conn.ErrDown):
		return errors.Combine(errors.Wrap(ErrDown, name), err)
	case errors.Is(err, freighter.ErrInterrupted):
		return errors.Combine(interruptedError{name: name}, err)
	default:
		return err
	}
}

func encodeError(_ *errors.Codec, err error) (errors.Payload, bool) {
	if _, ok := errors.AsType[releaseError](err); ok {
		return errors.Payload{Type: releaseType, Data: err.Error()}, true
	}
	if errors.CheapIs(err, ErrDown) {
		return errors.Payload{Type: downType, Data: err.Error()}, true
	}
	return errors.Payload{}, false
}

func decodeError(_ *errors.Codec, p errors.Payload) (error, bool) {
	switch p.Type {
	case downType:
		return unsentError(p.Data), true
	case releaseType:
		return releaseError{unsentError: unsentError(p.Data)}, true
	}
	return nil, false
}

// ErrorProvider encodes and decodes the errors of links for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encodeError, Decode: decodeError}
}
