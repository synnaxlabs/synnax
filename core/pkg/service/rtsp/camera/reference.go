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

// secretsOf returns the password of c, if it has one.
func secretsOf(c *Camera) []secret.Key {
	auth, ok := c.Auth.Variant.(UsernameAuth)
	if !ok || auth.Password == nil {
		return nil
	}
	return []secret.Key{*auth.Password}
}

// certificatesOf returns the certificates of the TLS settings of c, if it uses TLS.
func certificatesOf(c *Camera) []certificate.Key {
	t, ok := c.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	return tls.Certificates(t.TLS)
}

func passwordReference(secrets *secret.Service) gorp.Reference[Key, *Camera] {
	return secret.NewReference(secrets, secret.ReferenceConfig[Key, *Camera]{
		Name:    "auth.password",
		Targets: secretsOf,
		Rack:    cameraRack,
	})
}

func certificateReference(certs *certificate.Service) gorp.Reference[Key, *Camera] {
	return certificate.NewReference(certs, certificate.ReferenceConfig[Key, *Camera]{
		Name:    "transport.certificates",
		Targets: certificatesOf,
		Rack:    cameraRack,
	})
}
