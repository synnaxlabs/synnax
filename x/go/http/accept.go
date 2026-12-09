// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
)

// acceptSpec is one entry of an Accept or Accept-Encoding header.
type acceptSpec struct {
	value string
	q     float64
}

// parseAccept parses the entries of an Accept-style header and sorts them by weight,
// highest first, keeping header order between equal weights. It drops parameters other
// than q.
func parseAccept(header string) []acceptSpec {
	var specs []acceptSpec
	for entry := range strings.SplitSeq(header, ",") {
		value, params, _ := strings.Cut(entry, ";")
		spec := acceptSpec{value: strings.TrimSpace(value), q: 1}
		if spec.value == "" {
			continue
		}
		for param := range strings.SplitSeq(params, ";") {
			k, v, _ := strings.Cut(param, "=")
			if !strings.EqualFold(strings.TrimSpace(k), "q") {
				continue
			}
			if q, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				// A weight outside [0, 1], or NaN, refuses the entry.
				spec.q = lo.Ternary(q > 0 && q <= 1, q, 0)
			}
		}
		specs = append(specs, spec)
	}
	slices.SortStableFunc(
		specs,
		func(a, b acceptSpec) int { return cmp.Compare(b.q, a.q) },
	)
	return specs
}

// Negotiate returns the first of offers that the highest weighted entry of the header
// values accepts, as http.Header.Values returns them. A missing header (no values)
// accepts the first offer. A header that is present but has no entries accepts none.
// An entry with a weight of zero refuses the offer it names exactly. Negotiate returns
// "" when no entry accepts any offer.
func Negotiate(
	values []string,
	offers []string,
	accepts func(spec, offer string) bool,
) string {
	if len(offers) == 0 {
		return ""
	}
	if len(values) == 0 {
		return offers[0]
	}
	specs := parseAccept(strings.Join(values, ","))
	refused := func(offer string) bool {
		return slices.ContainsFunc(specs, func(s acceptSpec) bool {
			return s.q == 0 && strings.EqualFold(s.value, offer)
		})
	}
	for _, spec := range specs {
		if spec.q == 0 {
			continue
		}
		for _, offer := range offers {
			if accepts(spec.value, offer) && !refused(offer) {
				return offer
			}
		}
	}
	return ""
}

// AcceptsMediaType reports whether a media range of an Accept header, such as
// "*/*", "application/*", or "application/json", covers contentType.
func AcceptsMediaType(spec, contentType string) bool {
	if spec == "*/*" || strings.EqualFold(spec, contentType) {
		return true
	}
	prefix, ok := strings.CutSuffix(spec, "/*")
	if !ok {
		return false
	}
	typ, _, _ := strings.Cut(contentType, "/")
	return strings.EqualFold(prefix, typ)
}

// AcceptsCoding reports whether an entry of an Accept-Encoding header covers coding.
func AcceptsCoding(spec, coding string) bool {
	return spec == "*" || strings.EqualFold(spec, coding)
}
