// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package errors wraps cockroachdb/errors for use across Synnax. It also encodes errors
// into payloads so that they can go over a network and decodes them back.
package errors

import (
	stderrors "errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/errors/errbase"
)

const (
	// TypeEmpty represents an error that hasn't been properly parsed or detected.
	// TypeEmpty errors typically represent a programming error.
	TypeEmpty = ""
	// TypeNil represents a nil error i.e. one that has not occurred.
	TypeNil = "nil"
	// TypeUnknown represents an error that was not registered with the errors package.
	TypeUnknown = "unknown"
	// TypeRoach represents an error type that was encoded using cockroachdb's errors
	// package. This is the default error type for errors that are not registered with
	// the errors package, and is used mostly for Go-to-Go communication.
	TypeRoach = "roach"
)

// ErrUnsupported is the errors.ErrUnsupported value of the standard library, so Is
// matches it against either name.
var ErrUnsupported = stderrors.ErrUnsupported

// Is determines whether one of the causes of the given error or any of its causes is
// equivalent to some reference error.
//
// As in the Go standard library, an error is considered to match a reference error if
// it is equal to that target or if it implements a method Is(error) bool such that
// Is(reference) returns true.
//
// If this is used while encoding, use CheapIs instead.
func Is(err, ref error) bool { return errors.Is(err, ref) }

// IsAny returns true if err matches errors.Is for any of the reference errors.
//
// As in the Go standard library, an error is considered to match a reference error if
// it is equal to that target or if it implements a method Is(error) bool such that
// Is(reference) returns true.
func IsAny(err error, refs ...error) bool {
	for _, e := range refs {
		if Is(err, e) {
			return true
		}
	}
	return false
}

// Wrap wraps an error with a message prefix. A stack trace is retained.
func Wrap(err error, msg string) error { return errors.Wrap(err, msg) }

// Mark returns err marked so that Is matches it against reference, with the message of
// err unchanged. Is still matches err against its own causes. Mark returns nil for a
// nil err.
func Mark(err, reference error) error { return errors.Mark(err, reference) }

// Wrapf wraps an error with a formatted message prefix. A stack trace is also retained.
// If the format is empty, no prefix is added, but the extra arguments are still
// processed for reportable strings.
func Wrapf(err error, format string, args ...any) error {
	return errors.Wrapf(err, format, args...)
}

// Join returns an error that wraps the given errors. Any nil error values are
// discarded. Join returns nil if errs contains no non-nil values, and the error itself
// if errs contains exactly one. The members of a joined argument are spliced into the
// result, so err = Join(err, next) in a loop stays flat. The error formats as the
// concatenation of the strings obtained by calling the Error method of each member,
// with a newline between each string. A stack trace is also retained.
func Join(errs ...error) error {
	var sole error
	count := 0
	for _, err := range errs {
		if err != nil {
			sole = err
			count++
		}
	}
	if count <= 1 {
		return sole
	}
	members := make([]error, 0, count)
	for _, err := range errs {
		if err != nil {
			members = append(members, unwrapJoin(err)...)
		}
	}
	return WithStackDepth(&joinError{members: members}, 1)
}

// joinError caches its message. A cockroachdb wrapper formats its cause through a
// formatter that also visits every member, so without the cache a join under a wrapper
// under a join costs 2^depth to format.
type joinError struct {
	members []error
	once    sync.Once
	message string
}

func (e *joinError) Error() string {
	e.once.Do(func() { e.message = fmt.Sprint(joinText(e.members)) })
	return e.message
}

func (e *joinError) Unwrap() []error { return e.members }

// SafeFormatError returns nil so that the formatter elides the members it visited.
func (e *joinError) SafeFormatError(p errors.Printer) error {
	p.Print(e.Error())
	return nil
}

// joinText renders the message of a joinError through the formatter, which recovers a
// panic in a member. It hides its members from the formatter, so it visits each once.
type joinText []error

var _ errors.SafeFormatter = joinText(nil)

func (t joinText) Error() string { return fmt.Sprint(t) }

func (t joinText) Format(s fmt.State, verb rune) { errors.FormatError(t, s, verb) }

func (t joinText) SafeFormatError(p errors.Printer) error {
	for i, member := range t {
		if i > 0 {
			p.Print("\n")
		}
		p.Print(member)
	}
	return nil
}

var (
	stackType = reflect.TypeOf(errors.WithStack(errors.New("")))
	// A decoded error keeps the type key of its original type, so a join decoded from
	// the codec has the key of a join.
	joinTypeKey       = errbase.GetTypeKey(&joinError{})
	stdlibJoinTypeKey = errbase.GetTypeKey(stderrors.Join(errors.New("")))
)

// unwrapJoin returns the members of err if err is a bare join, or err alone if it is
// not. Any other multi-cause error stays one member, so its message and type remain.
func unwrapJoin(err error) []error {
	bare := err
	if reflect.TypeOf(err) == stackType {
		bare = errors.UnwrapOnce(err)
	}
	if members, ok := joinMembers(bare); ok {
		return members
	}
	return []error{err}
}

// joinMembers returns the members of err if err is a Join or a standard library join,
// live or decoded from the codec.
func joinMembers(err error) ([]error, bool) {
	joined, ok := err.(multiCause)
	if !ok {
		return nil, false
	}
	switch errbase.GetTypeKey(err) {
	case joinTypeKey, stdlibJoinTypeKey:
		return joined.Unwrap(), true
	}
	return nil, false
}

