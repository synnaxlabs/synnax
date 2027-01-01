// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v14

import (
	"context"
	"reflect"

	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// MigrateControlStateConfig lifts a v13 control state config to v14, which shows one
// icon in place of the chip and the indicator. The control state stays hidden when v13
// hid it, or hid both of its parts. It drops the authority, which a click on the chip
// asked for, as a click on the icon takes one step above the holder. It drops the side,
// which MigrateSchematic keeps in the places of the node.
func MigrateControlStateConfig(
	_ context.Context,
	old v13.ControlStateConfig,
) (ControlStateConfig, error) {
	return ControlStateConfig{
		Hidden: old.Hidden || (old.ChipHidden && old.IndicatorHidden),
	}, nil
}

// unturned maps the side of the screen that an item sits on to its side before a body
// with each orientation turns. A body that faces left is not turned.
var unturned = map[spatial.OuterLocation]map[spatial.Location]spatial.Location{
	spatial.OuterLocationRight: {
		spatial.LocationTop:    spatial.LocationBottom,
		spatial.LocationRight:  spatial.LocationLeft,
		spatial.LocationBottom: spatial.LocationTop,
		spatial.LocationLeft:   spatial.LocationRight,
	},
	spatial.OuterLocationTop: {
		spatial.LocationTop:    spatial.LocationRight,
		spatial.LocationRight:  spatial.LocationBottom,
		spatial.LocationBottom: spatial.LocationLeft,
		spatial.LocationLeft:   spatial.LocationTop,
	},
	spatial.OuterLocationBottom: {
		spatial.LocationTop:    spatial.LocationLeft,
		spatial.LocationRight:  spatial.LocationTop,
		spatial.LocationBottom: spatial.LocationRight,
		spatial.LocationLeft:   spatial.LocationBottom,
	},
}

// placeItems stores the side of each label and control state of old that a person moved
// in the places of its node in s, and the side of each caret that a tank showed, as the
// place of its number. A v13 item kept its side of the screen when its body turned, and
// a place turns with the body, so each side goes through unturned.
func placeItems(s *Schematic, old v13.Schematic) {
	for i, n := range old.Nodes {
		// An off-page reference draws its label in its body.
		if _, ok := n.Config.Variant.(v13.OffPageReferenceNodeConfig); ok {
			continue
		}
		label, ok := labelOf(n.Config)
		if !ok {
			continue
		}
		variant := reflect.New(reflect.TypeOf(s.Nodes[i].Config.Variant)).Elem()
		variant.Set(reflect.ValueOf(s.Nodes[i].Config.Variant))
		labeled, ok := reflect.TypeAssert[*LabeledConfig](
			variant.FieldByName("LabeledConfig").Addr(),
		)
		if !ok {
			continue
		}
		items := []PlacedItem{}
		place := func(item ItemKind, side spatial.Location) {
			if turns(s.Nodes[i].Config.Variant) {
				if from, ok := unturned[labeled.Orientation][side]; ok {
					side = from
				}
			}
			items = append(items, PlacedItem{Item: item, Side: side})
		}
		if side := label.Orientation; side.IsValid() &&
			side != spatial.LocationTop &&
			(side != spatial.LocationCenter || holdsLabel(n.Config.Variant)) {
			place(ItemKindLabel, side)
		}
		if side, ok := controlSide(n.Config.Variant); ok && side.IsValid() &&
			side != spatial.LocationBottom &&
			side != spatial.LocationCenter {
			place(ItemKindControl, side)
		}
		if side, ok := caretSide(n.Config.Variant); ok {
			place(ItemKindReadout, side)
		}
		if len(items) == 0 {
			continue
		}
		if len(items) == 2 && controlFirst(n.Config.Variant) {
			items[0], items[1] = items[1], items[0]
		}
		labeled.Places.Items = items
		s.Nodes[i].Config.Variant = as[NodeConfigVariant](variant.Interface())
	}
}

// controlSide returns the side of the control state of cfg, or false when its variant
// has none.
func controlSide(cfg v13.NodeConfigVariant) (spatial.Location, bool) {
	f := reflect.ValueOf(cfg).FieldByName("Control")
	if !f.IsValid() {
		return "", false
	}
	control, ok := reflect.TypeAssert[v13.ControlStateConfig](f)
	return control.Orientation, ok
}

// caretSide returns where the caret of cfg sat, or false when it showed none. A caret
// over or under the surface of the liquid sat inside the tank.
func caretSide(cfg v13.NodeConfigVariant) (spatial.Location, bool) {
	tank, ok := cfg.(v13.TankNodeConfig)
	if !ok || !tank.CaretVisible {
		return "", false
	}
	switch tank.CaretSide {
	case spatial.OuterLocationLeft:
		return spatial.LocationLeft, true
	case spatial.OuterLocationRight:
		return spatial.LocationRight, true
	default:
		return spatial.LocationCenter, true
	}
}

// turns returns whether the body of cfg turns with its orientation. The items around a
// body that stays still keep to the sides of the screen.
func turns(cfg NodeConfigVariant) bool {
	switch cfg.(type) {
	case SymbolNodeConfig, CylinderNodeConfig, PolygonNodeConfig, ScaleNodeConfig:
		return true
	default:
		return false
	}
}

// holdsLabel returns whether the body of cfg drew a label at its center.
func holdsLabel(cfg v13.NodeConfigVariant) bool {
	switch cfg.(type) {
	case v13.BoxNodeConfig, v13.TankNodeConfig:
		return true
	default:
		return false
	}
}

// controlFirst returns whether cfg drew its control state before its label on a side
// that holds both.
func controlFirst(cfg v13.NodeConfigVariant) bool {
	switch cfg.(type) {
	case v13.InputNodeConfig, v13.SelectNodeConfig, v13.SetpointNodeConfig:
		return true
	default:
		return false
	}
}
