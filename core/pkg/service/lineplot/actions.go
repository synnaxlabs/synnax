// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot

import (
	"reflect"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// line plot.
func (CreatePayload) Handle(LinePlot) (LinePlot, error) {
	return LinePlot{}, actions.CoreOnlyError("a line plot create")
}

// Handle applies the set to the line plot's name, group, or project.
func (p SetPayload) Handle(state LinePlot) (LinePlot, error) {
	return edit(state, patch.Set(p))
}

// Handle applies the remove to the line plot's name, group, or project.
func (p RemovePayload) Handle(state LinePlot) (LinePlot, error) {
	return edit(state, patch.Remove(p))
}

// Handle applies the insert to the line plot's name, group, or project.
func (p InsertPayload) Handle(state LinePlot) (LinePlot, error) {
	return edit(state, patch.Insert(p))
}

// Handle applies the move to the line plot's name, group, or project.
func (p MovePayload) Handle(state LinePlot) (LinePlot, error) {
	return edit(state, patch.Move(p))
}

// document is the part of a line plot that path actions edit.
type document struct {
	Handle  handle.Handle `json:"handle"`
	Name    string        `json:"name"`
	Group   *group.Key    `json:"group,omitzero"`
	Project *project.Key  `json:"project,omitzero"`
}

// edit applies a path action to a copy of the line plot's document. An action outside
// the document is rejected.
func edit(state LinePlot, a patch.Action) (LinePlot, error) {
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
		return LinePlot{}, err
	}
	state.Handle, state.Name = d.Handle, d.Name
	state.Group, state.Project = d.Group, d.Project
	return state, nil
}

func newSetAction(s patch.Set) Action { return NewSetAction(SetPayload(s)) }

func newRemoveAction(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) }

// Handle sets whether the plot title is shown above the plot.
func (p SetTitleVisiblePayload) Handle(state LinePlot) (LinePlot, error) {
	state.Title.Visible = p.Visible
	return state, nil
}

// Handle sets the size and weight of the plot title.
func (p SetTitleStylePayload) Handle(state LinePlot) (LinePlot, error) {
	state.Title.TextStyle = p.TextStyle
	return state, nil
}

// Handle sets the color of the plot title. A nil color resets it.
func (p SetTitleColorPayload) Handle(state LinePlot) (LinePlot, error) {
	state.Title.TextColor = p.TextColor
	return state, nil
}

// Handle sets whether the plot legend is hidden.
func (p SetLegendHiddenPayload) Handle(state LinePlot) (LinePlot, error) {
	state.Legend.Hidden = p.Hidden
	return state, nil
}

// Handle sets the anchor position of the plot legend.
func (p SetLegendPositionPayload) Handle(state LinePlot) (LinePlot, error) {
	state.Legend.Position = p.Position
	return state, nil
}

// Handle appends the channel to the channels slice bound to the y-axis named
// by AxisKey. No-op when the channel is already bound to that axis. The
// inverse RemoveChannel undoes the append without preserving the original
// slice position, so a remove-then-undo cycle moves the channel to the end
// of the list. Channel order does not affect rendering, so this is accepted.
func (p AddChannelPayload) Handle(state LinePlot) (LinePlot, error) {
	if !p.AxisKey.IsValid() {
		return LinePlot{}, errors.Wrapf(
			validate.ErrValidation,
			"unknown y-axis %q",
			p.AxisKey,
		)
	}
	slice := yAxisSlice(&state.Channels, p.AxisKey)
	if slices.Contains(*slice, p.Channel) {
		return state, nil
	}
	*slice = append(*slice, p.Channel)
	state.Lines = v11.ReconcileLines(state.Key, state.Channels, state.Lines)
	return state, nil
}

