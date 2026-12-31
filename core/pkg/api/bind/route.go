// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind

import (
	"cmp"
	"slices"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/set"
)

// Route is a unary route that a client can safely send again after a transport error.
type Route struct {
	// Path is the path of the route below the API base, such as /label/create.
	Path string `json:"path" msgpack:"path"`
	// Keyed is true when only a call that carries an idempotency key is safe to send
	// again.
	Keyed bool `json:"keyed" msgpack:"keyed"`
}

// LargeRoute is a unary route that takes larger requests than the others.
type LargeRoute struct {
	// Path is the path of the route below the API base, such as /table/dispatch.
	Path string `json:"path" msgpack:"path"`
	// SizeLimit is the size in bytes of the largest request that the route takes.
	SizeLimit int64 `json:"size_limit" msgpack:"size_limit"`
}

// LargeRoutes returns the route of each server that takes larger requests than the
// others.
func LargeRoutes(servers ...freighter.Transport) []LargeRoute {
	var routes []LargeRoute
	for _, s := range servers {
		if l, ok := s.(interface{ LargeRoute() LargeRoute }); ok {
			routes = append(routes, l.LargeRoute())
		}
	}
	return routes
}

// routed is a server that knows the path of its route.
type routed interface {
	// Route returns the path of the route below the API base.
	Route() string
}

// Replayable returns the route of each server that Retrieve, RetrieveHandler, or Create
// bound, sorted by path and with no repeats. A route that Create bound is keyed. A
// server that does not know its path, such as a gRPC server, has no route.
func (s *Service) Replayable() []Route {
	s.mu.Lock()
	defer s.mu.Unlock()
	routes := make([]Route, 0, len(s.reads)+len(s.accepting))
	add := func(servers set.Set[freighter.Transport], keyed bool) {
		for t := range servers {
			if r, ok := t.(routed); ok {
				routes = append(routes, Route{Path: r.Route(), Keyed: keyed})
			}
		}
	}
	add(s.reads, false)
	add(s.accepting, true)
	slices.SortFunc(routes, func(a, b Route) int { return cmp.Compare(a.Path, b.Path) })
	return slices.Compact(routes)
}
