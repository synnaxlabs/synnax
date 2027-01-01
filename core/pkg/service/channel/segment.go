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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

// PathSeparator joins the segments of a path. A handle never holds it.
const PathSeparator = '.'

// reservedPath is the path that a write gives the time of its channels under.
const reservedPath = "time"

// checkPath returns a validation error when a channel cannot take the handle h in the
// folder g, or at the top level when g is nil. A stored channel keeps a path that it
// refuses.
func checkPath(g *group.Key, h Handle) error {
	if g != nil || handle.Fold(h) != reservedPath {
		return nil
	}
	return validate.Errorf(
		"'%s' is the time of the samples in a write, so no channel can have that path",
		reservedPath,
	)
}
