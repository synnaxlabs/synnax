// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/certificate/versions/v0"
	rack "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// MigrateBase lifts the base of a v0 certificate to v1, with no uses.
func MigrateBase(ctx context.Context, old v0.Base) (Base, error) {
	return autoMigrateBase(ctx, old)
}

// NewMigration returns the migration that lifts stored certificates from v0 to v1.
// Each v0 file certificate moves to rk and keeps its certificate path as its path.
func NewMigration(rk rack.Key) gorp.Migration {
	return migrate.NewEntry(
		"v63_file_rack",
		func(ctx context.Context, old v0.Certificate) (Certificate, error) {
			c, err := autoMigrateCertificate(ctx, old)
			if err != nil {
				return Certificate{}, err
			}
			file, isFile := c.Variant.(FileCertificate)
			oldFile, wasFile := old.Variant.(v0.FileCertificate)
			if !isFile || !wasFile {
				return c, nil
			}
			file.Path = oldFile.CertificatePath
			file.Rack = rk
			c.Variant = file
			return c, nil
		},
	)
}

// NameMigration corrects the name of each stored certificate that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Certificate",
	func(c *Certificate) string { return c.Base().Name },
	func(c *Certificate, name string) {
		base := c.Base()
		base.Name = name
		c.SetBase(base)
	},
)
