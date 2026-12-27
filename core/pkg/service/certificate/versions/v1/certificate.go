// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a certificate, which is the current format.
// Its migration upgrades version 0 certificates and moves each file certificate to a
// rack.
package v1

import secret "github.com/synnaxlabs/synnax/pkg/service/secret/versions/v1"

// Details returns the details of the certificate's leaf, and false when they are
// unknown: a file certificate saved without details, or a certificate with no variant.
func (c Certificate) Details() (Details, bool) {
	switch variant := c.Variant.(type) {
	case StoredCertificate:
		return variant.Details, true
	case FileCertificate:
		if variant.Details != nil {
			return *variant.Details, true
		}
	}
	return Details{}, false
}

// ExportBody implements imex.BodyExporter. The fields of a union are in its variant, so
// the body is the variant with its source.
func (c Certificate) ExportBody() any {
	type source struct {
		Source secret.Source `json:"source"`
	}
	switch v := c.Variant.(type) {
	case StoredCertificate:
		return struct {
			source
			StoredCertificate
		}{Source: c.Source(), StoredCertificate: v}
	case FileCertificate:
		return struct {
			source
			FileCertificate
		}{Source: c.Source(), FileCertificate: v}
	}
	return nil
}
