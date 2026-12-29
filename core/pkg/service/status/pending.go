// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
)

const pendingMessage = "Waiting for the Driver"

// Pending returns the info status that owner holds until a Driver reports its state.
func Pending[D any](owner resource.ID, details D) Status[D] {
	return Status[D]{
		Owner:   &owner,
		Time:    telem.Now(),
		Variant: VariantInfo,
		Message: pendingMessage,
		Details: details,
	}
}

// NewPendingMigration returns a migration named name that turns each "Status unknown"
// warning held by a resource of type t into a Pending status. Only the migrations of
// the table that holds resources of type t may run it.
func (s *Service) NewPendingMigration(name string, t resource.Type) gorp.Migration {
	return migrate.New(
		name,
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var held []Status[any]
			if err := s.NewRetrieve[any]().
				Where(Match(func(
					_ gorp.Context,
					_ Retrieve[any],
					st *Status[any],
				) (bool, error) {
					return st.Owner != nil && st.Owner.Type == t &&
						st.Variant == VariantWarning &&
						st.Message == "Status unknown", nil
				})).
				Entries(&held).
				Exec(ctx, tx); err != nil {
				return err
			}
			w := s.NewMigrationWriter(tx)
			for _, st := range held {
				st.Variant = VariantInfo
				st.Message = pendingMessage
				if err := w.Set(ctx, &st); err != nil {
					return err
				}
			}
			return nil
		},
	)
}
