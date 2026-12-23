// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
)

// Description returns the text that tells a person what Convert changed in a program,
// and what they must change so that it compiles. It is empty when Convert changed
// nothing and left nothing.
func Description(res Result) string {
	if !res.Parsed {
		return "The upgrade could not read this program. If it uses a time channel, " +
			"replace it with `time.of` and a data channel, such as `time.of(ai_0)`."
	}
	var lines []string
	for _, group := range byChannel(res.Stops) {
		lines = append(lines, stopText(group))
	}
	if len(res.Stops) > 0 && res.Program.Graph != nil {
		lines = append(
			lines, "The Console cannot edit a graph Arc. Write it again as text.",
		)
	}
	for _, l := range res.Limits {
		was := ""
		if l.Level >= 0 {
			was = fmt.Sprintf(
				" In v0.62, it was %d until the first call of `set_authority`.",
				l.Level,
			)
		}
		if l.Imported {
			was += " That call can be in a module that this program imports."
		}
		lines = append(lines, fmt.Sprintf(
			"The authority of `%s` on %s depended on its time channel, which is gone.%s "+
				"Set the authority that you want.",
			l.User.Path,
			places([]Stop{{Site: l.Site}}),
			was,
		))
	}
	read := make(set.Set[channel.Key])
	for _, r := range res.Reads {
		if !read.Contains(r.Channel.Key) {
			read.Add(r.Channel.Key)
			lines = append(lines, fmt.Sprintf(
				"It reads the time of `%s` in place of `%s`, which is gone.",
				r.Source.Path, r.Channel.Path,
			))
			if other, ok := r.other(); ok {
				lines = append(lines, fmt.Sprintf(
					"`%s` also had the times of other channels, such as `%s`. A time at "+
						"which `%s` has no sample no longer counts.",
					r.Channel.Path,
					other.Path,
					r.Source.Path,
				))
			}
		}
	}
	for _, group := range byChannel(res.Stays) {
		ch := group[0].Channel
		path := "`" + ch.Path + "`"
		if ch.Extra != "" {
			path = fmt.Sprintf("`%s`, the new name of `%s`", ch.Extra, ch.Path)
		}
		lines = append(lines, fmt.Sprintf(
			"On %s, it reads %s. That channel no longer gets the times of %s, only "+
				"those that a task or an Arc writes to it.",
			places(group), path,
			join(lo.Map(ch.Users, func(u User, _ int) string {
				return "`" + u.Path + "`"
			})),
		))
	}
	for _, c := range res.Extra {
		lines = append(lines, fmt.Sprintf(
			"It writes to `%s` in place of `%s`, which is gone.", c.Extra, c.Path,
		))
	}
	return strings.Join(lines, " ")
}

// byChannel returns stops in groups of one channel and one kind, in their order.
func byChannel(stops []Stop) [][]Stop {
	type kind struct {
		channel                  channel.Key
		// node is true for a graph node, which nobody can edit.
		writes, authority, input, node bool
	}
	groups := lo.PartitionBy(stops, func(s Stop) kind {
		return kind{
			channel:   s.Channel.Key,
			writes:    len(s.Writes) > 0,
			authority: len(s.Authority) > 0,
			input:     s.Input,
			node:      s.Node != "",
		}
	})
	return groups
}

// stopText returns the text for stops, the uses of one channel that need one change.
func stopText(stops []Stop) string {
	first, where := stops[0], places(stops)
	state := fmt.Sprintf("`%s` is gone.", first.Channel.Path)
	if first.Node != "" {
		return state + " " + nodeText(stops)
	}
	if len(first.Authority) > 0 {
		return fmt.Sprintf(
			"%s On %s, set the authority of %s in its place.",
			state, where,
			join(lo.Map(first.Authority, func(u User, _ int) string {
				return "`" + u.Path + "`"
			})),
		)
	}
	if len(first.Writes) == 0 && first.Input {
		return fmt.Sprintf(
			"%s On %s, give the function `%s` in its place, and change the function to "+
				"read the time of that input with `time.of`.",
			state,
			where,
			first.Source.Path,
		)
	}
	if len(first.Writes) == 0 {
		return fmt.Sprintf(
			"%s Change %s, for example to `time.of(%s)`.",
			state, where,
			parser.ChannelText(first.Source.Path, func(string) bool { return false }),
		)
	}
	verb := "writes"
	if len(stops) > 1 {
		verb = "write"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s Remove %s, which %s it.", state, where, verb)
	var own []string
	for _, w := range first.Writes {
		if w.Copy == "" {
			own = append(own, "`"+w.Path+"`")
		}
	}
	if len(own) > 0 {
		get, them := "gets", "it"
		if len(own) > 1 {
			get, them = "get", "them"
		}
		fmt.Fprintf(
			&out,
			" Then %s %s the time at which the Arc writes %s.", join(own), get, them,
		)
	}
	for _, w := range first.Writes {
		if w.Copy != "" {
			fmt.Fprintf(&out, " Then `%s` has the time of `%s`.", w.Path, w.Copy)
		}
	}
	return out.String()
}

// nodeText returns what the graph nodes of stops, which need one change, do with their
// channel.
func nodeText(stops []Stop) string {
	first, where := stops[0], places(stops)
	paths := func(users []User) string {
		return join(lo.Map(users, func(u User, _ int) string {
			return "`" + u.Path + "`"
		}))
	}
	switch {
	case len(first.Authority) > 0:
		return fmt.Sprintf(
			"The authority of %s is set on it by %s.", paths(first.Authority), where,
		)
	case len(first.Writes) > 0:
		return fmt.Sprintf(
			"The time of %s is written to it by %s.",
			paths(lo.Map(first.Writes, func(w Write, _ int) User { return w.User })),
			where,
		)
	}
	return fmt.Sprintf(
		"The time of `%s` is read from it by %s.", first.Source.Path, where,
	)
}

// places returns the places of stops, such as "lines 3 and 5 of `f`".
func places(stops []Stop) string {
	groups := lo.PartitionBy(stops, func(s Stop) string {
		if s.Node != "" {
			return "\x00"
		}
		return s.Function
	})
	parts := make([]string, 0, len(groups))
	for _, group := range groups {
		var names []string
		one, many := "line ", "lines "
		slices.SortStableFunc(group, func(a, b Stop) int {
			return cmp.Compare(a.Line, b.Line)
		})
		for _, s := range group {
			name := strconv.Itoa(s.Line)
			if s.Node != "" {
				one, many, name = "node ", "nodes ", "`"+s.Node+"`"
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		text := one + join(names)
		if len(names) > 1 {
			text = many + join(names)
		}
		if f := group[0].Function; f != "" {
			text += " of `" + f + "`"
		}
		parts = append(parts, text)
	}
	return join(parts)
}

// join returns names as a list in a sentence.
func join(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}
