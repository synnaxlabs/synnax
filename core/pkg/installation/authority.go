// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"crypto/x509"
	"encoding/pem"
	"time"

	"github.com/synnaxlabs/synnax/pkg/security/cert"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/telem"
)

// expiryWarning is how long before the end of a certificate authority a person must
// hear about it. Each person who trusts the Core must trust the next authority too.
const expiryWarning = 60 * 24 * time.Hour

// NewAuthority returns the Authority of the certificate c.
func NewAuthority(c *x509.Certificate) Authority {
	return Authority{
		Certificate: string(pem.EncodeToMemory(xpem.FromCertBytes(c.Raw))),
		Fingerprint: cert.Fingerprint(c),
		Expires:     telem.NewTimeStamp(c.NotAfter),
	}
}

// EndsSoon reports whether the authority ends within 60 days after now, or ended.
func (a Authority) EndsSoon(now time.Time) bool {
	return !now.Before(a.Expires.Time().Add(-expiryWarning))
}
