// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// maxListedRenames is the most renames that the status of the migration of duplicate
// names lists.
const maxListedRenames = 100

// namedService is a service that keeps the names of its records unique.
type namedService interface {
	NumberDuplicateNames(ctx context.Context, tx gorp.Tx) ([]group.Rename, error)
}

// newDuplicateNameMigration returns a migration that gives a free name, such as
// "Overview (1)", to each stored record of services whose name another record of its
// type holds at its place. It logs each rename, and one warning status lists them. It
// runs after every migration that makes a record.
func newDuplicateNameMigration(
	statuses *status.Service,
	services ...namedService,
) gorp.Migration {
	return migrate.New(
		"v63_number_duplicate_names",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var renames []group.Rename
			for _, s := range services {
				renamed, err := s.NumberDuplicateNames(ctx, tx)
				if err != nil {
					return err
				}
				renames = append(renames, renamed...)
			}
			if len(renames) == 0 {
				return nil
			}
			for _, r := range renames {
				ins.L.Info(
					"renamed a record whose name was taken",
					zap.Stringer("record", r.ID),
					zap.String("from", r.From),
					zap.String("to", r.To),
				)
			}
			s := duplicateNameStatus(renames)
			return statuses.NewWriter(tx).Set(ctx, &s)
		},
	)
}

// duplicateNameStatus returns the status that lists renames.
func duplicateNameStatus(renames []group.Rename) status.Status[any] {
	var b strings.Builder
	b.WriteString(
		"Each name is now unique in its folder, its project, or the Core. The upgrade " +
			"gave these records a new name:\n",
	)
	for i, r := range renames {
		if i == maxListedRenames {
			fmt.Fprintf(&b, "\nThe log of the Core lists %d more.", len(renames)-i)
			break
		}
		fmt.Fprintf(
			&b, "\n- %s `%s` is now `%s`", resource.Noun(r.ID.Type), r.From, r.To,
		)
	}
	return status.Status[any]{
		Variant:     status.VariantWarning,
		Message:     "Renamed records with taken names",
		Description: b.String(),
		Time:        telem.Now(),
	}
}