// Handle removes the channel from the y-axis named by AxisKey. No-op when
// the channel is not present. See AddChannel for the inverse-position
// caveat that affects undo.
func (p RemoveChannelPayload) Handle(state LinePlot) (LinePlot, error) {
	if !p.AxisKey.IsValid() {
		return LinePlot{}, errors.Wrapf(
			validate.ErrValidation,
			"unknown y-axis %q",
			p.AxisKey,
		)
	}
	slice := yAxisSlice(&state.Channels, p.AxisKey)
	*slice = slices.DeleteFunc(
		*slice,
		func(c channel.Key) bool { return c == p.Channel },
	)
	state.Lines = v11.ReconcileLines(state.Key, state.Channels, state.Lines)
	return state, nil
}

// Handle replaces the entire set of channels bound to the y-axis named by
// AxisKey, reconciling the line set. Channels dropped from the set lose their
// lines; channels new to it gain default-styled lines. Surviving channels keep
// their existing line styling.
func (p SetChannelsPayload) Handle(state LinePlot) (LinePlot, error) {
	if !p.AxisKey.IsValid() {
		return LinePlot{}, errors.Wrapf(
			validate.ErrValidation,
			"unknown y-axis %q",
			p.AxisKey,
		)
	}
	slice := yAxisSlice(&state.Channels, p.AxisKey)
	*slice = slices.Clone(p.Channels)
	state.Lines = v11.ReconcileLines(state.Key, state.Channels, state.Lines)
	return state, nil
}

// Handle sets the x1 channel and kind. A change of either resets the x1 bounds to auto,
// as they mean nothing for another channel or kind. A time axis has no unit. The Core
// writer checks that the kind matches the channel.
func (p SetXChannelPayload) Handle(state LinePlot) (LinePlot, error) {
	x := &state.Axes.X1
	if !reflect.DeepEqual(state.Channels.X1, p.Channel) ||
		!reflect.DeepEqual(x.Kind, p.Kind) {
		x.Bounds = nil
		x.ManualBounds = ManualBounds{}
	}
	state.Channels.X1 = p.Channel
	setXKind(x, p.Kind)
	state.Lines = v11.ReconcileLines(state.Key, state.Channels, state.Lines)
	return state, nil
}

// Handle appends the range reference to the plot's ranges. No-op when a reference to
// the same range or window is already present.
func (p AddRangePayload) Handle(state LinePlot) (LinePlot, error) {
	if slices.ContainsFunc(state.Ranges, func(r ranger.Ref) bool {
		return v11.SameRange(r, p.Range)
	}) {
		return state, nil
	}
	state.Ranges = append(slices.Clone(state.Ranges), p.Range)
	return state, nil
}

// Handle removes the reference to the same range or window as Range from the plot's
// ranges. No-op when there is none. Relative x axes return to absolute time when no
// range left has a zero.
func (p RemoveRangePayload) Handle(state LinePlot) (LinePlot, error) {
	next := slices.DeleteFunc(
		slices.Clone(state.Ranges),
		func(r ranger.Ref) bool { return v11.SameRange(r, p.Range) },
	)
	if len(next) == len(state.Ranges) {
		return state, nil
	}
	state.Ranges = next
	return absoluteWithoutZero(state), nil
}

// Handle replaces the plot's range references, dropping each reference to a range or
// window that an earlier one names. A reference to a range or window the plot already
// shows keeps its T0 and color unless the new reference sets them. Lines style
// channels, so they are unaffected. No-op when no reference is added, removed, or
// changed. Relative x axes return to absolute time when no range left has a zero.
func (p SetRangesPayload) Handle(state LinePlot) (LinePlot, error) {
	next := v11.UniqueRanges(p.Ranges)
	for i, r := range next {
		idx := slices.IndexFunc(state.Ranges, func(o ranger.Ref) bool {
			return v11.SameRange(o, r)
		})
		if idx != -1 {
			next[i] = keepSettings(state.Ranges[idx], r)
		}
	}
	if containsEach(state.Ranges, next) && containsEach(next, state.Ranges) {
		return state, nil
	}
	state.Ranges = next
	return absoluteWithoutZero(state), nil
}

