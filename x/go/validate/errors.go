// Copyright 2026 Synnax Labs, Inc.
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

func (p PathError) joinPath() string {
	return strings.Join(p.Path, ".")
}

type encodedPathError struct {
	Error errors.Payload `json:"error"`
	Path  []string       `json:"path"`
}

func pathToSegments(segments ...string) []string {
	if len(segments) == 1 {
		return lo.Map(strings.Split(segments[0], "."), func(s string, _ int) string {
			return snakeCase(s)
		})
	}
	return lo.FlatMap(segments, func(s string, _ int) []string {
		return pathToSegments(s)
	})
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

func (p PathError) Error() string { return p.joinPath() + ": " + p.Err.Error() }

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

const (
	baseErrorType = "sy.validation"
	pathErrorType = baseErrorType + ".path"
)

func encode(c *errors.Codec, err error) (errors.Payload, bool) {
	if errPath, ok := errors.AsType[PathError](err); ok {
		internal := c.Encode(errPath.Err, false)
		return errors.Payload{
			Type: pathErrorType,
			Data: string(lo.Must(json.Marshal(encodedPathError{
				Error: internal,
				Path:  errPath.Path,
			}))),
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
		return PathError{
			Path: errDecodedPath.Path,
			Err:  c.Decode(errDecodedPath.Error),
		}, true
	}
	return ruleError{errors.New(p.Data)}, true
}

// ErrorProvider encodes and decodes validation errors for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
