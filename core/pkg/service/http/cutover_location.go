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

// mergeAuth makes the user info of l the basic auth of a server with no auth. A bearer
// or basic auth takes its place, as in v0.62.1. It takes out of l what an API key
// replaces, and returns a note for each change.
func (l *location) mergeAuth(a *legacyAuth) []string {
	var notes []string
	// A key with no value sent no credentials, so the user info stands.
	if a.Type == "api_key" && a.Key == "" {
		a.Type = "none"
	}
	switch a.Type {
	case "", "none":
		if l.login != nil {
			password, _ := l.login.Password()
			*a = legacyAuth{
				Type:     "basic",
				Username: l.login.Username(),
				Password: password,
			}
			notes = append(
				notes,
				"The user name and the password of the host are now the "+
					"basic auth of the server. They take the place of an `Authorization` "+
					"header that a request sets.",
			)
		}
	case "api_key":
		if l.login != nil {
			notes = append(notes, "The server sends its API key, so the user name and "+
				"the password of the host are left out.")
		}
		if a.SendAs != "query_param" {
			break
		}
		query := lo.Reject(l.query, func(q xhttp.QueryParam, _ int) bool {
			return q.Parameter == a.Parameter
		})
		if len(query) < len(l.query) {
			notes = append(notes, fmt.Sprintf(
				"The API key has the name `%s`, so that parameter of the host is left out.",
				a.Parameter,
			))
		}
		l.query = query
	}
	return notes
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

// queryNames returns the name of each query parameter of params.
func queryNames(params []icd.HTTPParameter) set.Set[string] {
	names := make(set.Set[string])
	for _, p := range params {
		if p.Location == icd.HTTPParameterLocationQuery {
			names.Add(p.Name)
		}
	}
	return names
}

// addQuery returns params with the first parameter of each name of query that params
// lacks. It adds to kept each name that params holds.
func addQuery(
	params []icd.HTTPParameter,
	query []xhttp.QueryParam,
	kept set.Set[string],
) []icd.HTTPParameter {
	names := queryNames(params)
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

func parameterAt(q xhttp.QueryParam, _ int) string { return q.Parameter }

// takeAPIKey makes the only parameter of the query of l the API key of a, which keeps
// its value a secret. It does nothing when a holds an auth, or when a request of icds
// or the health check holds the name of the parameter, as the Driver would send the key
// in its place. It returns a note on the change.
func (l *location) takeAPIKey(
	a *legacyAuth,
	icds map[icd.Key]icd.ICD,
	checked []xhttp.QueryParam,
) []string {
	if len(l.query) != 1 || l.query[0].Value == "" ||
		(a.Type != "" && a.Type != "none") {
		return nil
	}
	q := l.query[0]
	for _, ic := range icds {
		for _, msg := range ic.Messages {
			if msg.HTTP != nil &&
				queryNames(msg.HTTP.Parameters).Contains(q.Parameter) {
				return nil
			}
		}
	}
	if slices.Contains(lo.Map(checked, parameterAt), q.Parameter) {
		return nil
	}
	*a = legacyAuth{
		Type:      "api_key",
		SendAs:    "query_param",
		Parameter: q.Parameter,
		Key:       q.Value,
	}
	l.query = nil
	return []string{fmt.Sprintf(
		"The parameter `%s` of the host is now the API key of the server.", q.Parameter,
	)}
}

// serverICDs returns the ICDs of the tasks of the server under key. The upgrade gives
// each ICD to one task, or to the tasks split from it, which use the same server, so no
// other server sends their requests.
func (m *move) serverICDs(
	ctx context.Context,
	key server.Key,
) (map[icd.Key]icd.ICD, error) {
	reads, writes, err := taskConfigs(ctx, m.tx)
	if err != nil {
		return nil, err
	}
	return m.svc.taskICDs(
		ctx,
		m.tx,
		lo.Filter(reads, func(c ReadConfig, _ int) bool {
			return lo.FromPtr(c.Device) == key
		}),
		lo.Filter(writes, func(c WriteConfig, _ int) bool {
			return lo.FromPtr(c.Device) == key
		}),
	)
}

// moveQuery adds query to each request of icds, and reads the bindings of the servers
// again. It returns notes on the move.
func (m *move) moveQuery(
	ctx context.Context,
	icds map[icd.Key]icd.ICD,
	query []xhttp.QueryParam,
) ([]string, error) {
	if len(query) == 0 {
		return nil, nil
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
				return nil, err
			}
			path, _, _ := strings.Cut(msg.HTTP.Path, "?")
			for name := range kept {
				notes = append(notes, fmt.Sprintf(
					"`%s %s` keeps its own `%s`.", msg.HTTP.Method, path, name,
				))
			}
		}
	}
	for _, q := range lo.FindDuplicatesBy(query, parameterOf) {
		notes = append(notes, fmt.Sprintf(
			"The host repeated `%s`, and only its first value stays.", q.Parameter,
		))
	}
	slices.Sort(notes)
	var err error
	m.bindings, err = m.svc.taskBindings(ctx, m.tx)
	return append([]string{
		"A host holds no query now, so each request of the tasks of this server and " +
			"its health check hold the parameters. Add them to each new request. Their " +
			"values stand in the ICDs of the tasks as plain text, and go out with each " +
			"export of an ICD.",
	}, notes...), err
}