// containsEach returns true if refs has a reference to each range or window of want,
// with the same T0 and color.
func containsEach(refs, want []ranger.Ref) bool {
	for _, w := range want {
		if !slices.ContainsFunc(refs, func(r ranger.Ref) bool {
			return v11.SameRange(r, w) && sameSettings(r, w)
		}) {
			return false
		}
	}
	return true
}

// sameSettings returns true if a and b have the same T0 and color.
func sameSettings(a, b ranger.Ref) bool {
	aT0, aColor := settings(a)
	bT0, bColor := settings(b)
	return reflect.DeepEqual(aT0, bT0) && reflect.DeepEqual(aColor, bColor)
}

// hasZero returns true if a relative x axis draws r: a saved range and a fixed window
// have a zero, and a rolling window has none.
func hasZero(r ranger.Ref) bool {
	switch v := r.Variant.(type) {
	case ranger.KeyRef:
		return true
	case ranger.WindowRef:
		_, static := v.Window.Variant.(telem.StaticWindow)
		return static
	}
	return false
}

// absoluteTime returns the kind of an x axis that plots against absolute time.
func absoluteTime() XAxisKind {
	return XAxisKind{Variant: TimeXAxisKind{Mode: TimeModeAbsolute}}
}

// absoluteWithoutZero sets each relative x axis of state to absolute time when no range
// of the plot has a zero, as a relative axis would draw nothing.
func absoluteWithoutZero(state LinePlot) LinePlot {
	if slices.ContainsFunc(state.Ranges, hasZero) {
		return state
	}
	x := &state.Axes.X1
	if t, ok := x.Kind.Variant.(TimeXAxisKind); ok && t.Mode == TimeModeRelative {
		x.Kind = absoluteTime()
		x.Bounds = nil
		x.ManualBounds = ManualBounds{}
	}
	return state
}

// keepSettings returns next with the T0 and color of prev in each field next leaves
// unset.
func keepSettings(prev, next ranger.Ref) ranger.Ref {
	t0, c := settings(prev)
	switch n := next.Variant.(type) {
	case ranger.KeyRef:
		n.T0 = lo.CoalesceOrEmpty(n.T0, t0)
		n.Color = lo.CoalesceOrEmpty(n.Color, c)
		return ranger.Ref{Variant: n}
	case ranger.WindowRef:
		n.Color = lo.CoalesceOrEmpty(n.Color, c)
		return ranger.Ref{Variant: n}
	}
	return next
}

// settings returns the T0 and color of r. A window has no T0.
func settings(r ranger.Ref) (*telem.TimeStamp, *color.Ref) {
	switch v := r.Variant.(type) {
	case ranger.KeyRef:
		return v.T0, v.Color
	case ranger.WindowRef:
		return nil, v.Color
	}
	return nil, nil
}

// Handle sets the zero of the saved range on a relative time axis. A nil T0 resets it
// to the range start.
func (p SetRangeT0Payload) Handle(state LinePlot) (LinePlot, error) {
	state.Ranges = slices.Clone(state.Ranges)
	for i, r := range state.Ranges {
		if k, ok := r.Variant.(ranger.KeyRef); ok && k.Key == p.Range {
			k.T0 = p.T0
			state.Ranges[i].Variant = k
		}
	}
	return state, nil
}

// Handle sets the color of the reference to the same range or window as Range.
func (p SetRangeColorPayload) Handle(state LinePlot) (LinePlot, error) {
	state.Ranges = slices.Clone(state.Ranges)
	for i, r := range state.Ranges {
		if !v11.SameRange(r, p.Range) {
			continue
		}
		switch v := r.Variant.(type) {
		case ranger.KeyRef:
			v.Color = &p.Color
			state.Ranges[i].Variant = v
		case ranger.WindowRef:
			v.Color = &p.Color
			state.Ranges[i].Variant = v
		}
	}
	return state, nil
}

// Handle sets the label rendered along the axis named by key.
func (p SetAxisLabelPayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	*axis.label = p.Label
	return state, nil
}

