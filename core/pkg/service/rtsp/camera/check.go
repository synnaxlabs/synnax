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
	"strconv"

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
