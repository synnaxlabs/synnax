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
	"context"
	"slices"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// validateFields validates c and refuses two reads that share a key or a path.
func validateFields(c Camera) error {
	if err := c.Validate(); err != nil {
		return err
	}
	v := validate.New()
	keys := make(set.Set[string], len(c.Reads))
	paths := make(set.Set[string], len(c.Reads))
	for i, r := range c.Reads {
		field := "reads." + strconv.Itoa(i)
		v.Ternaryf(field, keys.Contains(r.Key), "duplicates the key %s", r.Key)
		v.Ternaryf(
			field,
			paths.Contains(r.Path),
			"duplicates the read of %s",
			r.Path,
		)
		keys.Add(r.Key)
		paths.Add(r.Path)
	}
	return v.Error()
}

// checkRack refuses a missing rack and a rack that does not run the RTSP integration.
func (w Writer) checkRack(ctx context.Context, c Camera) error {
	var r rack.Rack
	err := w.racks.NewRetrieve().
		Where(rack.MatchKeys(c.Rack)).
		Entry(&r).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: rack %d does not exist",
			c.Rack,
		)
	}
	if err != nil {
		return err
	}
	if !slices.Contains(r.Integrations, rack.IntegrationRTSP) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: %s does not run the %s integration",
			r.Name,
			rack.IntegrationRTSP,
		)
	}
	return nil
}

// checkClientCertificate refuses a client certificate that is missing or holds no
// private key.
func (w Writer) checkClientCertificate(ctx context.Context, c Camera) error {
	t, ok := c.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	err := tls.Validate(ctx, w.tx, w.certs, t.TLS)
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
