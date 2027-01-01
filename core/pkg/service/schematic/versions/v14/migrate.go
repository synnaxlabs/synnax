// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v14 holds the version 14 format of a schematic, which is the current format.
// The Core stores and exports schematics in it, and its migration upgrades version 13
// schematics to it.
package v14

import (
	"context"
	"fmt"
	"reflect"
	"uuid"

	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	text "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	xcolor "github.com/synnaxlabs/x/color/versions/v2"
	"github.com/synnaxlabs/x/set"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// MigrateSchematic lifts a v13 schematic to v14, which stores each stroke, fill, text,
// level, and axis color of an edge, shape, or readout as a color reference. Each such
// color becomes a fixed color, and an absent color stays absent. It drops the staleness
// color, and a staleness timeout of 5 seconds, the old default, becomes the new
// default. It gives each repeated key a new key; see uniqueKeys. It turns a switch
// upright; see uprightSwitches. A secondary edge becomes a pipe; see MigrateEdgeConfig.
// A group box lock and the text of a label move to their node; see MigrateNode. The
// sides of a label and a control state move to the places of the node; see placeItems.
// Text keeps the size and the weight that its level gave it.
func MigrateSchematic(ctx context.Context, old v13.Schematic) (Schematic, error) {
	s, err := autoMigrateSchematic(ctx, old)
	if err != nil {
		return Schematic{}, err
	}
	uniqueKeys(&s)
	uprightSwitches(&s, old)
	placeItems(&s, old)
	return s, nil
}

// uniqueKeys gives each node or edge of s that has the key of an earlier node or edge a
// new key, since v14 keys are unique among the nodes and edges of a schematic. Nodes
// come before edges, so a handle or a parent that names a repeated key keeps the first
// node with that key.
func uniqueKeys(s *Schematic) {
	held := make(set.Set[string], len(s.Nodes)+len(s.Edges))
	hold := func(key *string) {
		if held.Contains(*key) {
			*key = uuid.New().String()
		}
		held.Add(*key)
	}
	for i := range s.Nodes {
		hold(&s.Nodes[i].Key)
	}
	for i := range s.Edges {
		hold(&s.Edges[i].Key)
	}
}

// upright maps each orientation that the old switch node did not draw to the one it
// drew.
var upright = map[spatial.OuterLocation]spatial.OuterLocation{
	spatial.OuterLocationRight:  spatial.OuterLocationLeft,
	spatial.OuterLocationBottom: spatial.OuterLocationTop,
}

// uprightSwitches turns a switch that faced right to face left, and one that faced
// bottom to face top, as the old switch node drew it. The old node turned its handles
// with the stored orientation, so each edge end at a turned switch swaps handles 1 and
// 2 to stay where it was drawn.
func uprightSwitches(s *Schematic, old v13.Schematic) {
	turned := set.Set[string]{}
	for i, n := range old.Nodes {
		if _, ok := n.Config.Variant.(v13.SwitchNodeConfig); !ok {
			continue
		}
		cfg := as[SymbolNodeConfig](s.Nodes[i].Config.Variant)
		o, ok := upright[cfg.Orientation]
		if !ok {
			continue
		}
		cfg.Orientation = o
		s.Nodes[i].Config.Variant = cfg
		turned.Add(s.Nodes[i].Key)
	}
	for i := range s.Edges {
		swapSwitchHandle(&s.Edges[i].Source, turned)
		swapSwitchHandle(&s.Edges[i].Target, turned)
	}
}

func swapSwitchHandle(h *Handle, turned set.Set[string]) {
	if !turned.Contains(h.Node) {
		return
	}
	switch h.Param {
	case "1":
		h.Param = "2"
	case "2":
		h.Param = "1"
	}
}

// MigrateNode lifts a v13 node to v14. The lock of a group box moves from its config
// onto the node, and the text of a label becomes the name of its node.
func MigrateNode(ctx context.Context, old v13.Node) (Node, error) {
	n, err := autoMigrateNode(ctx, old)
	if err != nil {
		return Node{}, err
	}
	if box, ok := old.Config.Variant.(v13.GroupBoxNodeConfig); ok {
		n.Locked = box.Locked
	}
	n.Name = labelText(old.Config)
	return n, nil
}

// labelText returns the text that the label of cfg draws, or "" when its variant draws
// no label.
func labelText(cfg v13.NodeConfig) string {
	label, _ := labelOf(cfg)
	return label.Label
}

// labelOf returns the label of cfg, or false when its variant draws no label. A text
// box stored a label that it never drew.
func labelOf(cfg v13.NodeConfig) (v13.LabelConfig, bool) {
	if _, ok := cfg.Variant.(v13.TextBoxNodeConfig); ok {
		return v13.LabelConfig{}, false
	}
	v := reflect.ValueOf(cfg.Variant)
	if v.Kind() != reflect.Struct {
		return v13.LabelConfig{}, false
	}
	// A variant embeds LabeledConfig at a depth that depends on its kind.
	f := v.FieldByName("LabeledConfig")
	if !f.IsValid() {
		return v13.LabelConfig{}, false
	}
	labeled, ok := reflect.TypeAssert[v13.LabeledConfig](f)
	return labeled.Label, ok
}

// MigrateLabelConfig lifts a v13 label config to v14. It drops the text, which
// MigrateNode keeps as the name that the label draws, and the side, which
// MigrateSchematic keeps in the places of the node.
func MigrateLabelConfig(
	ctx context.Context,
	old v13.LabelConfig,
) (LabelConfig, error) {
	l, err := autoMigrateLabelConfig(ctx, old)
	if err != nil {
		return LabelConfig{}, err
	}
	l.TextStyle = text.FromPageLevel(old.Level)
	return l, nil
}

// MigrateLabeledConfig lifts a v13 labeled config to v14, with no placed items.
func MigrateLabeledConfig(
	ctx context.Context,
	old v13.LabeledConfig,
) (LabeledConfig, error) {
	l, err := autoMigrateLabeledConfig(ctx, old)
	if err != nil {
		return LabeledConfig{}, err
	}
	l.Places = Places{Items: []PlacedItem{}, Sides: []SideLayout{}}
	return l, nil
}

// MigrateEdge lifts a v13 edge to v14.
func MigrateEdge(ctx context.Context, old v13.Edge) (Edge, error) {
	return autoMigrateEdge(ctx, old)
}

// MigrateEdgeConfig lifts a v13 edge config to v14. A secondary edge becomes a pipe one
// stroke width thinner, down to a width of 1.
func MigrateEdgeConfig(ctx context.Context, old v13.EdgeConfig) (EdgeConfig, error) {
	secondary, ok := old.Variant.(v13.SecondaryEdgeConfig)
	if !ok {
		return autoMigrateEdgeConfig(ctx, old)
	}
	cfg, err := MigrateSegmentedEdgeConfig(ctx, secondary.SegmentedEdgeConfig)
	if err != nil {
		return EdgeConfig{}, err
	}
	if cfg.StrokeWidth > 1 {
		cfg.StrokeWidth--
	}
	return EdgeConfig{Variant: PipeEdgeConfig{SegmentedEdgeConfig: cfg}}, nil
}

// MigrateSegmentedEdgeConfig lifts a v13 segmented edge config to v14. The edge gains
// an empty label in the default text style. See MigrateSchematic for colors.
func MigrateSegmentedEdgeConfig(
	ctx context.Context,
	old v13.SegmentedEdgeConfig,
) (SegmentedEdgeConfig, error) {
	cfg, err := autoMigrateSegmentedEdgeConfig(ctx, old)
	if err != nil {
		return SegmentedEdgeConfig{}, err
	}
	cfg.StrokeColor = fixed(old.StrokeColor)
	cfg.Label.SetDefaults()
	cfg.StalenessConfig.SetDefaults()
	return cfg, nil
}

// MigrateScaleIndicatorConfig lifts a v13 scale indicator config to v14. See
// MigrateSchematic for colors.
func MigrateScaleIndicatorConfig(
	ctx context.Context,
	old v13.ScaleIndicatorConfig,
) (ScaleIndicatorConfig, error) {
	cfg, err := autoMigrateScaleIndicatorConfig(ctx, old)
	if err != nil {
		return ScaleIndicatorConfig{}, err
	}
	cfg.LevelColor = fixed(old.LevelColor)
	cfg.AxisColor = fixed(old.AxisColor)
	cfg.TextColor = fixed(old.TextColor)
	cfg.TextStyle = text.FromCanvasLevel(old.Level)
	cfg.Bounds = spatial.Endpoints(old.Bounds)
	return cfg, nil
}

// migrateScaleIndicatorConfigStalenessConfig drops the staleness color, which v14 does
// not store, and raises a timeout that is the old default.
func migrateScaleIndicatorConfigStalenessConfig(
	_ context.Context,
	old v13.StalenessConfig,
) vis.StalenessConfig {
	return vis.StalenessConfig{
		StalenessTimeout: vis.MigrateStalenessTimeout(old.StalenessTimeout),
	}
}

// MigrateNodeConfig lifts a v13 node config to v14. An equipment node becomes a symbol
// node; see SymbolNode. A value, a string display, and a state indicator become a
// readout; see readoutNode. A control and a gauge take the settings they share with the
// cells of a table; see telemNode. See MigrateSchematic for colors.
func MigrateNodeConfig(ctx context.Context, old v13.NodeConfig) (NodeConfig, error) {
	n, ok, err := SymbolNode(ctx, old)
	if err != nil {
		return NodeConfig{}, err
	}
	if ok {
		return NodeConfig{Variant: n}, nil
	}
	r, ok, err := readoutNode(ctx, old)
	if err != nil {
		return NodeConfig{}, err
	}
	if ok {
		return NodeConfig{Variant: r}, nil
	}
	t, ok, err := telemNode(ctx, old)
	if err != nil {
		return NodeConfig{}, err
	}
	if ok {
		return NodeConfig{Variant: t}, nil
	}
	cfg, err := autoMigrateNodeConfig(ctx, old)
	if err != nil {
		return NodeConfig{}, err
	}
	cfg.Variant = migrateLook(old.Variant, cfg.Variant)
	return cfg, nil
}

// migrateLook sets the colors and the text style of migrated to those of old. A group
// box keeps the outline that it drew.
func migrateLook(
	old v13.NodeConfigVariant,
	migrated NodeConfigVariant,
) NodeConfigVariant {
	switch o := old.(type) {
	case v13.BoxNodeConfig:
		n := as[BoxNodeConfig](migrated)
		n.StrokeColor, n.FillColor = fixed(o.StrokeColor), fixed(o.FillColor)
		return n
	case v13.CircleNodeConfig:
		n := as[CircleNodeConfig](migrated)
		n.StrokeColor, n.FillColor = fixed(o.StrokeColor), fixed(o.FillColor)
		return n
	case v13.CylinderNodeConfig:
		n := as[CylinderNodeConfig](migrated)
		n.StrokeColor, n.FillColor = fixed(o.StrokeColor), fixed(o.FillColor)
		return n
	case v13.GroupBoxNodeConfig:
		n := as[GroupBoxNodeConfig](migrated)
		n.SetDefaults()
		n.Label.Hidden = true
		n.Padding = &Padding{Top: 40, Right: 20, Bottom: 20, Left: 20}
		return n
	case v13.LineNodeConfig:
		n := as[LineNodeConfig](migrated)
		n.StrokeColor = fixed(o.StrokeColor)
		return n
	case v13.PolygonNodeConfig:
		n := as[PolygonNodeConfig](migrated)
		n.StrokeColor, n.FillColor = fixed(o.StrokeColor), fixed(o.FillColor)
		return n
	case v13.TextBoxNodeConfig:
		n := as[TextBoxNodeConfig](migrated)
		n.TextColor = fixed(o.TextColor)
		n.TextStyle = text.FromPageLevel(o.Level)
		return n
	case v13.OffPageReferenceNodeConfig:
		n := as[OffPageReferenceNodeConfig](migrated)
		n.FillColor = fixed(o.FillColor)
		return n
	case v13.TankNodeConfig:
		return migrateTankLook(o, as[TankNodeConfig](migrated))
	}
	return migrated
}

func migrateTankLook(old v13.TankNodeConfig, migrated TankNodeConfig) TankNodeConfig {
	migrated.StrokeColor = fixed(old.StrokeColor)
	migrated.FillColor = fixed(old.FillColor)
	migrated.LevelColor = fixed(old.LevelColor)
	migrated.AxisColor = fixed(old.AxisColor)
	migrated.TextColor = fixed(old.TextColor)
	migrated.TextStyle = text.FromCanvasLevel(old.Level)
	migrated.Bounds = spatial.Endpoints(old.Bounds)
	migrated.StalenessTimeout = vis.MigrateStalenessTimeout(old.StalenessTimeout)
	return migrated
}

// as returns a migrated variant as a T. It panics when v is not a T, since a generated
// migration keeps each variant's kind.
func as[T any](v any) T {
	t, ok := v.(T)
	if !ok {
		panic(fmt.Sprintf("migrated variant is a %T, not a %T", v, t))
	}
	return t
}

func fixed(c *xcolor.Color) *servicecolor.Ref {
	if c == nil {
		return nil
	}
	return &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: *c}}
}

// NameMigration corrects the name of each stored schematic that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Schematic",
	func(s *Schematic) string { return s.Name },
	func(s *Schematic, name string) { s.Name = name },
)
