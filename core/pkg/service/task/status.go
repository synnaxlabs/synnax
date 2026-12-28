// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// NewStatusDetails builds StatusDetails for a status reported by the live instance of
// t, echoing the config hash the instance was built from and the rack it runs on. t
// must be the task the instance was built from, not a later revision.
func NewStatusDetails(t Task, running bool) StatusDetails {
	return StatusDetails{
		Running:    running,
		ConfigHash: t.ConfigHash,
		Rack:       t.Rack,
	}
}

// Drifted reports whether the live instance of t differs from the stored task: it runs,
// and its config or its rack is not the one of t. A redeploy would then change it. An
// instance that does not run never drifts, and neither does one whose status has no
// config hash, because what it runs is unknown. status is nil when t has none.
func Drifted(t Task, status *Status) bool {
	if status == nil || !status.Details.Running || status.Details.ConfigHash == "" {
		return false
	}
	return status.Details.ConfigHash != t.ConfigHash ||
		lo.FromPtr(status.Details.Rack) != lo.FromPtr(t.Rack)
}

// Describe returns the text of err for the description of a task status. A validation
// error reads as sentences with no config path, one line per joined error, then says to
// change the config and deploy the task. Its text must name its subject. Any other
// error keeps its text.
func Describe(err error) string {
	if !errors.Is(err, validate.ErrValidation) {
		return err.Error()
	}
	return Sentences(err) + " Change the config, then deploy the task."
}

// Sentences returns err as a sentence with no config path and no validation suffix, one
// line for each member of a joined err.
func Sentences(err error) string {
	if members := errors.UnwrapMulti(err); members != nil {
		lines := make([]string, len(members))
		for i, m := range members {
			lines[i] = Sentences(m)
		}
		return strings.Join(lines, "\n")
	}
	text := errors.MessageWithout(err, validate.ErrValidation)
	if p, ok := errors.AsType[validate.PathError](err); ok {
		// The text that wraps p, such as the target it names, stays.
		text = strings.Replace(text, strings.Join(p.Path, ".")+": ", "", 1)
	}
	return sentence(text)
}

// sentence returns s with an upper case first letter and a period at its end.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + strings.TrimSuffix(s[n:], ".") + "."
}
