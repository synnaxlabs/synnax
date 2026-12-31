// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scheduler

import (
	"context"
	"slices"

	"github.com/synnaxlabs/arc/ir"
)

// ScopeHandler receives the paths of each active top-level scope of a program, in
// program order. A path is the label of the top-level scope, then the label of each
// active scope below it. A sequence adds its active step. A stage adds a path for each
// active scope in it. A scope with no label adds nothing.
type ScopeHandler func(ctx context.Context, paths [][]string)

// reporter passes the active paths of a program to a handler when they change.
type reporter struct {
	// handler is nil when nothing listens or the program has no top-level scope.
	handler ScopeHandler
	// changed is set when a scope starts, changes step, or stops, and cleared once the
	// paths are compared.
	changed bool
	// paths are the paths that the handler last received.
	paths [][]string
	// reported is true once the handler has received paths.
	reported bool
}

// SetScopeHandler configures the handler that receives the active paths at the end of
// the first cycle after it is set, and at the end of each cycle that changes them. A
// cycle that changes no path does not call the handler, and a program with no
// top-level scope never calls it.
func (s *Scheduler) SetScopeHandler(handler ScopeHandler) {
	s.scopes = reporter{changed: true}
	if slices.ContainsFunc(
		s.root.members,
		func(m member) bool { return m.scope != nil },
	) {
		s.scopes.handler = handler
	}
}

// report passes the active paths of root to the handler when a scope changed this cycle
// and the paths differ from the last ones it received.
func (r *reporter) report(ctx context.Context, root *scope) {
	if !r.changed || r.handler == nil {
		return
	}
	r.changed = false
	paths := activePaths(root)
	if r.reported && slices.EqualFunc(r.paths, paths, slices.Equal) {
		return
	}
	r.paths, r.reported = paths, true
	r.handler(ctx, paths)
}

func activePaths(root *scope) [][]string {
	var paths [][]string
	for i := range root.members {
		if top := root.members[i].scope; top != nil && top.active {
			paths = append(paths, pathsBelow(top, nil)...)
		}
	}
	return paths
}

// pathsBelow returns each path of labels through sc that is longer than prefix.
func pathsBelow(sc *scope, prefix []string) [][]string {
	own := prefix
	if sc.ir.Label != "" {
		own = append(slices.Clip(prefix), sc.ir.Label)
	}
	var deeper [][]string
	if sc.ir.Mode != ir.ScopeModeSequential {
		for i := range sc.members {
			if child := sc.members[i].scope; child != nil && child.active {
				deeper = append(deeper, pathsBelow(child, own)...)
			}
		}
	} else if sc.activeStep >= 0 {
		if child := sc.members[sc.activeStep].scope; child != nil {
			deeper = pathsBelow(child, own)
		}
	}
	if len(deeper) > 0 || len(own) == len(prefix) {
		return deeper
	}
	return [][]string{own}
}
