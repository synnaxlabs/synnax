// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of a cleanup rule, and the form that a file
// gives it.
package versions

import (
	"context"
	"regexp"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	keepField       = "keep"
	keepLongerField = "keep_longer"
	// forever is the time of a rule or an entry that keeps its data without end.
	forever = "forever"
)

// KeepPattern is the regular expression that each time of a rule in a file matches:
// "forever", or whole amounts of at least one hour in the units and the order that
// telem.TimeSpan.String writes, such as "30d" or "1d 12h".
const KeepPattern = `^(forever|[1-9][0-9]*(d|h|d [1-9][0-9]*h)( [1-9][0-9]*m)?` +
	`( [1-9][0-9]*s)?( [1-9][0-9]*ms)?( [1-9][0-9]*µs)?( [1-9][0-9]*ns)?)$`

var keepExpression = regexp.MustCompile(KeepPattern)

// File is the form of a rule in a file. It holds each time as text that matches
// KeepPattern. The place of the file says what the target of the rule is.
type File struct {
	// Keep is how long the rule keeps data.
	Keep string `json:"keep"`
	// KeepLonger is the data that the rule keeps longer.
	KeepLonger []FileEntry `json:"keep_longer"`
}

// FileEntry is the form of an entry of Rule.KeepLonger in a file.
type FileEntry struct {
	// Label is the label of the ranges whose data the entry keeps, or nil for the data
	// inside any range.
	Label *label.Key `json:"label,omitzero"`
	// Keep is how long the entry keeps the data.
	Keep string `json:"keep"`
}

// NewFile returns the form of r in a file.
func NewFile(r Rule) File {
	f := File{Keep: textOf(r.Keep), KeepLonger: make([]FileEntry, len(r.KeepLonger))}
	for i, p := range r.KeepLonger {
		f.KeepLonger[i] = FileEntry{Label: p.Label, Keep: textOf(p.Keep)}
	}
	return f
}

// textOf returns the text of keep in a file.
func textOf(keep *telem.TimeSpan) string {
	if keep == nil {
		return forever
	}
	return keep.String()
}

// parseKeep returns the time that text stands for, or nil for forever.
func parseKeep(text string) (*telem.TimeSpan, error) {
	if text == "" {
		return nil, validate.ErrRequired
	}
	if text == forever {
		return nil, nil
	}
	if !keepExpression.MatchString(text) {
		return nil, errors.Wrap(
			validate.ErrValidation,
			`must be "forever" or at least one hour, such as "30d" or "1d 12h"`,
		)
	}
	span, err := telem.ParseTimeSpan(text)
	if err != nil {
		return nil, err
	}
	return &span, nil
}

// DecodeImExEnvelope returns the rule that env, a File of any version, holds, with no
// key and no target. An unknown version, a field that is not there, and a time that
// does not match KeepPattern are path-scoped validation errors.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Rule, error) {
	// A Rule cannot decode a time in the form of the file.
	rest, err := env.WithoutFields(keepField, keepLongerField)
	if err != nil {
		return Rule{}, err
	}
	r, err := autoDecodeEnvelope(ctx, rest)
	if err != nil {
		return Rule{}, err
	}
	f, err := env.Decode[File]()
	if err != nil {
		return Rule{}, err
	}
	r.Key, r.Target = uuid.Nil(), nil
	if r.Keep, err = parseKeep(f.Keep); err != nil {
		return Rule{}, validate.PathedError(err, keepField)
	}
	if f.KeepLonger == nil {
		return Rule{}, validate.PathedError(validate.ErrRequired, keepLongerField)
	}
	r.KeepLonger = make([]Protection, len(f.KeepLonger))
	for i, e := range f.KeepLonger {
		keep, err := parseKeep(e.Keep)
		if err != nil {
			return Rule{}, validate.PathedError(
				err, keepLongerField, strconv.Itoa(i), keepField,
			)
		}
		r.KeepLonger[i] = Protection{Label: e.Label, Keep: keep}
	}
	return r, nil
}
