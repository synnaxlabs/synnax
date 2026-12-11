// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package patch

import (
	"fmt"
	"maps"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Map applies the action at c, which is not done, to the entry of a map that the path
// names by its key. A set adds or replaces the entry, and a remove deletes it, so an
// action on one entry leaves a concurrent action on another entry in place. A path
// cannot go into an entry, and a set needs a value. Map copies the map before it
// changes.
func Map[K ~string, V any](dst *map[K]V, c Cursor) error {
	key := K(c.Segment())
	if !c.Next().Done() {
		return intoValue(c.path[:c.depth+1])
	}
	switch c.kind {
	case kindSet:
		if c.value == nil {
			return errors.Wrapf(
				validate.ErrValidation,
				"%s: a map entry needs a value",
				format(c.path),
			)
		}
		if err := c.unguarded(); err != nil {
			return err
		}
		var v V
		if err := decode(&v, c); err != nil {
			return err
		}
		next := make(map[K]V, len(*dst)+1)
		maps.Copy(next, *dst)
		next[key] = v
		*dst = next
		return nil
	case kindRemove:
		if _, ok := (*dst)[key]; !ok {
			return nil
		}
		if err := c.unguarded(); err != nil {
			return err
		}
		next := maps.Clone(*dst)
		delete(next, key)
		*dst = next
		return nil
	case kindInsert, kindMove:
		return c.notList()
	default:
		panic(fmt.Sprintf("patch: invalid action kind %d", c.kind))
	}
}
