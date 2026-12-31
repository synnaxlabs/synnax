// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import "github.com/synnaxlabs/synnax/pkg/service/resource"

// Resources returns the resource.Provider of text styles.
func (s *Service) Resources() *resource.TableProvider[Key, *Style] {
	return resource.NewTableProvider(resource.TableProviderConfig[Key, *Style]{
		Table:  s.table,
		Search: s.indexes.search,
		ID:     ResourceID,
		Key:    resource.ParseUUIDKey,
		Name:   func(s *Style) string { return s.Name },
	})
}

// ResourceID returns the resource ID of the text style with key.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeTextStyle, Key: k.String()}
}
