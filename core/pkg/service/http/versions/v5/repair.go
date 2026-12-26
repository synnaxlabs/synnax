// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	http "github.com/synnaxlabs/x/http/versions/v0"
	"github.com/synnaxlabs/x/telem"
)

// repairRequest drops the headers and query parameters with no name, which the Driver
// skipped. It moves a query written into path into params, decoded, so the Driver
// sends the same query in its own order and encoding. A query that repeats a name, has
// a name with no '=', or does not decode to UTF-8 stays in path, because params cannot
// hold it.
func repairRequest(path *string, headers *[]http.Header, params *[]http.QueryParam) {
	*headers = slices.DeleteFunc(
		*headers,
		func(h http.Header) bool { return h.Name == "" },
	)
	*params = slices.DeleteFunc(
		*params,
		func(q http.QueryParam) bool { return q.Parameter == "" },
	)
	base, query, found := strings.Cut(*path, "?")
	if !found {
		return
	}
	moved := slices.Clone(*params)
	for pair := range strings.SplitSeq(query, "&") {
		if pair == "" {
			continue
		}
		rawName, rawValue, assigned := strings.Cut(pair, "=")
		name, nameErr := url.QueryUnescape(rawName)
		value, valueErr := url.QueryUnescape(rawValue)
		taken := slices.ContainsFunc(
			moved,
			func(q http.QueryParam) bool { return q.Parameter == name },
		)
		if !assigned || nameErr != nil || valueErr != nil || name == "" || taken ||
			!utf8.ValidString(name) || !utf8.ValidString(value) {
			return
		}
		moved = append(moved, http.QueryParam{Parameter: name, Value: value})
	}
	*path, *params = base, moved
}

// maxReadRate is the highest polling rate that a read config may hold.
const maxReadRate telem.Rate = 10000

// RepairReadConfig lowers the rate of c to the maximum, which an older Core may have
// stored before that rule.
func RepairReadConfig(c *ReadConfig) { c.Rate = min(c.Rate, maxReadRate) }

// repairMigration returns a migration that applies repair to each stored config of
// type E.
func repairMigration[E gorp.Entry[uuid.UUID]](
	key string,
	repair func(E),
) gorp.Migration {
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var cfgs []E
			if err := gorp.NewRetrieve[uuid.UUID, E]().
				Entries(&cfgs).
				Exec(ctx, tx); err != nil || len(cfgs) == 0 {
				return err
			}
			for i := range cfgs {
				repair(cfgs[i])
			}
			return gorp.WrapWriter[uuid.UUID, E](tx).Set(ctx, cfgs...)
		},
	)
}

// ReadRepairMigration repairs the rate of each stored read config.
var ReadRepairMigration = repairMigration("v64_http_read_repair_rows", RepairReadConfig)
