// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Resources returns the resource.Provider of certificates.
func (s *Service) Resources() resource.Provider {
	return provider{
		TableProvider: resource.NewTableProvider(
			resource.TableProviderConfig[Key, *Certificate]{
				Table:  s.table,
				Search: s.indexes.search,
				ID:     ResourceID,
				Key:    resource.ParseUUIDKey,
				Name:   func(c *Certificate) string { return c.Base().Name },
			},
		),
		table: s.table,
	}
}

type provider struct {
	*resource.TableProvider[Key, *Certificate]
	table *gorp.Table[Key, *Certificate]
}

// writeTag is the tag of a reference that the schema marks with @ref direction write.
const writeTag uint8 = 2

// Placed implements resource.Provider. A certificate that its users only write is
// internal: it is the one that a server showed first, which the Driver pins. The expiry
// status that a certificate owns does not use it.
func (p provider) Placed(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]resource.Placed, error) {
	placed, err := p.TableProvider.Placed(ctx, snap)
	if err != nil {
		return nil, err
	}
	keys, err := lo.MapErr(placed, func(r resource.Placed, _ int) (Key, error) {
		return resource.ParseUUIDKey(r.ID)
	})
	if err != nil {
		return nil, err
	}
	deps, err := p.table.DependentsEach(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	for i := range placed {
		uses := lo.Filter(deps[i], func(d gorp.Dependent, _ int) bool {
			return d.Kind == gorp.Use
		})
		placed[i].Internal = len(uses) > 0 &&
			lo.EveryBy(uses, func(d gorp.Dependent) bool { return d.Tag == writeTag })
	}
	return placed, nil
}

// Uses returns the ID of every record in snap that holds a use reference to the
// certificate with key.
func (s *Service) Uses(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) ([]resource.ID, error) {
	return resource.Uses(ctx, snap, s.table, key)
}

// HasPrivateKey reports whether the certificate with key names a private key, as seen
// by snap. It returns query.ErrNotFound when the certificate does not exist.
func (s *Service) HasPrivateKey(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (bool, error) {
	var c Certificate
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&c).
		Exec(ctx, snap); err != nil {
		return false, err
	}
	return hasPrivateKey(c), nil
}

func hasPrivateKey(c Certificate) bool {
	switch variant := c.Variant.(type) {
	case StoredCertificate:
		return variant.PrivateKey != nil
	case FileCertificate:
		return variant.PrivateKeyFile != nil
	}
	return false
}

// ResourceID returns the resource ID of the certificate with the given key.
func ResourceID(key Key) resource.ID {
	return resource.ID{Type: resource.TypeCertificate, Key: key.String()}
}

// ResourceIDs returns the resource IDs of the certificates with the given keys.
func ResourceIDs(keys []Key) []resource.ID {
	return lo.Map(keys, func(k Key, _ int) resource.ID { return ResourceID(k) })
}
