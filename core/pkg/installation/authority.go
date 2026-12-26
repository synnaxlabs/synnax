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
		Starts:      telem.NewTimeStamp(c.NotBefore),
		Expires:     telem.NewTimeStamp(c.NotAfter),
	}
}

// Warning returns what is wrong at now with the dates of the authority, and what a
// person can do. It returns an empty string from the start of the authority until 60
// days before its end. Call it with the time at which the person reads it, because a
// person can correct the clock of the computer.
func (a Authority) Warning(now time.Time) string {
	const (
		noTLS   = "no client can connect with TLS, which other computers need."
		replace = " To replace it, see https://docs.synnaxlabs.com/reference/" +
			"enterprise/tls#replace-the-ca."
	)
	ends := a.Expires.Time().In(now.Location())
	switch {
	case now.Before(a.Starts.Time()):
		return "The date of this computer, " + now.Format(time.DateOnly) +
			", is before the CA certificate was made, so " + noTLS +
			" This computer still records data. Check its date and time."
	case !now.Before(ends):
		return "The CA certificate ended on " + ends.Format(time.DateOnly) +
			", so " + noTLS + " This computer still records data." + replace
	case !now.Before(ends.Add(-expiryWarning)):
		return "The CA certificate ends on " + ends.Format(time.DateOnly) +
			". After that, " + noTLS + replace
	default:
		return ""
	}
}