// Handle sets the unit that the axis identified by key draws in.
func (p SetAxisUnitsPayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	*axis.units = p.Units
	return state, nil
}

// Handle sets the orientation in which the axis label is laid out.
func (p SetAxisLabelDirectionPayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	*axis.labelDirection = p.LabelDirection
	return state, nil
}

// Handle sets the size and weight of the axis label.
func (p SetAxisLabelStylePayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	*axis.labelStyle = p.LabelStyle
	return state, nil
}

// Handle sets the color of the axis label. A nil color resets it.
func (p SetAxisLabelColorPayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	*axis.labelColor = p.LabelColor
	return state, nil
}

// Handle sets the axis value-space window together with its per-edge auto flags. A
// manual edge without bounds is invalid, since absent bounds mean both edges are auto.
func (p SetAxisBoundsPayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	if p.Bounds == nil && (p.ManualBounds.Lower || p.ManualBounds.Upper) {
		return LinePlot{}, errors.Wrap(
			validate.ErrValidation,
			"a manual edge needs bounds",
		)
	}
	*axis.bounds = p.Bounds
	*axis.manualBounds = p.ManualBounds
	return state, nil
}

// Handle sets the target pixel distance between adjacent tick marks.
func (p SetAxisTickSpacingPayload) Handle(state LinePlot) (LinePlot, error) {
	axis, ok := axisPointer(&state.Axes, p.Key)
	if !ok {
		return LinePlot{}, unknownAxisKey(p.Key)
	}
	*axis.tickSpacing = p.TickSpacing
	return state, nil
}

func unknownAxisKey(k AxisKey) error {
	return errors.Wrapf(validate.ErrValidation, "unknown axis_key %q", k)
}

// axisFields points at the fields that every axis has.
type axisFields struct {
	label          *string
	labelDirection *spatial.Direction
	labelStyle     *text.Ref
	labelColor     **color.Ref
	bounds         **spatial.ClosedBounds
	manualBounds   *ManualBounds
	tickSpacing    *float64
	units          *string
}

// axisPointer returns pointers to the fields of the axis with the given key so
// handlers can set into it in place, or false if the key is not a valid axis.
func axisPointer(a *Axes, k AxisKey) (axisFields, bool) {
	var y *YAxis
	switch k {
	case AxisKeyX1:
		x := &a.X1
		return axisFields{
			&x.Label, &x.LabelDirection, &x.LabelStyle, &x.LabelColor,
			&x.Bounds, &x.ManualBounds, &x.TickSpacing, &x.Units,
		}, true
	case AxisKeyY1:
		y = &a.Y1
	case AxisKeyY2:
		y = &a.Y2
	case AxisKeyY3:
		y = &a.Y3
	case AxisKeyY4:
		y = &a.Y4
	default:
		return axisFields{}, false
	}
	return axisFields{
		&y.Label, &y.LabelDirection, &y.LabelStyle, &y.LabelColor,
		&y.Bounds, &y.ManualBounds, &y.TickSpacing, &y.Units,
	}, true
}

// Handle sets the label of the line identified by key. A nil label resets it.
func (p SetLineLabelPayload) Handle(state LinePlot) (LinePlot, error) {
	if l := linePointer(&state, p.Key); l != nil {
		l.Label = p.Label
	}
	return state, nil
}

// Handle sets the color of the line identified by key. A nil color resets it.
func (p SetLineColorPayload) Handle(state LinePlot) (LinePlot, error) {
	if l := linePointer(&state, p.Key); l != nil {
		l.Color = p.Color
	}
	return state, nil
}

// Handle sets the stroke width, in pixels, of the line identified by key.
func (p SetLineStrokeWidthPayload) Handle(state LinePlot) (LinePlot, error) {
	if l := linePointer(&state, p.Key); l != nil {
		l.StrokeWidth = p.StrokeWidth
	}
	return state, nil
}

