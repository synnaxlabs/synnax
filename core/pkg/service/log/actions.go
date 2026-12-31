// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// log.
func (CreatePayload) Handle(Log) (Log, error) {
	return Log{}, actions.CoreOnlyError("a log create")
}

// Handle applies the set to the log's name, group, or project.
func (p SetPayload) Handle(state Log) (Log, error) {
	return edit(state, patch.Set(p))
}

// Handle applies the remove to the log's name, group, or project.
func (p RemovePayload) Handle(state Log) (Log, error) {
	return edit(state, patch.Remove(p))
}

// Handle applies the insert to the log's name, group, or project.
func (p InsertPayload) Handle(state Log) (Log, error) {
	return edit(state, patch.Insert(p))
}

// Handle applies the move to the log's name, group, or project.
func (p MovePayload) Handle(state Log) (Log, error) {
	return edit(state, patch.Move(p))
}

// document is the part of a log that path actions edit.
type document struct {
	Handle  handle.Handle `json:"handle"`
	Name    string        `json:"name"`
	Group   *group.Key    `json:"group,omitzero"`
	Project *project.Key  `json:"project,omitzero"`
}

// edit applies a path action to a copy of the log's document. An action outside the
// document is rejected.
func edit(state Log, a patch.Action) (Log, error) {
	d, err := patch.Edit(
		document{
			Handle:  state.Handle,
			Name:    state.Name,
			Group:   state.Group,
			Project: state.Project,
		},
		a,
	)
	if err != nil {
		return Log{}, err
	}
	state.Handle, state.Name = d.Handle, d.Name
	state.Group, state.Project = d.Group, d.Project
	return state, nil
}

func newSetAction(s patch.Set) Action { return NewSetAction(SetPayload(s)) }

func newRemoveAction(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) }

// Handle appends a default channel entry for the given channel. No-op when the
// channel already has an entry. The inverse RemoveChannel undoes the append
// without preserving the original slice position, so a remove-then-undo cycle
// moves the channel to the end of the list.
func (p AddChannelPayload) Handle(state Log) (Log, error) {
	if channelEntryIndex(state.Channels, p.Channel) != -1 {
		return state, nil
	}
	state.Channels = append(state.Channels, defaultChannelEntry(p.Channel))
	return state, nil
}

// Handle removes the entry for the given channel. No-op when the channel has no
// entry.
func (p RemoveChannelPayload) Handle(state Log) (Log, error) {
	state.Channels = slices.DeleteFunc(state.Channels, func(e ChannelEntry) bool {
		return e.Channel == p.Channel
	})
	return state, nil
}

// Handle inserts the entry if no entry references the same channel, otherwise
// replaces the existing entry in place.
func (p SetChannelEntryPayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Entry.Channel); i != -1 {
		state.Channels[i] = p.Entry
		return state, nil
	}
	state.Channels = append(state.Channels, p.Entry)
	return state, nil
}

// Handle sets the display color of the entry referencing the channel. No-op when
// no entry references it.
func (p SetChannelColorPayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Channel); i != -1 {
		state.Channels[i].Color = p.Color
	}
	return state, nil
}

// Handle sets the numeric notation of the entry referencing the channel. No-op
// when no entry references it.
func (p SetChannelNotationPayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Channel); i != -1 {
		state.Channels[i].Notation = p.Notation
	}
	return state, nil
}

// Handle sets the display precision of the entry referencing the channel, or clears it
// when the payload carries none. No-op when no entry references the channel.
func (p SetChannelPrecisionPayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Channel); i != -1 {
		state.Channels[i].Precision = p.Precision
	}
	return state, nil
}

// Handle sets the human-readable alias of the entry referencing the channel.
// No-op when no entry references it.
func (p SetChannelAliasPayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Channel); i != -1 {
		state.Channels[i].Alias = p.Alias
	}
	return state, nil
}

// Handle sets the format of the values of the timestamp channel. No-op when no entry
// references it.
func (p SetChannelTimestampFormatPayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Channel); i != -1 {
		state.Channels[i].TimestampConfig.Format = p.Format
	}
	return state, nil
}

// Handle sets the time zone of the values of the timestamp channel. No-op when no
// entry references it.
func (p SetChannelTimestampTimeZonePayload) Handle(state Log) (Log, error) {
	if i := channelEntryIndex(state.Channels, p.Channel); i != -1 {
		state.Channels[i].TimestampConfig.TimeZone = p.TimeZone
	}
	return state, nil
}

// Handle repoints the entry referencing From at To in place, preserving the entry's
// position and display configuration. No-op when no entry references From or an entry
// already references To.
func (p SwapChannelPayload) Handle(state Log) (Log, error) {
	if channelEntryIndex(state.Channels, p.To) != -1 {
		return state, nil
	}
	if i := channelEntryIndex(state.Channels, p.From); i != -1 {
		state.Channels[i].Channel = p.To
	}
	return state, nil
}

// Handle sets the size and weight of every line.
func (p SetTextStylePayload) Handle(state Log) (Log, error) {
	state.TextStyle = p.TextStyle
	return state, nil
}

// Handle sets the color of the text, or clears it when the payload carries none.
func (p SetTextColorPayload) Handle(state Log) (Log, error) {
	state.TextColor = p.TextColor
	return state, nil
}

// Handle sets the log-level timestamp precision.
func (p SetTimestampPrecisionPayload) Handle(state Log) (Log, error) {
	state.TimestampPrecision = p.TimestampPrecision
	return state, nil
}

// Handle controls whether channel names are hidden.
func (p SetChannelNamesHiddenPayload) Handle(state Log) (Log, error) {
	state.ChannelNamesHidden = p.ChannelNamesHidden
	return state, nil
}

// Handle controls whether line times are hidden.
func (p SetTimestampsHiddenPayload) Handle(state Log) (Log, error) {
	state.TimestampsHidden = p.TimestampsHidden
	return state, nil
}

// Handle sets the time zone of the line times and day rows.
func (p SetTimeZonePayload) Handle(state Log) (Log, error) {
	state.TimeZone = p.TimeZone
	return state, nil
}

// channelEntryIndex returns the index of the entry referencing the given channel,
// or -1 when no entry references it.
func channelEntryIndex(entries []ChannelEntry, key channel.Key) int {
	return slices.IndexFunc(
		entries,
		func(e ChannelEntry) bool { return e.Channel == key },
	)
}

// defaultChannelEntry builds a channel entry with the schema's default display
// configuration. It has no color, so it renders in the text color of the log.
func defaultChannelEntry(key channel.Key) ChannelEntry {
	return defaults.Fill(ChannelEntry{Channel: key})
}
