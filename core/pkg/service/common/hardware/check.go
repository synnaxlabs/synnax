// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// CheckRack checks the rack of an endpoint record. It returns an error wrapping
// validate.ErrValidation when no rack has key, or when that rack does not run
// integration.
func CheckRack(
	ctx context.Context,
	tx gorp.Tx,
	racks *rack.Service,
	key rack.Key,
	integration rack.Integration,
) error {
	var r rack.Rack
	err := racks.NewRetrieve().Where(rack.MatchKeys(key)).Entry(&r).Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: rack %d does not exist",
			key,
		)
	}
	if err != nil {
		return err
	}
	if !slices.Contains(r.Integrations, integration) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: %s does not run the %s integration",
			r.Name,
			integration,
		)
	}
	return nil
}

// CheckClientCertificate checks the client certificate in t, the TLS settings of the
// transport of an endpoint record. It returns an error wrapping validate.ErrValidation
// when the certificate does not exist or has no private key.
func CheckClientCertificate(
	ctx context.Context,
	tx gorp.Tx,
	certs *certificate.Service,
	t tls.TLS,
) error {
	err := tls.Validate(ctx, tx, certs, t)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"transport.client_certificate: certificate %s does not exist",
			*t.ClientCertificate,
		)
	}
	if !errors.Is(err, validate.ErrValidation) {
		return err
	}
	return validate.PathedError(err, "transport")
}