// multiCause is implemented by errors that carry more than one cause, such as the
// result of Join. It mirrors the structural convention the standard library uses for
// multi-error unwrapping (errors.Is and errors.As detect the same method set).
type multiCause interface{ Unwrap() []error }

// Unwrap returns the one error that err wraps, or nil when err wraps none or is an
// error with many causes, such as a join.
func Unwrap(err error) error { return errors.Unwrap(err) }

// UnwrapMulti returns the individual errors carried by a join, made by Join or by the
// standard library's errors.Join, or nil if err holds no join. It looks through
// single-cause wrappers (such as the stack wrapper Join adds) to find the underlying
// join, so callers do not need to know how a joined error is layered. Any other error
// with many causes, such as a diagnostics list, stays whole.
func UnwrapMulti(err error) []error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if members, ok := joinMembers(e); ok {
			return members
		}
	}
	return nil
}

// MessageWithout returns the message of err without the message of ref or the ": "
// before it. A join drops each member left with no message. A wrapper whose message
// does not end with the message of its cause keeps its whole message. An error with a
// MessageWithout(ref error) string method returns its result in place of its message. A
// nil ref removes nothing. A panic in the Error method of err or a cause shows as text,
// as it does in the message of a join.
func MessageWithout(err, ref error) string {
	if err == nil {
		return ""
	}
	// Identity, not Is: a wrapper of ref keeps its own text.
	if ref != nil && reflect.TypeOf(ref).Comparable() &&
		reflect.ValueOf(err).Equal(reflect.ValueOf(ref)) {
		return ""
	}
	if w, ok := err.(messageWithout); ok {
		return w.MessageWithout(ref)
	}
	if members, ok := joinMembers(err); ok {
		messages := make([]string, 0, len(members))
		for _, member := range members {
			msg := messageOf(member)
			if CheapIs(member, ref) {
				msg = MessageWithout(member, ref)
			}
			if msg != "" {
				messages = append(messages, msg)
			}
		}
		return strings.Join(messages, "\n")
	}
	msg := messageOf(err)
	cause := errors.UnwrapOnce(err)
	if cause == nil {
		return msg
	}
	prefix, ok := Prefix(err, cause)
	if !ok {
		return msg
	}
	causeMsg := MessageWithout(cause, ref)
	if prefix == "" || causeMsg == "" {
		return prefix + causeMsg
	}
	return prefix + ": " + causeMsg
}

// Prefix returns the text that the wrappers of err put before the message of cause, an
// error that err wraps, without the ": " between them. It returns false when the
// message of err is not such a text and the message of cause.
func Prefix(err, cause error) (string, bool) {
	prefix, ok := strings.CutSuffix(messageOf(err), messageOf(cause))
	if !ok || prefix == "" {
		return "", ok
	}
	if prefix, ok = strings.CutSuffix(prefix, ": "); !ok {
		return "", false
	}
	return prefix, true
}

// messageWithout is an error that removes ref from its own message, such as an error
// that rewrites the message of the error it wraps.
type messageWithout interface{ MessageWithout(ref error) string }

// messageOf returns the message of err through the formatter, which recovers a panic.
func messageOf(err error) string { return joinText{err}.Error() }

// Combine returns:
//  1. err if otherErr is nil.
//  2. nil if both err and otherErr are nil.
//  3. otherErr if err is nil.
//  4. if err and otherErr are non-nil, attaches otherErr as a secondary error. See
//     WithSecondaryError for details on how the secondary error is presented.
func Combine(err, otherErr error) error {
	return errors.CombineErrors(err, otherErr)
}

// New creates an error with a simple error message. A stack trace is retained.
func New(msg string) error { return WithStackDepth(errors.New(msg), 1) }

// Newf creates an error with a formatted error message. A stack trace is retained.
func Newf(format string, args ...any) error { return errors.Newf(format, args...) }

// As finds the first error in err's chain that matches the type to which target points,
// and if so, sets the target to its value and returns true. An error matches a type if
// it is assignable to the target type, or if it has a method As(any) bool such that
// As(target) returns true. As will panic if target is not a non-nil pointer to a type
// which implements error or is of interface type.
//
// The As method should set the target to its value and return true if err matches the
// type to which target points.
func As(err error, target any) bool { return errors.As(err, target) }

// AsType finds the first error in err's chain that matches E, by the same rules as As,
// and returns it. It returns the zero value of E and false if no error matches.
func AsType[E error](err error) (E, bool) {
	var target E
	ok := errors.As(err, &target)
	return target, ok
}

// CheapIs is a zero-allocation alternative to Is for cases where the reference error is
// a known sentinel value (package-level var). It uses the standard library's errors.Is
// which walks the Unwrap chain with pointer comparison and Is() method delegation, but
// skips the expensive marker-based fallback of cockroachdb/errors that formats the
// entire error tree.
//
// Use this in error encode functions where the reference is always a sentinel. If
// CheapIs returns a false negative the error falls through to roach encoding, so
// correctness is preserved.
func CheapIs(err, ref error) bool { return stderrors.Is(err, ref) }

// Skip returns nil if the error satisfied errors.Is for any of the reference errors.
// Otherwise, it returns the error itself.
func Skip(err error, refs ...error) error {
	if IsAny(err, refs...) {
		return nil
	}
	return err
}
