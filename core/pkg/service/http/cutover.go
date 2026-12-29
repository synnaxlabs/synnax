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
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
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
	Secure                *bool                  `json:"secure"`
	VerifySSL             *bool                  `json:"verify_ssl"`
	TimeoutMs             *float64               `json:"timeout_ms"`
	Auth                  legacyAuth             `json:"auth"`
	MaxConcurrentRequests *float64               `json:"max_concurrent_requests"`
	HealthCheck           *legacyHealthCheck     `json:"health_check"`
	QueryParams           map[string]string      `json:"query_params"`
	Write                 map[string]channel.Key `json:"write"`
	Version               int                    `json:"version"`
}

const (
	defaultLegacyTimeout  = 100 * telem.Millisecond
	minTimeout            = 10 * telem.Millisecond
	maxTimeout            = telem.Hour
	defaultLegacyRequests = 6
	maxConcurrentRequests = 64
)

// DeviceMigration returns the migration that moves each HTTP device of legacy into the
// server table, under device.TypedKey of its key. Its credentials become secrets, the
// read fields and write endpoints of its tasks become bindings, and it keeps its
// status. The query of its location becomes its API key, or goes to its health check
// and to each request of its tasks. It must run after the ICD migrations, as it reads
// read fields from ICDs and writes requests to them. A device whose properties do not
// decode, whose location does not parse, or whose server is invalid is dropped. A
// device that already has a server is skipped. Every HTTP device leaves legacy, and a
// task config whose server did not move loses its server.
func (s *Service) DeviceMigration(legacy *device.Service) gorp.Migration {
	return migrate.New(
		"v63_http_typed_servers",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []device.Device
			if err := gorp.BindValues(
				legacy.NewRetrieve().
					Where(gorp.Match[device.Key, *device.Device](func(
						_ gorp.Context,
						d *device.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, "http"), nil
					})),
				&rows,
			).Exec(ctx, tx); err != nil {
				return err
			}
			bindings, err := s.taskBindings(ctx, tx)
			if err != nil {
				return err
			}
			var renames device.Renames
			for _, d := range rows {
				m := move{
					svc:      s,
					tx:       tx,
					ins:      ins,
					d:        d,
					bindings: bindings,
					renames:  &renames,
				}
				if err = m.run(ctx); err != nil {
					return err
				}
				if err = legacy.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			if err = renames.Report(ctx, tx, ins, s.cfg.Status); err != nil {
				return err
			}
			if err = clearMissingServers(
				ctx, tx, s.Servers, ins, func(c *ReadConfig) **server.Key {
					return &c.Device
				},
			); err != nil {
				return err
			}
			return clearMissingServers(
				ctx, tx, s.Servers, ins, func(c *WriteConfig) **server.Key {
					return &c.Device
				},
			)
		},
	)
}

