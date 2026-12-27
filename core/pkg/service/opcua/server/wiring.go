// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
)

// ReadPlace names the value that a read of field at node gives, as Service.Places does.
// It returns false when node is not valid, or names its namespace by an index, which a
// server can change.
func ReadPlace(node, field string) (string, bool) {
	node, err := normalizeNode(node)
	if err != nil {
		return "", false
	}
	if field != "" {
		node = field + " of " + node
	}
	return "read of " + node, true
}

// WritePlace names the value at node that a write sets, as Service.Places does. It
// returns false for the nodes that ReadPlace returns false for.
func WritePlace(node string) (string, bool) {
	node, err := normalizeNode(node)
	return "write of " + node, err == nil
}

// Places implements wiring.Reader. It leaves out the unresolved bindings of the server.
func (s *Service) Places(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (wiring.Places, error) {
	var srv Server
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&srv).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	places := make(wiring.Places)
	for _, r := range srv.Reads {
		if place, ok := ReadPlace(r.Node, r.Field); ok {
			places.Add(place, r.Channel)
		}
	}
	for _, w := range srv.Writes {
		if place, ok := WritePlace(w.Node); ok {
			places.Add(place, w.Channel)
		}
	}
	return places, nil
}
