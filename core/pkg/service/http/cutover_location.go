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
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
)

// location is the parsed location of a legacy HTTP device.
type location struct {
	address  net.Address
	basePath string
	// query holds the parameters that v0.62.1 sent with each request.
	query []xhttp.QueryParam
	login *url.Userinfo
}

// addLogin makes the user info of l the basic auth of a, unless a sends an
// Authorization header, which v0.62.1 sent in place of it.
func (l location) addLogin(a *legacyAuth) error {
	if l.login == nil || a.Type == "bearer" || a.Type == "basic" {
		return nil
	}
	if a.Type == "api_key" {
		return errors.New("location has user info beside an API key")
	}
	password, _ := l.login.Password()
	*a = legacyAuth{Type: "basic", Username: l.login.Username(), Password: password}
	return nil
}

// parseQuery returns the parameters of the raw query of a URL that have a name, in
// order. A name or a value that does not decode stays as it is.
func parseQuery(raw string) []xhttp.QueryParam {
	decode := func(s string) string {
		if decoded, err := url.QueryUnescape(s); err == nil {
			return decoded
		}
		return s
	}
	var out []xhttp.QueryParam
	for pair := range strings.SplitSeq(raw, "&") {
		if name, value, _ := strings.Cut(pair, "="); name != "" {
			out = append(out, xhttp.QueryParam{
				Parameter: decode(name),
				Value:     decode(value),
			})
		}
	}
	return out
}

// missing returns the first parameter of each name of query that names lacks.
func missing(query []xhttp.QueryParam, names set.Set[string]) []xhttp.QueryParam {
	return lo.UniqBy(
		lo.Reject(query, func(q xhttp.QueryParam, _ int) bool {
			return names.Contains(q.Parameter)
		}),
		func(q xhttp.QueryParam) string { return q.Parameter },
	)
}

// takeAPIKey makes the only parameter of the query of l the API key of a, which the
// Driver sends with each request and keeps out of its messages. It does nothing when a
// is a login or a request of bindings sends a parameter of the same name.
func (l *location) takeAPIKey(a *legacyAuth, bindings []binding) {
	if len(l.query) != 1 || l.query[0].Value == "" ||
		(a.Type != "" && a.Type != "none") {
		return
	}
	q := l.query[0]
	for _, b := range bindings {
		if slices.ContainsFunc(b.query, func(own xhttp.QueryParam) bool {
			return own.Parameter == q.Parameter
		}) {
			return
		}
	}
	*a = legacyAuth{
		Type:      "api_key",
		SendAs:    "query_param",
		Parameter: q.Parameter,
		Key:       q.Value,
	}
	l.query = nil
}

// moveQuery adds each parameter of query that a request of the tasks of the server
// under key lacks to that request, reads the bindings of the server again, and reports
// the move.
func (m *move) moveQuery(
	ctx context.Context,
	key server.Key,
	query []xhttp.QueryParam,
) error {
	if len(query) == 0 {
		return nil
	}
	reads, writes, err := taskConfigs(ctx, m.tx)
	if err != nil {
		return err
	}
	keys := make(set.Set[icd.Key])
	for _, cfg := range reads {
		for _, ep := range cfg.Endpoints {
			if lo.FromPtr(cfg.Device) == key && ep.ICD != nil {
				keys.Add(*ep.ICD)
			}
		}
	}
	for _, cfg := range writes {
		for _, ep := range cfg.Endpoints {
			if lo.FromPtr(cfg.Device) == key && ep.ICD != nil {
				keys.Add(*ep.ICD)
			}
		}
	}
	icds, err := icdsOf(ctx, m.tx, m.svc.cfg.ICD, keys.Slice(), nil)
	if err != nil {
		return err
	}
	w := m.svc.cfg.ICD.NewWriter(m.tx)
	var kept []string
	for _, ic := range icds {
		for _, msg := range ic.Messages {
			if msg.HTTP == nil {
				continue
			}
			params, own := withQuery(msg.HTTP.Parameters, query)
			path, _, _ := strings.Cut(msg.HTTP.Path, "?")
			for _, name := range own {
				kept = append(kept, fmt.Sprintf(
					"`%s` of `%s %s`", name, msg.HTTP.Method, path,
				))
			}
			if err := w.Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
				Path:  []string{"messages", msg.Key.String(), "http", "parameters"},
				Value: params,
			})); err != nil {
				return err
			}
		}
	}
	bindings, err := m.svc.taskBindings(ctx, m.tx)
	if err != nil {
		return err
	}
	m.bindings[key] = bindings[key]
	text := "A host holds no query now, so each request of the tasks of this server and " +
		"its health check hold the parameters. Add them to each new request."
	if len(kept) > 0 {
		slices.Sort(kept)
		text += " A request sends one value for each name, so these parameters keep the " +
			"value of the request: " + strings.Join(
			kept,
			", ",
		) + "."
	}
	return device.Report(
		ctx, m.tx, m.svc.cfg.Status, m.d,
		"Moved the query of the host in the upgrade", text,
	)
}

// withQuery returns params with a query parameter for each one of query that it lacks,
// and the names of query that it holds, which keep their value.
func withQuery(
	params []icd.HTTPParameter,
	query []xhttp.QueryParam,
) (next []icd.HTTPParameter, kept []string) {
	names := make(set.Set[string])
	for _, p := range params {
		if p.Location == icd.HTTPParameterLocationQuery {
			names.Add(p.Name)
		}
	}
	for _, q := range query {
		if names.Contains(q.Parameter) && !slices.Contains(kept, q.Parameter) {
			kept = append(kept, q.Parameter)
		}
	}
	next = slices.Clone(params)
	for _, q := range missing(query, names) {
		next = append(next, icd.HTTPParameter{
			Key:      uuid.New(),
			Name:     q.Parameter,
			Location: icd.HTTPParameterLocationQuery,
			Default:  &q.Value,
		})
	}
	return next, kept
}
