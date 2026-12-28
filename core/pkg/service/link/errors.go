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
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"strings"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/x/errors"
)

var (
	// ErrDown is returned for a call that never left this Core, because its link was
	// down.
	ErrDown = errors.New("the link is down, so the call was not sent")
	// ErrRelease is returned while the other Core runs a release that this one cannot
	// work with.
	ErrRelease = errors.New("the two Cores run releases that do not work together")
)

var (
	// errConnecting is the cause of a link that this Core has not opened yet.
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

func newReleaseError(name, theirs, ours string) error {
	return errors.Wrapf(
		ErrRelease,
		"%s runs %s and this Core runs %s",
		name,
		theirs,
		ours,
	)
}

// isUnanswered reports whether cause says only that nobody answered, which is what a
// Core that is off looks like.
func isUnanswered(cause error) bool {
	failed, isNet := errors.AsType[*net.OpError](cause)
	return isNet && failed.Op != "remote error" || errors.IsAny(
		cause,
		errConnecting,
		errWaiting,
		context.DeadlineExceeded,
		io.EOF,
		io.ErrUnexpectedEOF,
		net.ErrClosed,
		conn.ErrStale,
	)
}

// describe returns why a link to the Core with the given name is not connected, and
// what to do now. The text of one cause is the same at each try.
func describe(cause error, name string) string {
	var (
		failed, isNet         = errors.AsType[*net.OpError](cause)
		invalid, isInvalid    = errors.AsType[x509.CertificateInvalidError](cause)
		_, isUntrusted        = errors.AsType[x509.UnknownAuthorityError](cause)
		_, isForAnotherServer = errors.AsType[x509.HostnameError](cause)
		_, isPlaintext        = errors.AsType[tls.RecordHeaderError](cause)
	)
	switch {
	case errors.Is(cause, conn.ErrShutDown):
		return name + " said that it shut down. This link opens again on its own when " +
			name + " is on."
	case errors.Is(cause, auth.ErrInvalidCredentials):
		return name + " refused the API key of this link. Give the link a new secret."
	case isUntrusted:
		return "This Core does not trust the certificate of " + name +
			". Add the CA certificate of " + name + " to this link."
	case isForAnotherServer:
		return "The certificate of " + name + " is for another address. Give this " +
			"link an address in the certificate, or " + name +
			" a certificate for this address."
	case isInvalid && invalid.Reason == x509.Expired:
		return "The certificate of " + name + " is not valid now. Renew it, and " +
			"check the clocks of both Cores."
	case isPlaintext:
		return "The port of " + name + " does not use TLS. Check the port, or set " +
			"this link to plain TCP."
	case errors.Is(cause, context.DeadlineExceeded), isNet && failed.Op == "dial":
		return name + " does not answer. Check its address, and that it is on."
	case isNet && failed.Op != "remote error",
		errors.IsAny(cause, io.EOF, net.ErrClosed, conn.ErrStale):
		return "The connection to " + name + " ended. It opens again on its own."
	default:
		return cause.Error()
	}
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
	if errors.CheapIs(err, ErrDown) {
		return errors.Payload{Type: downType, Data: err.Error()}, true
	}
	if errors.CheapIs(err, ErrRelease) {
		return errors.Payload{Type: releaseType, Data: err.Error()}, true
	}
	return errors.Payload{}, false
}

func decodeError(_ *errors.Codec, p errors.Payload) (error, bool) {
	switch p.Type {
	case downType:
		return wrapDecoded(ErrDown, p.Data), true
	case releaseType:
		return wrapDecoded(ErrRelease, p.Data), true
	}
	return nil, false
}

// wrapDecoded returns ref with the detail of data, the text of an error that wraps ref.
func wrapDecoded(ref error, data string) error {
	if detail, ok := strings.CutSuffix(data, ": "+ref.Error()); ok {
		return errors.Wrap(ref, detail)
	}
	return ref
}

// ErrorProvider encodes and decodes the errors of links for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encodeError, Decode: decodeError}
}
