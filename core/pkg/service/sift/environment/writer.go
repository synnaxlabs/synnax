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
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Integration is the name that a rack lists in its integrations when it runs Sift.
const Integration = "sift"

// Writer creates and deletes Sift environments in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx     gorp.Tx
	status status.Writer
	certs  *certificate.Service
	racks  *rack.Service
	table  *gorp.Table[Key, Environment]
}

// Create stores e and writes its unknown status. An environment with a nil key gets a
// new one. Create returns a validation error when an environment is stored under the
// key of e, when e fails Validate, or when e names a rack that does not run Sift, a
// client certificate with no private key, or a file certificate or secret of another
// rack.
func (w Writer) Create(ctx context.Context, e *Environment) error {
	if e.Key == uuid.Nil() {
		e.Key = uuid.New()
	}
	if err := e.Validate(); err != nil {
		return err
	}
	if err := w.checkRack(ctx, *e); err != nil {
		return err
	}
	if err := w.checkTLS(ctx, *e); err != nil {
		return err
	}
	if err := w.table.NewCreate().Exclusive().Entry(e).Exec(ctx, w.tx); err != nil {
		return err
	}
	st := Status{
		Owner:   new(e.ResourceID()),
		Name:    e.Name,
		Time:    telem.Now(),
		Variant: status.VariantWarning,
		Message: "Status unknown",
		Details: StatusDetails{Rack: e.Rack, Environment: e.Key},
	}
	return w.status.Set(ctx, &st)
}

// Delete removes the environments stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, Environment](keys...)).
		Exec(ctx, w.tx)
}

func (w Writer) checkRack(ctx context.Context, e Environment) error {
	var r rack.Rack
	err := w.racks.NewRetrieve().
		Where(rack.MatchKeys(e.Rack)).
		Entry(&r).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: rack %d does not exist",
			e.Rack,
		)
	}
	if err != nil {
		return err
	}
	if !slices.Contains(r.Integrations, Integration) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: %s does not run the %s integration",
			r.Name,
			Integration,
		)
	}
	return nil
}

func (w Writer) checkTLS(ctx context.Context, e Environment) error {
	t, ok := e.Transport.Variant.(TLSTransport)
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
	if errors.Is(err, validate.ErrValidation) {
		return validate.PathedError(err, "transport")
	}
	return err
}
