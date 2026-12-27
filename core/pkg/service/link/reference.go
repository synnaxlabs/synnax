// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

// noRack is the rack of each link. The Core connects itself, so it cannot use a secret
// or a certificate in a file of a rack.
func noRack(*Link) rack.Key { return 0 }

func secretReference(secrets *secret.Service) gorp.Reference[Key, *Link] {
	return secret.NewReference(secrets, secret.ReferenceConfig[Key, *Link]{
		Name:    "secret",
		Targets: func(l *Link) []secret.Key { return []secret.Key{l.Secret} },
		Rack:    noRack,
	})
}

func certificateReference(certs *certificate.Service) gorp.Reference[Key, *Link] {
	return certificate.NewReference(certs, certificate.ReferenceConfig[Key, *Link]{
		Name:    "route.transport.certificates",
		Targets: certificates,
		Rack:    noRack,
	})
}

func certificates(l *Link) []certificate.Key {
	d, ok := l.Route.Variant.(DialRoute)
	if !ok {
		return nil
	}
	t, ok := d.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	return tls.Certificates(t.TLS)
}
