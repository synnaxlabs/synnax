// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Nearest returns the value of byItem that is nearest to ch, a channel at path: its
// own, then that of its folder, of each folder above, of its project, and of the zero
// ID, which stands for the whole Core. It returns false when byItem holds none of them.
func Nearest[V any](byItem map[resource.ID]V, ch Channel, path Path) (V, bool) {
	if v, ok := byItem[ch.ResourceID()]; ok {
		return v, true
	}
	for _, g := range slices.Backward(path.Folders) {
		if v, ok := byItem[group.ResourceID(g.Key)]; ok {
			return v, true
		}
	}
	if v, ok := byItem[project.ResourceID(path.Project)]; ok {
		return v, true
	}
	v, ok := byItem[resource.ID{}]
	return v, ok
}
