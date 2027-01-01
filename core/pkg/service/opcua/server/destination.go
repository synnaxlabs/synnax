// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// Destination declares which changes to a server send its secrets to another place or
// in another way.
func (s *Service) Destination() secret.Destination {
	return secret.NewDestination(
		resource.TypeOPCUAServer,
		s.table,
		keyFromResourceID,
		func(srv *Server) {
			srv.Name, srv.Handle, srv.Status = "", "", nil
			srv.Group, srv.Project = nil, nil
			c := &srv.Connection
			c.ClientTimeout, c.SecureChannelLifetime = 0, 0
			c.SessionTimeout, c.ReadNodeTimeout = 0, 0
			// A confirmed pin trusts the same certificate as an unconfirmed one.
			channel, ok := securedChannel(*c)
			if !ok {
				return
			}
			if pin, ok := channel.ServerTrust.Variant.(PinnedTrust); ok {
				pin.Unconfirmed = false
				*srv = withTrust(*srv, channel, pin)
			}
		},
	)
}
