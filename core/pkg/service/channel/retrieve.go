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
	"sync/atomic"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Retrieve is a builder for querying channels.
type Retrieve struct {
	gorp    gorp.Retrieve[Key, *Channel]
	indexes indexes
	// folders is shared by each copy of the Retrieve, so a filter that Where added
	// reads the folders that AllowFolders allows when the query runs.
	folders *folderAccess
	// builtin holds the filters of MatchBuiltin.
	builtin *builtinFilters
	filters *queryFilters
	// groups walks the groups under the groups of MatchWithin.
	groups *group.Service
	// host is the node that leases each channel that is not free.
	host node.Key
}

type queryFilters struct {
	calculated calculatedFilters
	used       usedFilters
}

// folderAccess holds the folders that a path can pass.
type folderAccess struct {
	// allowed reports whether a path can pass the folder with an ID, or is nil when a
	// path can pass any folder.
	allowed func(resource.ID) bool
}

// AllowFolders makes a path that MatchPaths matches pass only folders that allowed
// accepts, and MatchWithin walk only those folders, whether it comes before or after
// Where.
func (r Retrieve) AllowFolders(allowed func(resource.ID) bool) Retrieve {
	r.folders.allowed = allowed
	return r
}

// builtinFilters holds the filters of MatchBuiltin for one Service. The Service builds
// them once, so that a request allocates none.
type builtinFilters struct{ in, out gorp.Filter[Key, *Channel] }

func newBuiltinFilters(builtins *atomic.Pointer[builtinSet]) builtinFilters {
	return builtinFilters{
		in: gorp.Match(func(_ gorp.Context, ch *Channel) (bool, error) {
			return builtins.Load().contains(ch.Key()), nil
		}),
		out: gorp.Match(func(_ gorp.Context, ch *Channel) (bool, error) {
			return !builtins.Load().contains(ch.Key()), nil
		}),
	}
}

func matchBuiltin(r Retrieve) gorp.Filter[Key, *Channel] { return r.builtin.in }

func matchNotBuiltin(r Retrieve) gorp.Filter[Key, *Channel] { return r.builtin.out }

// MatchBuiltin returns a filter for the built-in channels when builtin is true, or for
// every other channel when it is false.
func MatchBuiltin(builtin bool) Filter {
	if builtin {
		return matchBuiltin
	}
	return matchNotBuiltin
}

// MatchLeaseholders returns a filter for the channels that a node of nodes leases, as
// Service.Leaseholder gives it.
func MatchLeaseholders(nodes ...node.Key) Filter {
	free := slices.Contains(nodes, node.KeyFree)
	return Match(func(_ gorp.Context, r Retrieve, ch *Channel) (bool, error) {
		if ch.Free() {
			return free, nil
		}
		return slices.Contains(nodes, r.host), nil
	})
}

// MatchVirtual returns a filter for channels that are virtual if virtual is true, or
// are not virtual if virtual is false.
func MatchVirtual(virtual bool) Filter {
	return Match(func(_ gorp.Context, _ Retrieve, ch *Channel) (bool, error) {
		return ch.Virtual == virtual, nil
	})
}