type move struct {
	svc      *Service
	tx       gorp.Tx
	ins      alamos.Instrumentation
	d        device.Device
	bindings map[server.Key][]binding
	secrets  []secret.Key
	renames  *device.Renames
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
	if err = device.Decode(m.d, &p); err != nil {
		return m.dropDevice(ctx, err)
	}
	next := server.Server{Key: key, Rack: m.d.Rack, Name: m.d.Name}
	next.SetDefaults()
	loc, err := parseLocation(m.d.Location)
	if err != nil {
		return m.dropDevice(ctx, err)
	}
	if p.Version == 0 {
		p.Auth = m.v0Auth(p)
	}
	icds, err := m.serverICDs(ctx, key)
	if err != nil {
		return err
	}
	next.Address, next.BasePath = loc.address, loc.basePath
	next.Transport = transport(p)
	notes := setLimits(&next, p)
	if p.HealthCheck != nil {
		var dropped []string
		next.HealthCheck, dropped = m.healthCheck(*p.HealthCheck)
		notes = append(notes, dropped...)
	}
	notes = append(notes, loc.mergeAuth(&p.Auth, icds, next.HealthCheck.Headers)...)
	notes = append(
		notes,
		loc.takeAPIKey(&p.Auth, icds, next.HealthCheck.QueryParams)...,
	)
	var dropped []string
	loc.query, dropped = keepText(loc.query, "host")
	notes = append(notes, dropped...)
	notes = append(notes, addCheckQuery(&next, loc.query)...)
	if next.Group, err = device.KeepGroup(
		ctx, m.tx, m.ins, m.d, resource.TypeHTTPServer, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	created, err := m.create(ctx, &next, p.Auth)
	if err != nil || !created {
		return err
	}
	return m.moveUses(ctx, next, p, icds, loc.query, notes)
}

// moveUses moves the query, the status, and the tasks of the device to next, the server
// that replaces it, and reports notes and those of the query.
func (m *move) moveUses(
	ctx context.Context,
	next server.Server,
	p legacyProperties,
	icds map[icd.Key]icd.ICD,
	query []xhttp.QueryParam,
	notes []string,
) error {
	moved, err := m.moveQuery(ctx, icds, query)
	if err != nil {
		return err
	}
	if notes = append(notes, moved...); len(notes) > 0 {
		if err := device.Report(
			ctx, m.tx, m.svc.cfg.Status, m.d,
			"Changed server in the update", strings.Join(notes, " "),
		); err != nil {
			return err
		}
	}
	if err := device.CarryStatus[server.StatusDetails](
		ctx, m.tx, m.svc.cfg.Status, m.d.Key, next.ResourceID(),
	); err != nil {
		return err
	}
	m.bindings[next.Key] = append(
		m.bindings[next.Key],
		m.legacyWrites(p, m.bindings[next.Key], query)...,
	)
	m.bindings[next.Key] = append(
		m.bindings[next.Key],
		m.storedReads(icds, m.bindings[next.Key])...,
	)
	return m.bind(ctx, next.Key)
}

// create creates next with auth, and gives the device the name that next gets. When
// next is not valid, it drops the device and the secrets of the move, and returns
// false.
func (m *move) create(
	ctx context.Context,
	next *server.Server,
	auth legacyAuth,
) (bool, error) {
	var err error
	if next.Auth, err = m.auth(ctx, auth); err == nil {
		err = m.svc.Servers.NewWriter(m.tx).
			WithRenameIfTaken(true).
			WithHandlesLater().
			Create(ctx, next)
	}
	if err == nil {
		m.renames.Add(next.ResourceID(), m.d.Name, next.Name)
		m.d.Name = next.Name
		return true, nil
	}
	if !errors.Is(err, validate.ErrValidation) {
		return false, err
	}
	if err := m.svc.cfg.Secret.NewWriter(m.tx).Delete(ctx, m.secrets...); err != nil {
		return false, err
	}
	return false, m.dropDevice(ctx, err)
}

// addCheckQuery adds the parameters of query to the health check of next. It keeps each
// one that the check already has, with a note.
func addCheckQuery(next *server.Server, query []xhttp.QueryParam) []string {
	var notes []string
	own := lo.Map(next.HealthCheck.QueryParams, parameterAt)
	for _, q := range lo.UniqBy(query, parameterOf) {
		if slices.Contains(own, q.Parameter) {
			notes = append(
				notes,
				fmt.Sprintf("The health check keeps its own `%s`.", q.Parameter),
			)
			continue
		}
		next.HealthCheck.QueryParams = append(next.HealthCheck.QueryParams, q)
	}
	return notes
}

// setLimits gives next the timeout and the request limit of p, or the nearest value
// that a server takes, with a note.
func setLimits(next *server.Server, p legacyProperties) []string {
	var notes []string
	next.Timeout = defaultLegacyTimeout
	if p.TimeoutMs != nil {
		ms := min(
			max(*p.TimeoutMs, float64(minTimeout/telem.Millisecond)),
			float64(maxTimeout/telem.Millisecond),
		)
		next.Timeout = telem.TimeSpan(ms * float64(telem.Millisecond))
		if ms != *p.TimeoutMs {
			notes = append(notes, fmt.Sprintf(
				"`timeout_ms` %s was out of range and is now %d.",
				strconv.FormatFloat(*p.TimeoutMs, 'f', -1, 64),
				next.Timeout/telem.Millisecond,
			))
		}
	}
	next.MaxConcurrentRequests = defaultLegacyRequests
	if p.MaxConcurrentRequests != nil {
		n := min(max(*p.MaxConcurrentRequests, 1), maxConcurrentRequests)
		next.MaxConcurrentRequests = uint32(n)
		if n != *p.MaxConcurrentRequests {
			notes = append(notes, fmt.Sprintf(
				"`max_concurrent_requests` %s was out of range and is now %d.",
				strconv.FormatFloat(*p.MaxConcurrentRequests, 'f', -1, 64),
				next.MaxConcurrentRequests,
			))
		}
	}
	return notes
}

func (m *move) dropDevice(ctx context.Context, reason error) error {
	return device.Drop(ctx, m.tx, m.ins, m.svc.cfg.Status, m.d, reason.Error())
}

func (m *move) warn(msg string) {
	m.ins.L.Warn(msg, zap.String("key", m.d.Key), zap.String("name", m.d.Name))
}

// parseLocation splits a legacy location of the form
// [user[:password]@]host[:port][/base/path][?query]. It leaves out a fragment, which
// v0.62.1 did not send. Its errors hold no text of raw, which can hold credentials.
func parseLocation(raw string) (location, error) {
	rest := raw
	for _, scheme := range []string{"http://", "https://"} {
		rest = strings.TrimPrefix(rest, scheme)
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	host, tail := rest[:end], rest[end:]
	var loc location
	if info, after, ok := strings.CutLast(host, "@"); ok {
		host = after
		loc.login = parseLogin(info)
	}
	// curl took the zone of an IPv6 address after a bare percent sign. It read "%25" as
	// an escape, unless the zone ended there.
	if ip, zone, ok := strings.Cut(host, "%"); ok && strings.HasPrefix(host, "[") &&
		(!strings.HasPrefix(zone, "25") || strings.HasPrefix(zone, "25]")) {
		host = ip + "%25" + zone
	}
	u, err := url.Parse("http://" + host + escapePercents(tail))
	switch {
	case err != nil:
		return location{}, errors.New("location is not a valid URL")
	case u.Hostname() == "":
		return location{}, errors.New("location has no host")
	}
	name, err := device.NormalHost(u.Hostname())
	if err != nil {
		return location{}, err
	}
	addr := net.Address{Host: name}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return location{}, errors.New("location has a bad port")
		}
		addr.Port = new(uint16(port))
	}
	loc.address, loc.query = addr, parseQuery(u.RawQuery)
	// v0.62.1 sent the base path as it stands here. The Driver escapes what a URL
	// cannot hold.
	if end = strings.IndexAny(tail, "?#"); end >= 0 {
		tail = tail[:end]
	}
	loc.basePath = strings.ReplaceAll(tail, " ", "%20")
	return loc, nil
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
	err := m.svc.cfg.Secret.NewWriter(m.tx).
		WithRenameIfTaken(true).
		Create(ctx, &s, []byte(value))
	if err != nil {
		var zero secret.Key
		return zero, errors.Wrapf(err, "%s of device %s", name, m.d.Key)
	}
	m.secrets = append(m.secrets, s.Base().Key)
	return s.Base().Key, nil
}

