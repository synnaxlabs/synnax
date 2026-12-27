// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

// transport returns the TLS settings of r, and false for a remote over SSH.
func transport(r Remote) (tls.TLS, bool) {
	switch auth := r.Auth.Variant.(type) {
	case GithubAppAuth:
		return auth.TLS, true
	case GitlabTokenAuth:
		return auth.TLS, true
	case TokenAuth:
		return auth.TLS, true
	default:
		return tls.TLS{}, false
	}
}

func certificateReference(
	certs *certificate.Service,
	own rack.Key,
) gorp.Reference[Key, *Remote] {
	return certificate.NewReference(certs, certificate.ReferenceConfig[Key, *Remote]{
		Name: "auth.certificates",
		Targets: func(r *Remote) []certificate.Key {
			t, ok := transport(*r)
			if !ok {
				return nil
			}
			return tls.Certificates(t)
		},
		Rack: func(*Remote) rack.Key { return own },
	})
}
