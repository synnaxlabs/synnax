// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel

import (
	"context"
	"encoding/json/v2"

	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	v3 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v3"
	v5 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v5"
	v6 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v6"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	colorv1 "github.com/synnaxlabs/x/color/versions/v1"
	colorv2 "github.com/synnaxlabs/x/color/versions/v2"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// bundleBody is the envelope body for a panel bundle member. C is the color type of
// the member's version.
type bundleBody[C any] struct {
	// Root is the panel tree. Each resource tab holds the path of its member from the
	// bundle root.
	Root  any     `json:"root"`
	Icon  *string `json:"icon,omitzero"`
	Color *C      `json:"color,omitzero"`
}

// DecodeBundle deserializes the panel of a project bundle. Where the bundle tree holds
// a member path, the returned tree holds the resource.ID refs maps that path to; a path
// refs does not hold is a validation error naming it. A version above versions.Latest
// is a path-scoped validation error. Arc explorer tabs are removed. The returned panel
// carries no key or project; the caller assigns both.
func DecodeBundle(
	ctx context.Context,
	env imex.Envelope,
	refs map[string]resource.ID,
) (Panel, error) {
	if env.Version > versions.Latest {
		return Panel{}, imex.NewErrUnsupportedVersion(
			string(resource.TypePanel), env.Version, versions.Latest,
		)
	}
	body, err := decodeBundleBody(ctx, env)
	if err != nil {
		return Panel{}, err
	}
	resolved, err := resolveBundleNode(body.Root, refs)
	if err != nil {
		return Panel{}, err
	}
	data, err := json.Marshal(resolved)
	if err != nil {
		return Panel{}, err
	}
	var root Node
	if err := json.Unmarshal(data, &root); err != nil {
		return Panel{}, errors.Wrap(validate.ErrValidation, err.Error())
	}
	v3.StripArcExplorerTabs(&root)
	return Panel{Name: env.Name, Root: root, Icon: body.Icon, Color: body.Color}, nil
}

// decodeBundleBody decodes the body of env. A member from before panel v6 holds a plain
// color, which it migrates to a fixed color.
func decodeBundleBody(
	ctx context.Context,
	env imex.Envelope,
) (bundleBody[color.Ref], error) {
	if env.Version >= v6.Version {
		return env.Decode[bundleBody[color.Ref]]()
	}
	old, err := decodeV5BundleBody(ctx, env)
	if err != nil {
		return bundleBody[color.Ref]{}, err
	}
	body := bundleBody[color.Ref]{Root: old.Root, Icon: old.Icon}
	if old.Color != nil {
		body.Color = &color.Ref{Variant: color.FixedRef{Value: *old.Color}}
	}
	return body, nil
}

// decodeV5BundleBody decodes the body of a member from before panel v6. A member from
// before panel v5 holds a color with a 0-1 alpha, which it migrates to a byte alpha.
func decodeV5BundleBody(
	ctx context.Context,
	env imex.Envelope,
) (bundleBody[colorv2.Color], error) {
	if env.Version >= v5.Version {
		return env.Decode[bundleBody[colorv2.Color]]()
	}
	old, err := env.Decode[bundleBody[colorv1.Color]]()
	if err != nil {
		return bundleBody[colorv2.Color]{}, err
	}
	body := bundleBody[colorv2.Color]{Root: old.Root, Icon: old.Icon}
	if old.Color == nil {
		return body, nil
	}
	c, err := colorv2.MigrateColor(ctx, *old.Color)
	if err != nil {
		return bundleBody[colorv2.Color]{}, err
	}
	body.Color = &c
	return body, nil
}

// resolveBundleNode rewrites each resource tab's bundle path to the resource.ID refs
// maps it to, returning the tree in the in-cluster wire form. A node the tree grammar
// cannot hold is left for Node's decoder to reject.
func resolveBundleNode(node any, refs map[string]resource.ID) (any, error) {
	m, ok := node.(map[string]any)
	if !ok {
		return node, nil
	}
	switch m["variant"] {
	case string(LeafNodeType):
		tabs, ok := m["tabs"].([]any)
		if !ok {
			break
		}
		for _, rawTab := range tabs {
			tab, ok := rawTab.(map[string]any)
			if !ok || tab["variant"] != string(ResourceTabType) {
				continue
			}
			path, ok := tab["resource"].(string)
			if !ok {
				return nil, errors.Wrap(
					validate.ErrValidation,
					"resource tab holds no member path",
				)
			}
			id, ok := refs[path]
			if !ok {
				return nil, errors.Wrapf(
					validate.ErrValidation,
					"references %q, which is not a member of the bundle", path,
				)
			}
			tab["resource"] = id
		}
	case string(SplitNodeType):
		for _, side := range []string{"first", "last"} {
			resolved, err := resolveBundleNode(m[side], refs)
			if err != nil {
				return nil, err
			}
			m[side] = resolved
		}
	}
	return m, nil
}
