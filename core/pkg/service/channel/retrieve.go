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
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Retrieve is a builder for querying channels.
type Retrieve struct {
	gorp    gorp.Retrieve[Key, *Channel]
	indexes indexes
	// paths is shared by each copy of the Retrieve, so a filter that Where added reads
	// what Allow and InUnit set when the query runs.
	paths *pathAccess
	// builtin holds the filters of MatchBuiltin.
	builtin *builtinFilters
	filters *queryFilters
	// groups walks the groups under the groups of MatchWithin.
	groups *group.Service
	// devices finds the channels of MatchDevices. It is nil when the Service has none.
	devices DeviceChannelsFunc
	// host is the node that leases each channel that is not free.
	host node.Key
}

type queryFilters struct {
	calculated calculatedFilters
	used       usedFilters
}

// pathAccess holds where a path starts and the records that a filter can read.
type pathAccess struct {
	// allowed reports whether a filter can read the folder or the device with an ID, or
	// is nil when it can read any.
	allowed func(resource.ID) bool
	// unit is the project of InUnit, or nil when a path starts in every unit.
	unit *uuid.UUID
}

// Allow limits what the filters read to the records that allowed accepts: a path that
// MatchPaths matches passes only those folders, MatchWithin walks only those folders,
// and MatchDevices matches the channels of only those devices. It applies whether it
// comes before or after Where.
func (r Retrieve) Allow(allowed func(resource.ID) bool) Retrieve {
	r.paths.allowed = allowed
	return r
}

// InUnit makes MatchPaths read each path as a record of project reads it: from the top
// of project and of the Core-wide part, or of the Core-wide part alone when project is
// zero. Without InUnit, MatchPaths reads each path from the top of the Core-wide part
// and of every project, so one path can match a channel in each of several projects. It
// applies whether it comes before or after Where.
func (r Retrieve) InUnit(project uuid.UUID) Retrieve {
	r.paths.unit = &project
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
