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

// addQuery returns params with a query parameter for the first one of each name of
// query
// that params lacks. It adds to kept the names of query that params holds.
func addQuery(
	params []icd.HTTPParameter,
	query []xhttp.QueryParam,
	kept set.Set[string],
) []icd.HTTPParameter {
	names := make(set.Set[string])
	for _, p := range params {
		if p.Location == icd.HTTPParameterLocationQuery {
			names.Add(p.Name)
		}
	}
	params = slices.Clone(params)
	for _, q := range lo.UniqBy(query, parameterOf) {
		if names.Contains(q.Parameter) {
			kept.Add(q.Parameter)
			continue
		}
		params = append(params, icd.HTTPParameter{
			Key:      uuid.New(),
			Name:     q.Parameter,
			Location: icd.HTTPParameterLocationQuery,
			Default:  &q.Value,
		})
	}
	return params
}

func parameterOf(q xhttp.QueryParam) string { return q.Parameter }

// moveQuery adds query to each request of the tasks of the server under key, reads the
// bindings of the server again, and reports the move. A request keeps its own value of
// a parameter.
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
	icds, err := m.svc.taskICDs(
		ctx,
		m.tx,
		lo.Filter(reads, func(c ReadConfig, _ int) bool {
			return lo.FromPtr(c.Device) == key
		}),
		lo.Filter(writes, func(c WriteConfig, _ int) bool {
			return lo.FromPtr(c.Device) == key
		}),
	)
	if err != nil {
		return err
	}
	var notes []string
	w := m.svc.cfg.ICD.NewWriter(m.tx)
	for _, ic := range icds {
		for _, msg := range ic.Messages {
			if msg.HTTP == nil {
				continue
			}
			kept := make(set.Set[string])
			if err := w.Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
				Path:  []string{"messages", msg.Key.String(), "http", "parameters"},
				Value: addQuery(msg.HTTP.Parameters, query, kept),
			})); err != nil {
				return err
			}
			path, _, _ := strings.Cut(msg.HTTP.Path, "?")
			for name := range kept {
				notes = append(notes, fmt.Sprintf(
					"`%s %s` keeps its own `%s`.", msg.HTTP.Method, path, name,
				))
			}
		}
	}
	if m.bindings, err = m.svc.taskBindings(ctx, m.tx); err != nil {
		return err
	}
	return m.reportQuery(ctx, query, notes)
}

// reportQuery reports that query moved to each request, with notes on some requests.
func (m *move) reportQuery(
	ctx context.Context,
	query []xhttp.QueryParam,
	notes []string,
) error {
	for _, q := range lo.FindDuplicatesBy(query, parameterOf) {
		notes = append(notes, fmt.Sprintf(
			"The host repeated `%s`, and only its first value stays.", q.Parameter,
		))
	}
	slices.Sort(notes)
	return device.Report(
		ctx, m.tx, m.svc.cfg.Status, m.d,
		"Moved the query of the host in the upgrade",
		strings.Join(append([]string{
			"A host holds no query now, so each request of the tasks of this server and " +
				"its health check hold the parameters. Add them to each new request.",
		}, notes...), " "),
	)
}