// Handle sets how the line identified by key reduces a pixel group.
func (p SetLineAggregationPayload) Handle(state LinePlot) (LinePlot, error) {
	if l := linePointer(&state, p.Key); l != nil {
		l.Aggregation = p.Aggregation
	}
	return state, nil
}

// Handle sets the number of sample groups per pixel column of the line by key.
func (p SetLineDetailPayload) Handle(state LinePlot) (LinePlot, error) {
	if l := linePointer(&state, p.Key); l != nil {
		l.Detail = p.Detail
	}
	return state, nil
}

// linePointer returns a pointer to the line with the given key so handlers can
// set into it in place, or nil if no such line exists.
func linePointer(state *LinePlot, key string) *Line {
	for i := range state.Lines {
		if state.Lines[i].Key == key {
			return &state.Lines[i]
		}
	}
	return nil
}

// Handle replaces the line with the same key in place, inserting it when no such
// line exists yet. The fine-grained SetLine* actions cover per-field edits; this
// full-object form restores a line dropped by reconciliation.
func (p SetLinePayload) Handle(state LinePlot) (LinePlot, error) {
	if l := linePointer(&state, p.Line.Key); l != nil {
		*l = p.Line
		return state, nil
	}
	state.Lines = append(state.Lines, p.Line)
	return state, nil
}

// Handle inserts the rule if no rule with the same key exists, otherwise
// replaces the existing entry in place.
func (p SetRulePayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Rule.Key); r != nil {
		*r = p.Rule
		return state, nil
	}
	state.Rules = append(state.Rules, p.Rule)
	return state, nil
}

// Handle removes the rule with the given key. No-op when not present.
func (p RemoveRulePayload) Handle(state LinePlot) (LinePlot, error) {
	state.Rules = slices.DeleteFunc(
		state.Rules,
		func(r Rule) bool { return r.Key == p.Key },
	)
	return state, nil
}

// rulePointer returns a pointer to the rule with the given key so handlers can
// set into it in place, or nil if no such rule exists.
func rulePointer(state *LinePlot, key string) *Rule {
	for i := range state.Rules {
		if state.Rules[i].Key == key {
			return &state.Rules[i]
		}
	}
	return nil
}

// Handle sets the label of the rule identified by key.
func (p SetRuleLabelPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.Label = p.Label
	}
	return state, nil
}

// Handle sets the color of the rule identified by key. A nil color resets it.
func (p SetRuleColorPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.Color = p.Color
	}
	return state, nil
}

// Handle sets the axis the rule identified by key is anchored to.
func (p SetRuleAxisPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.Axis = p.Axis
	}
	return state, nil
}

// Handle sets the line width of the rule identified by key.
func (p SetRuleLineWidthPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.LineWidth = p.LineWidth
	}
	return state, nil
}

// Handle sets the dash length of the rule identified by key.
func (p SetRuleLineDashPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.LineDash = p.LineDash
	}
	return state, nil
}

// Handle sets the unit label of the rule identified by key.
func (p SetRuleUnitsPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.Units = p.Units
	}
	return state, nil
}

// Handle sets the value-space position of the rule identified by key.
func (p SetRulePositionPayload) Handle(state LinePlot) (LinePlot, error) {
	if r := rulePointer(&state, p.Key); r != nil {
		r.Position = p.Position
	}
	return state, nil
}

// yAxisSlice returns a pointer to the channels slice for the given y-axis
// key so handlers can append or filter in place. Callers must have already
// validated k via IsValid; a non-matching key here means the y-axis enum
// gained a member that wasn't wired through, so panic loudly rather than
// returning nil for callers to dereference.
func yAxisSlice(c *Channels, k YAxisKey) *[]channel.Key {
	switch k {
	case YAxisKeyY1:
		return &c.Y1
	case YAxisKeyY2:
		return &c.Y2
	case YAxisKeyY3:
		return &c.Y3
	case YAxisKeyY4:
		return &c.Y4
	default:
		panic(errors.Newf("lineplot: yAxisSlice called with non-y-axis %q", k))
	}
}