// v0Auth returns the auth of a v0 device, which can hold its API key as its only
// query parameter.
func (m *move) v0Auth(p legacyProperties) legacyAuth {
	a := p.Auth
	if len(p.QueryParams) == 0 {
		return a
	}
	if (a.Type != "none" && a.Type != "") || len(p.QueryParams) > 1 {
		m.warn("dropped the query parameters of a v0 HTTP device that do not map " +
			"to one API key")
		return a
	}
	for name, value := range p.QueryParams {
		a = legacyAuth{
			Type:      "api_key",
			SendAs:    "query_param",
			Parameter: name,
			Key:       value,
		}
	}
	return a
}

func (m *move) auth(ctx context.Context, a legacyAuth) (auth.Auth, error) {
	var (
		v   auth.AuthVariant
		err error
	)
	switch a.Type {
	case "", "none":
		v = auth.NoneAuth{}
	case "bearer":
		var token secret.Key
		token, err = m.store(ctx, "token", a.Token)
		v = auth.BearerAuth{Token: token}
	case "basic":
		// The first colon ends the user name in the header that the Driver sends.
		name, rest, ok := strings.Cut(a.Username, ":")
		if ok {
			a.Password = rest + ":" + a.Password
		}
		basic := auth.BasicAuth{Username: name}
		if a.Password != "" {
			var password secret.Key
			password, err = m.store(ctx, "password", a.Password)
			basic.Password = &password
		}
		v = basic
	case "api_key":
		var key secret.Key
		key, err = m.store(ctx, "API key", a.Key)
		if a.SendAs == "query_param" {
			v = auth.APIKeyQueryParamAuth{Key: key, Parameter: a.Parameter}
		} else {
			v = auth.APIKeyHeaderAuth{Key: key, Header: strings.TrimSpace(a.Header)}
		}
	default:
		err = validate.Errorf("the auth type is unknown")
	}
	if err != nil {
		return auth.Auth{}, err
	}
	return auth.Auth{Variant: v}, nil
}

