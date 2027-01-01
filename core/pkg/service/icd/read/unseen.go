// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"strconv"
	"strings"

	"github.com/samber/lo"
)

// maxUnseen is the most fields that Unseen.Note names.
const maxUnseen = 10

// Unseen describes the fields of the sources of a task that skip their invalid values
// and had no valid value yet in the current run. It is not safe for concurrent use,
// also not with a Decode of its sources.
type Unseen struct {
	sources []unseenSource
	// note is the result of the last Note.
	note string
	// changed is true when the fields can differ from the ones that note names.
	changed bool
}

type unseenSource struct {
	*Source
	from string
}

// Add adds the fields of s. from names s in the note, such as its topic. A source
// belongs to one Unseen.
func (u *Unseen) Add(s *Source, from string) {
	u.sources = append(u.sources, unseenSource{Source: s, from: from})
	for _, g := range s.groups {
		if g.skips != nil {
			g.skips.unseen = u
		}
	}
}

// Reset forgets which fields had a value. A task calls it at the start of each run.
func (u *Unseen) Reset() {
	for _, s := range u.sources {
		for _, g := range s.groups {
			if g.skips != nil {
				g.skips.missed, g.skips.valid = false, false
			}
		}
	}
	u.changed = true
}

// Note returns the description of the status of a task that waits for the first valid
// value of its fields, or an empty string when it waits for none. It names the message
// of a field too when the Read of the field has more than one. It leaves out a field
// that no payload has missed. A task can call it after each read, because it builds the
// text only after the fields change.
func (u *Unseen) Note() string {
	if u.changed {
		u.note, u.changed = u.describe(), false
	}
	return u.note
}

func (u *Unseen) describe() string {
	var names []string
	for _, s := range u.sources {
		for _, g := range s.groups {
			if g.skips == nil || !g.skips.missed || g.skips.valid {
				continue
			}
			name := g.skips.name
			if len(s.reads) > 1 {
				name += " of " + g.Message
			}
			names = append(names, name+" ("+s.from+")")
		}
	}
	names = lo.Uniq(names)
	if len(names) == 0 {
		return ""
	}
	if more := len(names) - maxUnseen; more > 0 {
		names = append(names[:maxUnseen], strconv.Itoa(more)+" more")
	}
	sep := " "
	if len(names) > 2 {
		sep = ", "
	}
	if last := len(names) - 1; last > 0 {
		names[last] = "and " + names[last]
	}
	return "Waiting for the first valid value of " + strings.Join(names, sep) + "."
}
