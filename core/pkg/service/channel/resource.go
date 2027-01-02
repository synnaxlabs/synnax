// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Resources returns the resource.Provider of channels. Searches and lists leave out
// built-in channels. The name of a channel with no name is its handle.
func (s *Service) Resources() *resource.TableProvider[Key, *Channel] {
	return s.provider(s.indexes.search)
}

// provider returns the Provider of channels that searches index.
func (s *Service) provider(
	index *gorp.SearchIndex[Key, *Channel],
) *resource.TableProvider[Key, *Channel] {
	return resource.NewTableProvider(resource.TableProviderConfig[Key, *Channel]{
		Table:      s.table,
		Search:     index,
		ID:         ResourceID,
		Key:        func(id resource.ID) (Key, error) { return ParseKey(id.Key) },
		Name:       func(c *Channel) string { return DisplayName(*c) },
		PlacedName: func(c *Channel) string { return c.Handle },
		HiddenKey:  s.IsBuiltin,
		Internal:   func(c *Channel) bool { return s.IsInternal(*c) },
	})
}

// DisplayName returns the text that names c to a person: its name, or its handle when
// it has no name.
func DisplayName(c Channel) string {
	if c.Name == "" {
		return c.Handle
	}
	return c.Name
}

// IsInternal reports whether the Core keeps ch, though people can see it
// (ServiceConfig.Internal).
func (s *Service) IsInternal(ch Channel) bool {
	return s.cfg.Internal != nil && s.cfg.Internal(ch)
}

// ResourceID returns the resource ID of the channel with key k.
func ResourceID(k Key) resource.ID {
	return resource.ID{Type: resource.TypeChannel, Key: k.String()}
}

// ResourceIDsFromKeys returns the resource.ID for each key.
func ResourceIDsFromKeys(keys Keys) []resource.ID {
	return lo.Map(keys, func(k Key, _ int) resource.ID { return ResourceID(k) })
}

// KeysFromResourceIDs returns a slice of Keys from a slice of resource.IDs.
func KeysFromResourceIDs(ids []resource.ID) (Keys, error) {
	return lo.MapErr(ids, func(id resource.ID, _ int) (Key, error) {
		return ParseKey(id.Key)
	})
}

// ResourceIDsFromChannels returns the resource.ID for each channel.
func ResourceIDsFromChannels(chs []Channel) []resource.ID {
	return lo.Map(chs, func(item Channel, _ int) resource.ID {
		return ResourceID(item.Key())
	})
}
