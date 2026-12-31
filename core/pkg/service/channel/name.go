// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import "github.com/samber/lo"

// NormalizeWhere returns w with each name that it matches in NFC, the form in which the
// Core stores names, so a lookup by another normal form finds the channel. A regular
// expression is left as is.
func NormalizeWhere(w Where) Where {
	if w.Handle != nil {
		name := *w.Handle
		name.Eq = normalizePtr(name.Eq)
		name.Contains = normalizePtr(name.Contains)
		name.StartsWith = normalizePtr(name.StartsWith)
		if name.In != nil {
			name.In = lo.Map(name.In, func(n string, _ int) string {
				return normalizeName(n)
			})
		}
		w.Handle = &name
	}
	if w.And != nil {
		w.And = lo.Map(w.And, func(c Where, _ int) Where { return NormalizeWhere(c) })
	}
	if w.Or != nil {
		w.Or = lo.Map(w.Or, func(c Where, _ int) Where { return NormalizeWhere(c) })
	}
	if w.Not != nil {
		not := NormalizeWhere(*w.Not)
		w.Not = &not
	}
	return w
}

func normalizePtr(s *string) *string {
	if s == nil {
		return nil
	}
	n := normalizeName(*s)
	return &n
}
