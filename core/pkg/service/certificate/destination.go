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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// Destination declares which changes to a certificate send the secrets of the records
// that use it to another place or in another way. A record sends its secrets to any
// server that a certificate it trusts vouches for.
func (s *Service) Destination() secret.Destination {
	return secret.NewDestination(
		resource.TypeCertificate,
		s.table,
		resource.ParseUUIDKey,
		func(c *Certificate) {
			base := Base{Key: c.Base().Key}
			switch v := c.Variant.(type) {
			case StoredCertificate:
				// The Core reads the details from the PEM.
				v.Base, v.Details = base, Details{}
				c.Variant = v
			case FileCertificate:
				// The rack reports the details of the file.
				v.Base, v.Details = base, nil
				c.Variant = v
			}
		},
	).OfUsers()
}
