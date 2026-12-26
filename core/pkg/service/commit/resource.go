// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit

import "github.com/synnaxlabs/synnax/pkg/service/resource"

// Resources returns the resource.Provider of commits. Its hash is the name of a commit,
// and no search or list shows one.
func (s *Service) Resources() *resource.TableProvider[Key, *Commit] {
	return resource.NewTableProvider(resource.TableProviderConfig[Key, *Commit]{
		Table:     s.table,
		Search:    s.indexes.search,
		ID:        ResourceID,
		Key:       resource.ParseUUIDKey,
		Name:      func(c *Commit) string { return c.Hash },
		HiddenKey: func(Key) bool { return true },
	})
}

// ResourceID returns the resource ID of the commit with the given key.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeCommit, Key: k.String()}
}
