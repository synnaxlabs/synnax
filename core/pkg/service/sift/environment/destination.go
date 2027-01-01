// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment

import (
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// Destination declares which changes to an environment send its secrets to another
// place or in another way.
func (s *Service) Destination() secret.Destination {
	return secret.NewDestination(
		resource.TypeSiftEnvironment,
		s.table,
		keyFromResourceID,
		func(e *Environment) {
			e.Name, e.Handle, e.Status = "", "", nil
			e.Group, e.Project = nil, nil
		},
	)
}
