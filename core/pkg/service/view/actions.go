// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package view

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// view.
func (CreatePayload) Handle(View) (View, error) {
	return View{}, actions.CoreOnlyError("a view create")
}

// Handle applies the set to the view's document.
func (p SetPayload) Handle(v View) (View, error) {
	return edit(v, patch.Set(p))
}

// Handle applies the remove to the view's document.
func (p RemovePayload) Handle(v View) (View, error) {
	return edit(v, patch.Remove(p))
}

// Handle applies the insert to the view's document.
func (p InsertPayload) Handle(v View) (View, error) {
	return edit(v, patch.Insert(p))
}

// Handle applies the move to the view's document.
func (p MovePayload) Handle(v View) (View, error) {
	return edit(v, patch.Move(p))
}

// document is the part of a view that path actions edit. W is the where of the view's
// variant.
type document[W any] struct {
	Name  string       `json:"name"`
	Icon  *string      `json:"icon,omitzero"`
	Color *color.Color `json:"color,omitzero"`
	Where *W           `json:"where,omitzero"`
}

func newDocument[W any](b Base, where *W) document[W] {
	return document[W]{Name: b.Name, Icon: b.Icon, Color: b.Color, Where: where}
}

func (d document[W]) base(key Key) Base {
	return Base{Key: key, Name: d.Name, Icon: d.Icon, Color: d.Color}
}

// rangeDocument is the part of a range view that path actions edit.
type rangeDocument struct {
	document[ranger.Where]
	Sort   RangeSort   `json:"sort"`
	Layout RangeLayout `json:"layout"`
}

// statusDocument is the part of a status view that path actions edit.
type statusDocument struct {
	document[status.Where]
	Sort StatusSort `json:"sort"`
}

// channelDocument is the part of a channel view that path actions edit.
type channelDocument struct {
	document[channel.Where]
	Sort     ChannelSort     `json:"sort"`
	Grouping ChannelGrouping `json:"grouping"`
}

// edit applies a path action to a copy of the view's document. An action outside the
// document, such as a path to the view's type, is rejected.
func edit(v View, a patch.Action) (View, error) {
	switch variant := v.Variant.(type) {
	case RangeView:
		d, err := patch.Edit(
			rangeDocument{
				document: newDocument(variant.Base, variant.Where),
				Sort:     variant.Sort,
				Layout:   variant.Layout,
			},
			a,
		)
		if err != nil {
			return View{}, err
		}
		variant.Base, variant.Where = d.base(variant.Key), d.Where
		variant.Sort, variant.Layout = d.Sort, d.Layout
		return View{Variant: variant}, nil
	case StatusView:
		d, err := patch.Edit(
			statusDocument{
				document: newDocument(variant.Base, variant.Where),
				Sort:     variant.Sort,
			},
			a,
		)
		if err != nil {
			return View{}, err
		}
		variant.Base, variant.Where = d.base(variant.Key), d.Where
		variant.Sort = d.Sort
		return View{Variant: variant}, nil
	case ChannelView:
		d, err := patch.Edit(
			channelDocument{
				document: newDocument(variant.Base, variant.Where),
				Sort:     variant.Sort,
				Grouping: variant.Grouping,
			},
			a,
		)
		if err != nil {
			return View{}, err
		}
		variant.Base, variant.Where = d.base(variant.Key), d.Where
		variant.Sort, variant.Grouping = d.Sort, d.Grouping
		return View{Variant: variant}, nil
	}
	return View{}, errors.Newf(
		"view %s has the unknown variant %T",
		v.Base().Key,
		v.Variant,
	)
}
