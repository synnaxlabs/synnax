// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

func cameraRack(c *Camera) rack.Key { return c.Rack }

func passwordReference(secrets *secret.Service) gorp.Reference[Key, *Camera] {
	return secret.NewReference(secrets, secret.ReferenceConfig[Key, *Camera]{
		Name: "auth.password",
		Targets: func(c *Camera) []secret.Key {
			auth, ok := c.Auth.Variant.(UsernameAuth)
			if !ok || auth.Password == nil {
				return nil
			}
			return []secret.Key{*auth.Password}
		},
		Rack: cameraRack,
	})
}

func certificateReference(certs *certificate.Service) gorp.Reference[Key, *Camera] {
	return certificate.NewReference(certs, certificate.ReferenceConfig[Key, *Camera]{
		Name: "transport.certificates",
		Targets: func(c *Camera) []certificate.Key {
			t, ok := c.Transport.Variant.(tls.TLSTransport)
			if !ok {
				return nil
			}
			return tls.Certificates(t.TLS)
		},
		Rack: cameraRack,
	})
}
