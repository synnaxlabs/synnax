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
	"encoding/json/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyAuth is a frozen copy of the auth properties of a legacy HTTP device.
type legacyAuth struct {
	Type      string `json:"type"`
	Token     string `json:"token"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Header    string `json:"header"`
	Key       string `json:"key"`
	SendAs    string `json:"send_as"`
	Parameter string `json:"parameter"`
}

type legacyResponse struct {
	Pointer           string `json:"pointer"`
	ExpectedValueType string `json:"expected_value_type"`
	ExpectedValue     any    `json:"expected_value"`
}

type legacyHealthCheck struct {
	Method           string             `json:"method"`
	Path             string             `json:"path"`
	Headers          []xhttp.Header     `json:"headers"`
	QueryParams      []xhttp.QueryParam `json:"query_params"`
	Body             string             `json:"body"`
	ValidateResponse *bool              `json:"validate_response"`
	Response         *legacyResponse    `json:"response"`
}

// legacyProperties is a frozen copy of the properties of an HTTP device in the legacy
// device table, in both the v0 and the v1 shapes that the Console writes.
type legacyProperties struct {
	Secure                *bool              `json:"secure"`
	VerifySSL             *bool              `json:"verify_ssl"`
	TimeoutMs             *float64           `json:"timeout_ms"`
	Auth                  legacyAuth         `json:"auth"`
	MaxConcurrentRequests *float64           `json:"max_concurrent_requests"`
	HealthCheck           *legacyHealthCheck `json:"health_check"`
	QueryParams           map[string]string  `json:"query_params"`
	Version               int                `json:"version"`
}

const (
	defaultLegacyTimeout  = 100 * telem.Millisecond
	minTimeout            = 10 * telem.Millisecond
	maxTimeout            = telem.Hour
	defaultLegacyRequests = 6
	maxConcurrentRequests = 64
)

// DeviceMigration returns the migration that moves each HTTP device of legacy into the
// server table, under device.TypedKey of its key. Its credentials become secrets and it
// keeps its status. A device whose properties do not decode, whose location does not
// parse, or whose server is invalid is quarantined. Legacy devices stay in legacy, as
// task configs still reference them. A device that already has a server is skipped.
func (s *Service) DeviceMigration(legacy *device.Service) gorp.Migration {
	return migrate.New(
		"v63_http_typed_servers",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []device.Device
			if err := legacy.NewRetrieve().
				Where(device.Match(func(
					_ gorp.Context,
					_ device.Retrieve,
					d *device.Device,
				) (bool, error) {
					return strings.EqualFold(d.Make, "http"), nil
				})).
				Entries(&rows).
				Exec(ctx, tx); err != nil {
				return err
			}
			for _, d := range rows {
				m := move{svc: s, tx: tx, ins: ins, d: d}
				if err := m.run(ctx); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

type move struct {
	svc     *Service
	tx      gorp.Tx
	ins     alamos.Instrumentation
	d       device.Device
	secrets []secret.Key
}

func (m *move) run(ctx context.Context) error {
	key := device.TypedKey(m.d.Key)
	exists, err := m.svc.Servers.NewRetrieve().
		Where(server.MatchKeys(key)).
		Exists(ctx, m.tx)
	if err != nil || exists {
		return err
	}
	var p legacyProperties
	b, err := json.Marshal(m.d.Properties)
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil {
		return m.quarantine(ctx, errors.Wrap(err, "properties do not decode"))
	}
	next := server.Server{Key: key, Rack: m.d.Rack, Name: m.d.Name}
	next.SetDefaults()
	if next.Address, next.BasePath, err = parseLocation(m.d.Location); err != nil {
		return m.quarantine(ctx, err)
	}
	next.Transport = transport(p)
	next.Timeout = defaultLegacyTimeout
	if p.TimeoutMs != nil {
		ms := telem.TimeSpan(*p.TimeoutMs * float64(telem.Millisecond))
		next.Timeout = min(max(ms, minTimeout), maxTimeout)
	}
	next.MaxConcurrentRequests = defaultLegacyRequests
	if p.MaxConcurrentRequests != nil {
		n := min(max(*p.MaxConcurrentRequests, 1), maxConcurrentRequests)
		next.MaxConcurrentRequests = uint32(n)
	}
	if p.HealthCheck != nil {
		next.HealthCheck = m.healthCheck(*p.HealthCheck)
	}
	if next.Auth, err = m.auth(ctx, p); err == nil {
		err = m.svc.Servers.NewWriter(m.tx).Create(ctx, &next)
	}
	if err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		if err := m.svc.cfg.Secret.NewWriter(m.tx).
			Delete(ctx, m.secrets...); err != nil {
			return err
		}
		return m.quarantine(ctx, err)
	}
	if m.d.Group != nil {
		m.warn("an HTTP device left its group because typed devices have no groups")
	}
	return device.CarryStatus[server.StatusDetails](
		ctx, m.tx, m.svc.cfg.Status, m.d.Key, next.ResourceID(),
	)
}

func (m *move) quarantine(ctx context.Context, reason error) error {
	return device.Quarantine(ctx, m.tx, m.ins, m.d, reason.Error())
}

func (m *move) warn(msg string) {
	m.ins.L.Warn(msg, zap.String("key", m.d.Key), zap.String("name", m.d.Name))
}

// parseLocation splits a legacy location of the form host[:port][/base/path] into an
// address and a base path.
func parseLocation(location string) (net.Address, string, error) {
	rest := location
	for _, scheme := range []string{"http://", "https://"} {
		rest = strings.TrimPrefix(rest, scheme)
	}
	u, err := url.Parse("http://" + rest)
	if err != nil {
		return net.Address{}, "", errors.Wrapf(err, "location %q", location)
	}
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return net.Address{}, "", errors.Newf(
			"location %q is not host:port/path",
			location,
		)
	}
	addr := net.Address{Host: u.Hostname()}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return net.Address{}, "", errors.Newf(
				"location %q has a bad port",
				location,
			)
		}
		addr.Port = new(uint16(port))
	}
	return addr, u.EscapedPath(), nil
}

func transport(p legacyProperties) tls.Transport {
	if p.Secure != nil && !*p.Secure {
		return tls.Transport{Variant: tls.PlaintextTransport{}}
	}
	t := tls.TLSTransport{}
	t.SetDefaults()
	if p.VerifySSL != nil && !*p.VerifySSL {
		t.ServerTrust.Variant = tls.ValidationDisabledServerTrust{}
	}
	return tls.Transport{Variant: t}
}

// store stores value as a secret named for the device and returns its key.
func (m *move) store(ctx context.Context, name, value string) (secret.Key, error) {
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: m.d.Name + " " + name},
	}}
	err := m.svc.cfg.Secret.NewWriter(m.tx).Set(ctx, &s, []byte(value))
	if err != nil {
		return s.Base().Key, errors.Wrapf(err, "%s of device %s", name, m.d.Key)
	}
	m.secrets = append(m.secrets, s.Base().Key)
	return s.Base().Key, nil
}

func (m *move) auth(ctx context.Context, p legacyProperties) (server.Auth, error) {
	a := p.Auth
	if p.Version == 0 && (a.Type == "none" || a.Type == "") && len(p.QueryParams) > 0 {
		names := make([]string, 0, len(p.QueryParams))
		for name := range p.QueryParams {
			names = append(names, name)
		}
		slices.Sort(names)
		a = legacyAuth{
			Type:      "api_key",
			SendAs:    "query_param",
			Parameter: names[0],
			Key:       p.QueryParams[names[0]],
		}
	}
	switch a.Type {
	case "", "none":
		return server.Auth{Variant: server.NoneAuth{}}, nil
	case "bearer":
		token, err := m.store(ctx, "token", a.Token)
		return server.Auth{Variant: server.BearerAuth{Token: token}}, err
	case "basic":
		password, err := m.store(ctx, "password", a.Password)
		return server.Auth{Variant: server.BasicAuth{
			Username: a.Username,
			Password: password,
		}}, err
	case "api_key":
		key, err := m.store(ctx, "API key", a.Key)
		if a.SendAs == "query_param" {
			return server.Auth{Variant: server.APIKeyQueryParamAuth{
				Key:       key,
				Parameter: a.Parameter,
			}}, err
		}
		return server.Auth{Variant: server.APIKeyHeaderAuth{
			Key:    key,
			Header: a.Header,
		}}, err
	}
	return server.Auth{}, errors.Wrapf(
		validate.ErrValidation, "unknown auth type %q", a.Type,
	)
}

func (m *move) healthCheck(h legacyHealthCheck) server.HealthCheck {
	next := server.HealthCheck{
		Method: xhttp.Method(h.Method),
		Path:   h.Path,
		Body:   h.Body,
	}
	if next.Method == "" {
		next.Method = xhttp.MethodGet
	}
	for _, header := range h.Headers {
		if header.Name != "" {
			next.Headers = append(next.Headers, header)
		}
	}
	for _, q := range h.QueryParams {
		if q.Parameter != "" {
			next.QueryParams = append(next.QueryParams, q)
		}
	}
	if h.Response == nil || (h.ValidateResponse != nil && !*h.ValidateResponse) {
		return next
	}
	base := server.BaseResponse{Pointer: h.Response.Pointer}
	var variant server.ResponseVariant
	switch v := h.Response.ExpectedValue.(type) {
	case string:
		variant = server.StringResponse{BaseResponse: base, ExpectedValue: v}
	case float64:
		variant = server.NumberResponse{BaseResponse: base, ExpectedValue: v}
	case bool:
		variant = server.BooleanResponse{BaseResponse: base, ExpectedValue: v}
	case nil:
		variant = server.NullResponse{BaseResponse: base}
	}
	r := server.Response{Variant: variant}
	if variant == nil || string(r.ExpectedValueType()) != h.Response.ExpectedValueType {
		m.warn("dropped the health check response of an HTTP device that does not " +
			"match its type")
		return next
	}
	next.Response = &r
	return next
}
