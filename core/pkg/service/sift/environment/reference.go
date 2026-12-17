// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

func environmentRack(e *Environment) rack.Key { return e.Rack }

func apiKeyReference(secrets *secret.Service) gorp.Reference[Key, *Environment] {
	return secret.NewReference(secrets, secret.ReferenceConfig[Key, *Environment]{
		Name: "api_key",
		Targets: func(e *Environment) []secret.Key {
			if e.APIKey == nil {
				return nil
			}
			return []secret.Key{*e.APIKey}
		},
		Rack: environmentRack,
	})
}

func certificateReference(
	certs *certificate.Service,
) gorp.Reference[Key, *Environment] {
	return certificate.NewReference(
		certs,
		certificate.ReferenceConfig[Key, *Environment]{
			Name: "transport.certificates",
			Targets: func(e *Environment) []certificate.Key {
				t, ok := e.Transport.Variant.(TLSTransport)
				if !ok {
					return nil
				}
				return tls.Certificates(t.TLS)
			},
			Rack: environmentRack,
		},
	)
}
