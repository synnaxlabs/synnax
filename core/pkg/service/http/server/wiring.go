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
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/http"
)

func requestText(method http.Method, path string, query []http.QueryParam) string {
	var text strings.Builder
	text.WriteString(string(method) + " " + normalizePath(path))
	separator := "?"
	for _, q := range normalizeQuery(query) {
		parameter, value := url.QueryEscape(q.Parameter), url.QueryEscape(q.Value)
		text.WriteString(separator + parameter + "=" + value)
		separator = "&"
	}
	return text.String()
}

// ReadPlace names the value at pointer in the response to a request, as Service.Places
// does.
func ReadPlace(
	method http.Method,
	path string,
	query []http.QueryParam,
	pointer string,
) string {
	return fmt.Sprintf("%q in %s", pointer, requestText(method, path, query))
}

// WritePlace names field in the body of a request, as Service.Places does.
func WritePlace(
	method http.Method,
	path string,
	query []http.QueryParam,
	field icd.FieldKey,
) string {
	return fmt.Sprintf("field %v of %s", field, requestText(method, path, query))
}

// Places implements wiring.Reader. It leaves out a write of a whole message, which no
// field of a task sends.
func (s *Service) Places(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (wiring.Places, error) {
	var srv Server
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&srv).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	places := make(wiring.Places)
	for _, b := range srv.Reads {
		r := b.Request
		places.Add(ReadPlace(r.Method, r.Path, r.Query, b.Pointer), b.Channel)
	}
	for _, b := range srv.Writes {
		if b.Field != nil {
			r := b.Request
			places.Add(WritePlace(r.Method, r.Path, r.Query, *b.Field), b.Channel)
		}
	}
	return places, nil
}