// healthCheck converts h. A health check that is still invalid takes the default one,
// with a warning. It returns a note for each change.
func (m *move) healthCheck(h legacyHealthCheck) (server.HealthCheck, []string) {
	next := server.HealthCheck{
		Method: xhttp.Method(h.Method),
		Path:   strings.TrimSpace(h.Path),
		Body:   h.Body,
	}
	if next.Method == "" {
		next.Method = xhttp.MethodGet
	}
	for _, header := range h.Headers {
		header.Name = strings.TrimSpace(header.Name)
		if header.Name != "" {
			next.Headers = append(next.Headers, header)
		}
	}
	path, query, _ := strings.Cut(next.Path, "?")
	next.Path = path
	var notes []string
	next.QueryParams, notes = keepText(parseQuery(query), "health check")
	for _, q := range h.QueryParams {
		if q.Parameter != "" {
			next.QueryParams = append(next.QueryParams, q)
		}
	}
	if h.Response != nil && (h.ValidateResponse == nil || *h.ValidateResponse) {
		next.Response = m.response(*h.Response)
	}
	if err := next.Validate(); err != nil {
		m.warn("replaced the invalid health check of an HTTP device with the default")
		next = server.HealthCheck{}
		next.SetDefaults()
		notes = []string{
			"The health check is not valid, so the server has the default " +
				"one now.",
		}
	}
	return next, notes
}

// response converts r, or returns nil with a warning when its value does not match its
// type.
func (m *move) response(r legacyResponse) *server.Response {
	base := server.BaseResponse{Pointer: r.Pointer}
	var variant server.ResponseVariant
	switch v := r.ExpectedValue.(type) {
	case string:
		variant = server.StringResponse{BaseResponse: base, ExpectedValue: v}
	case float64:
		variant = server.NumberResponse{BaseResponse: base, ExpectedValue: v}
	case bool:
		variant = server.BooleanResponse{BaseResponse: base, ExpectedValue: v}
	case nil:
		variant = server.NullResponse{BaseResponse: base}
	}
	next := server.Response{Variant: variant}
	if variant == nil || string(next.ExpectedValueType()) != r.ExpectedValueType {
		m.warn("dropped the health check response of an HTTP device that does not " +
			"match its type")
		return nil
	}
	return &next
}

// clearMissingServers clears the server of each stored config whose server does not
// exist, such as the server of a dropped device, with a warning.
func clearMissingServers[E gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
	servers *server.Service,
	ins alamos.Instrumentation,
	serverOf func(E) **server.Key,
) error {
	var cfgs []E
	if err := gorp.NewRetrieve[uuid.UUID, E]().Entries(&cfgs).
		Exec(ctx, tx); err != nil {
		return err
	}
	keys := make(set.Set[server.Key])
	for i := range cfgs {
		if k := *serverOf(cfgs[i]); k != nil {
			keys.Add(*k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var found []server.Server
	if err := servers.NewRetrieve().
		Where(server.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, srv := range found {
		keys.Remove(srv.Key)
	}
	var cleared []E
	for i := range cfgs {
		k := serverOf(cfgs[i])
		if *k == nil || !keys.Contains(**k) {
			continue
		}
		ins.L.Warn(
			"cleared the server of an HTTP task config, as its device did not move",
			zap.Stringer("config", cfgs[i].GorpKey()),
			zap.Stringer("server", **k),
		)
		*k = nil
		cleared = append(cleared, cfgs[i])
	}
	return gorp.WrapWriter[uuid.UUID, E](tx).Set(ctx, cleared...)
}
