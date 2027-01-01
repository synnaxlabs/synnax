// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster

import (
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// Destination declares which changes to a cluster send its secrets to another place or
// in another way.
func (s *Service) Destination() secret.Destination {
	return secret.NewDestination(
		resource.TypeKafkaCluster,
		s.table,
		keyFromResourceID,
		func(c *Cluster) {
			c.Handle, c.Name, c.Status, c.Group, c.Project = "", "", nil, nil, nil
		},
	)
}
