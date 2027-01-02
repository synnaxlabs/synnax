// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// Destination declares which changes to a link send its API key to another place or in
// another way.
func (s *Service) Destination() secret.Destination {
	return secret.NewDestination(
		resource.TypeCoreLink,
		s.table,
		keyFromResourceID,
		func(l *Link) {
			l.Handle, l.Name, l.Backups, l.Status = "", "", nil, nil
			// The user of a link that this Core opens only limits the calls of the
			// other Core. In an answer, the user is who gets the API key.
			if d, ok := l.Route.Variant.(DialRoute); ok {
				d.User = nil
				l.Route.Variant = d
			}
		},
	)
}
