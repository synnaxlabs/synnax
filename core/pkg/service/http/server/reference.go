// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

func authReference(secrets *secret.Service) gorp.Reference[Key, *Server] {
	return secret.NewReference(secrets, secret.ReferenceConfig[Key, *Server]{
		Name:    "auth",
		Targets: func(s *Server) []secret.Key { return auth.Secrets(s.Auth) },
		Rack:    func(s *Server) rack.Key { return s.Rack },
	})
}

func certificateReference(certs *certificate.Service) gorp.Reference[Key, *Server] {
	return certificate.NewReference(certs, certificate.ReferenceConfig[Key, *Server]{
		Name:    "transport.certificates",
		Targets: certificatesOf,
		Rack:    func(s *Server) rack.Key { return s.Rack },
	})
}

// certificatesOf returns the keys of the certificates that s connects with.
func certificatesOf(s *Server) []certificate.Key {
	t, ok := s.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	return tls.Certificates(t.TLS)
}
