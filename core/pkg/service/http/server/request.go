// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// normalizePath returns path with one leading '/'. It keeps a trailing '/', which
// servers can route apart from the path without it.
func normalizePath(path string) string {
	if path == "" {
		return ""
	}
	return "/" + strings.TrimLeft(path, "/")
}

// normalizeQuery returns a copy of query sorted by parameter, then value.
func normalizeQuery(query []http.QueryParam) []http.QueryParam {
	query = slices.Clone(query)
	slices.SortStableFunc(query, func(a, b http.QueryParam) int {
		return cmp.Or(
			strings.Compare(a.Parameter, b.Parameter),
			strings.Compare(a.Value, b.Value),
		)
	})
	return query
}

// normalize puts the path of each binding of s in the form normalizePath returns and
// sorts each query by parameter, then value.
func normalize(s *Server) {
	for i := range s.Reads {
		r := &s.Reads[i].Request
		r.Path, r.Query = normalizePath(r.Path), normalizeQuery(r.Query)
	}
	for i := range s.Writes {
		r := &s.Writes[i].Request
		r.Path, r.Query = normalizePath(r.Path), normalizeQuery(r.Query)
	}
}

// normalizing returns a set of the request of each binding of s that normalize
// changes.
func normalizing(s Server) []Action {
	var acts []Action
	set := func(list, key string, request any) {
		acts = append(acts, NewSetAction(SetPayload{
			Path:  []string{list, key, "request"},
			Value: request,
		}))
	}
	for _, r := range s.Reads {
		n := r.Request
		n.Path, n.Query = normalizePath(n.Path), normalizeQuery(n.Query)
		if n.Path != r.Request.Path || !slices.Equal(n.Query, r.Request.Query) {
			set("reads", r.Key, n)
		}
	}
	for _, w := range s.Writes {
		n := w.Request
		n.Path, n.Query = normalizePath(n.Path), normalizeQuery(n.Query)
		if n.Path != w.Request.Path || !slices.Equal(n.Query, w.Request.Query) {
			set("writes", w.Key, n)
		}
	}
	return acts
}

type requestKey struct {
	method, path, query string
}

// prepare validates s, then normalizes it. It refuses a read of the same request,
// pointer, and index as another read, and a write of the same request and field as
// another write.
func prepare(s *Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	normalize(s)
	type readKey struct {
		request requestKey
		pointer string
		index   channel.Key
	}
	v := validate.New("Server")
	reads := make(set.Set[readKey], len(s.Reads))
	for i, r := range s.Reads {
		query := make(url.Values, len(r.Request.Query))
		for _, q := range r.Request.Query {
			query.Add(q.Parameter, q.Value)
		}
		k := readKey{
			request: requestKey{
				method: string(r.Request.Method),
				path:   r.Request.Path,
				query:  query.Encode(),
			},
			pointer: r.Pointer,
			index:   r.Index,
		}
		v.Ternaryf(
			fmt.Sprintf("reads.%d", i),
			reads.Contains(k),
			"duplicates the read of %q from %s %s",
			r.Pointer,
			r.Request.Method,
			r.Request.Path,
		)
		reads.Add(k)
	}
	type writeKey struct {
		request requestKey
		field   icd.FieldKey
	}
	writes := make(set.Set[writeKey], len(s.Writes))
	for i, w := range s.Writes {
		query := make(url.Values, len(w.Request.Query))
		for _, q := range w.Request.Query {
			query.Add(q.Parameter, q.Value)
		}
		k := writeKey{request: requestKey{
			method: string(w.Request.Method),
			path:   w.Request.Path,
			query:  query.Encode(),
		}}
		if w.Field != nil {
			k.field = *w.Field
		}
		v.Ternaryf(
			fmt.Sprintf("writes.%d", i),
			writes.Contains(k),
			"duplicates the write to %s %s",
			w.Request.Method,
			w.Request.Path,
		)
		writes.Add(k)
	}
	return v.Error()
}
