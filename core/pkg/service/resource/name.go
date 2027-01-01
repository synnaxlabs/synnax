// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resource

import (
	"context"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/errors"
)

// NewNameMigration returns a migration that corrects each stored name that breaks the
// rule of Name. It removes the whitespace at the ends of the name. When nothing is
// left, the name becomes kind and the first eight characters of the key, such as "Range
// 1a2b3c4d". name returns the name of a record, and setName sets it. Each of renamed
// then runs for each corrected record in the transaction of the migration. Two records
// can then share a name, so the migration that numbers duplicate names must run after
// it.
func NewNameMigration[K gorp.Key, E gorp.Entry[K]](
	kind string,
	name func(E) Name,
	setName func(E, Name),
	renamed ...func(context.Context, gorp.Tx, E) error,
) gorp.Migration {
	return migrate.New(
		"v63_trim_names",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			stored, closer, err := gorp.WrapReader[K, E](tx).OpenNexter(ctx)
			if err != nil {
				return err
			}
			var corrected []E
			for e := range stored {
				old := name(e)
				if next := CleanName(
					old,
					kind,
					gorp.FormatKey(e.GorpKey()),
				); next != old {
					setName(e, next)
					corrected = append(corrected, e)
				}
			}
			if err = closer.Close(); err != nil {
				return errors.Wrapf(err, "read the names of %s records", kind)
			}
			if err = gorp.WrapWriter[K, E](tx).Set(ctx, corrected...); err != nil {
				return err
			}
			for _, e := range corrected {
				for _, f := range renamed {
					if err = f(ctx, tx, e); err != nil {
						return err
					}
				}
			}
			return nil
		},
	)
}

// CleanName returns name in a form that the rule of Name accepts: with no whitespace at
// its ends, or, when nothing is left, kind and the first eight characters of key, such
// as "Range 1a2b3c4d".
func CleanName(name Name, kind, key string) Name {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	start := []rune(key)
	return strings.TrimSpace(kind + " " + string(start[:min(len(start), 8)]))
}
