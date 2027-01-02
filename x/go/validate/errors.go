// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validate

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"unicode"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/errors"
)

var (
	// ErrValidation is a base class for all validation errors. Validation errors should
	// be returned when caller provided data (whether user or internal) fails to meet
	// specific rules or criteria defined to ensure its correctness, completeness, or
	// format.
	ErrValidation  = errors.New("validation error")
	ErrInvalidType = errors.Wrapf(ErrValidation, "invalid type")
	ErrConversion  = errors.Wrap(ErrValidation, "conversion error")
	ErrRequired    = errors.Wrap(ErrValidation, "required")
)

type PathError struct {
	Err  error    `json:"error"`
	Path []string `json:"path"`
}

type encodedPathError struct {
	Error errors.Payload `json:"error"`
	Path  []string       `json:"path"`
	// Prefix is the text before the path, such as the name of a file.
	Prefix string `json:"prefix,omitempty"`
	// Others are the other errors of the join that holds the path error, in order.
	Others []errors.Payload `json:"others,omitempty"`
}

func pathToSegments(path ...string) []string {
	segments := make([]string, 0, len(path))
	for _, p := range path {
		for s := range strings.SplitSeq(p, ".") {
			segments = append(segments, snakeCase(s))
		}
	}
	return segments
}

// snakeCase splits s into words at separators and at case changes, and joins the words
// in lower case with underscores. A digit stays in the word before it, so that a key
// such as sync0_cycle keeps its spelling.
func snakeCase(s string) string {
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	separated := false
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			separated = b.Len() > 0
			continue
		}
		if b.Len() > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			endsAcronym := unicode.IsUpper(prev) &&
				i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || endsAcronym {
				separated = true
			}
		}
		if separated {
			b.WriteByte('_')
			separated = false
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// PathedError prefixes path onto the location of err. A plain error becomes a PathError
// rooted at path; an existing PathError has path prepended to its own segments. When
// err is a joined error (errors.Join), every member is prefixed independently and the
// join is preserved, so each accumulated validation failure keeps its full nested path
// rather than collapsing to the first.
func PathedError(err error, path ...string) error {
	if err == nil {
		return nil
	}
	return prefixPath(err, pathToSegments(path...))
}

func prefixPath(err error, segments []string) error {
	if members := errors.UnwrapMulti(err); members != nil {
		prefixed := make([]error, len(members))
		for i, member := range members {
			prefixed[i] = prefixPath(member, segments)
		}
		return errors.Join(prefixed...)
	}
	if errPath, ok := errors.AsType[PathError](err); ok {
		errPath.Path = slices.Concat(segments, errPath.Path)
		return errPath
	}
	return PathError{Path: segments, Err: err}
}

func (p PathError) Error() string {
	return strings.Join(p.Path, ".") + ": " + p.Err.Error()
}

// Unwrap returns the error at the path, so errors.Is and errors.As see through p.
func (p PathError) Unwrap() error { return p.Err }

func NewInvalidTypeError(expected, received string) error {
	return errors.Wrapf(
		ErrInvalidType,
		"expected %s but received %s",
		expected,
		received,
	)
}

// flatten returns the errors of each join in err, outside of a PathError, or err alone.
// The text before a join goes to its first error, so the messages stay the same. A join
// stays whole under a wrapper that rewrites its message.
func flatten(err error) []error {
	if _, ok := err.(PathError); ok {
		return []error{err}
	}
	if _, ok := err.(interface{ Unwrap() []error }); ok {
		members := errors.UnwrapMulti(err)
		if members == nil {
			return []error{err}
		}
		return lo.FlatMap(members, func(m error, _ int) []error { return flatten(m) })
	}
	cause := errors.Unwrap(err)
	if cause == nil {
		return []error{err}
	}
	flat := flatten(cause)
	prefix, ok := errors.Prefix(err, cause)
	if !ok || len(flat) == 1 {
		return []error{err}
	}
	if prefix != "" {
		flat[0] = errors.Wrap(flat[0], prefix)
	}
	return flat
}

func isPathed(err error) bool {
	_, ok := errors.AsType[PathError](err)
	return ok
}

// Replace returns err with another error in place of each one that replace returns true
// for. It keeps the joins, the paths, and the text around each one, and asks for a
// cause before the error that wraps it. A wrapper that hides the message of a replaced
// cause goes with it.
func Replace(err error, replace func(error) (error, bool)) error {
	if next, ok := replaceIn(err, replace); ok {
		return next
	}
	return err
}

func replaceIn(err error, replace func(error) (error, bool)) (error, bool) {
	if err == nil {
		return nil, false
	}
	if errPath, ok := err.(PathError); ok {
		if errPath.Err, ok = replaceIn(errPath.Err, replace); ok {
			return errPath, true
		}
		return replace(err)
	}
	if _, ok := err.(interface{ Unwrap() []error }); ok {
		if members := errors.UnwrapMulti(err); members != nil {
			return replaceMembers(members, replace)
		}
	}
	cause := errors.Unwrap(err)
	next, ok := replaceIn(cause, replace)
	if !ok {
		return replace(err)
	}
	if prefix, _ := errors.Prefix(err, cause); prefix != "" {
		next = errors.Wrap(next, prefix)
	}
	return next, true
}

func replaceMembers(
	members []error,
	replace func(error) (error, bool),
) (error, bool) {
	var replaced bool
	next := make([]error, len(members))
	for i, m := range members {
		n, ok := replaceIn(m, replace)
		if !ok {
			n = m
		}
		next[i], replaced = n, replaced || ok
	}
	return errors.Join(next...), replaced
}

const (
	baseErrorType = "sy.validation"
	pathErrorType = baseErrorType + ".path"
)

func encode(c *errors.Codec, err error) (errors.Payload, bool) {
	if errPath, ok := errors.AsType[PathError](err); ok {
		encoded := encodedPathError{Path: errPath.Path}
		members := flatten(err)
		first := slices.IndexFunc(members, isPathed)
		for i, m := range members {
			if i != first {
				encoded.Others = append(encoded.Others, c.Encode(m, false))
				continue
			}
			// A wrapper can hide the message of the path error. Its text goes then.
			encoded.Prefix, _ = errors.Prefix(m, errPath)
		}
		encoded.Error = c.Encode(errPath.Err, false)
		return errors.Payload{
			Type: pathErrorType,
			Data: string(lo.Must(json.Marshal(encoded))),
		}, true
	}
	if errors.CheapIs(err, ErrValidation) {
		msg := errors.MessageWithout(err, ErrValidation)
		// The bare sentinel has no message but its own.
		if msg == "" {
			msg = err.Error()
		}
		return errors.Payload{Type: baseErrorType, Data: msg}, true
	}
	return errors.Payload{}, false
}

func decode(c *errors.Codec, p errors.Payload) (error, bool) {
	if !strings.HasPrefix(p.Type, baseErrorType) {
		return nil, false
	}
	if p.Type == pathErrorType {
		var errDecodedPath encodedPathError
		if err := json.Unmarshal([]byte(p.Data), &errDecodedPath); err != nil {
			return err, true
		}
		var err error = PathError{
			Path: errDecodedPath.Path,
			Err:  c.Decode(errDecodedPath.Error),
		}
		if errDecodedPath.Prefix != "" {
			err = errors.Wrap(err, errDecodedPath.Prefix)
		}
		for _, other := range errDecodedPath.Others {
			err = errors.Join(err, c.Decode(other))
		}
		return err, true
	}
	return ruleError{errors.New(p.Data)}, true
}

// ErrorProvider encodes and decodes validation errors for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
