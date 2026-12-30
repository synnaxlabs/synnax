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
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// readResolver resolves read configs against the ICDs and channels they read.
type readResolver struct {
	icds         *icd.Service
	enumerations *enumeration.Service
	channels     icdv0.Channels
	// imported is what converts the inline records of a v0.62 config.
	imported icdv0.Channels
	servers  *server.Service
	reads    read.Resolver
	statuses *status.Service
	writes   write.Resolver
	ins      alamos.Instrumentation
}

// resolve moves the inline requests and fields of cfg into a new ICD named name, then
// checks each endpoint of cfg, and the request that it sends, against its ICD and its
// channels, read through snap. It returns the write that creates the ICD and the
// enumerations of its fields, or nil when cfg holds no inline fields. One write stores
// one task, so when the fields of an endpoint have more than one time, cfg reads only
// the fields of the first. The write then also sets a warning status that names the
// others. An import has no inline fields here, since importInline moved them.
func (r readResolver) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
	stored, cfg *ReadConfig,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet(
		stored,
		cfg,
		func(c *ReadConfig, keep config.Keep) error {
			return r.check(ctx, snap, c, nil, nil, keep)
		},
	)
	if err != nil {
		return nil, err
	}
	l, ok, err := r.lift(ctx, snap, name, cfg)
	if err != nil {
		return nil, err
	}
	pending := make(map[icd.Key]icd.ICD)
	if ok {
		pending[l.ICD.Key] = l.ICD
	}
	err = r.check(ctx, snap, cfg, pending, l.enumerations, keep)
	if err != nil || !ok {
		return nil, err
	}
	return func(ctx context.Context, tx gorp.Tx) error {
		if err := r.create(ctx, tx, l); err != nil {
			return err
		}
		warning, ok := unreadWarning(name, l.ResolvedRead)
		if !ok {
			return nil
		}
		warning.Variant, warning.Time = status.VariantWarning, telem.Now()
		return r.statuses.NewWriter(tx).Set(ctx, &warning)
	}, nil
}

// importInline is resolve for the inline requests and fields of cfg, a config from a
// file. It creates the ICD and the enumerations, and warns through opts.
func (r readResolver) importInline(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	opts imex.ImportOptions,
	_ bool,
	cfg *ReadConfig,
) error {
	l, ok, err := r.lift(ctx, tx, name, cfg)
	if err != nil || !ok {
		return err
	}
	if err := r.create(ctx, tx, l); err != nil {
		return err
	}
	if warning, ok := unreadWarning(name, l.ResolvedRead); ok {
		return report.Write(ctx, tx, opts, r.statuses, r.ins, warning)
	}
	return nil
}

// liftedRead is what the lift of an inline config makes and does not store.
type liftedRead struct {
	v5.ResolvedRead
	enumerations []enumeration.Enumeration
}

// lift moves the inline requests and fields of cfg into a new ICD named name. It
// returns false when cfg holds none.
func (r readResolver) lift(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
	cfg *ReadConfig,
) (liftedRead, bool, error) {
	in := enumeration.NewPendingInterner()
	resolved, ok, err := v5.ResolveReadConfig(
		ctx, snap, r.imported, name, cfg, in.Intern, v5.NoteLift(r.ins, cfg.Key),
	)
	if err != nil {
		return liftedRead{}, false, err
	}
	return liftedRead{ResolvedRead: resolved, enumerations: in.Pending()}, ok, nil
}

// create stores the enumerations and the ICD of l.
func (r readResolver) create(ctx context.Context, tx gorp.Tx, l liftedRead) error {
	if err := r.enumerations.NewWriter(tx).
		WithRenameIfTaken(true).
		CreateMany(ctx, l.enumerations); err != nil {
		return err
	}
	return r.icds.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &l.ICD)
}

// unreadWarning returns a warning that names each field of resolved.Further, which the
// task named name does not read. It returns false when there is none.
func unreadWarning(name string, resolved v5.ResolvedRead) (status.Status[any], bool) {
	icds := map[icd.Key]icd.ICD{resolved.ICD.Key: resolved.ICD}
	var unread []string
	for _, cfg := range resolved.Further {
		for _, ep := range cfg.Endpoints {
			at := readName(ep, icds)
			for _, rm := range ep.Messages {
				unread = append(unread, fieldNames(resolved.ICD, rm, at)...)
			}
		}
	}
	if len(unread) == 0 {
		return status.Status[any]{}, false
	}
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Imported a task without some of its fields",
		Description: fmt.Sprintf(
			"A read of an endpoint now stores all its values at one time. The file "+
				"gives more than one time to an endpoint, so the task does not read "+
				"%s. To read them, create a second task that reads the same message "+
				"of ICD %q with their time.",
			strings.Join(unread, ", "),
			resolved.ICD.Name,
		),
	}, true
}

// fieldNames returns the name of the time field of rm and of each field that rm binds,
// in the order of its message of ic, with the endpoint at that reads it.
func fieldNames(ic icd.ICD, rm icd.ReadMessage, at string) []string {
	msg, ok := ic.Message(rm.Message)
	if !ok {
		return nil
	}
	p, ok := msg.Payload.Variant.(icd.JSONPayload)
	if !ok {
		return nil
	}
	var names []string
	for _, f := range p.Fields {
		key := f.Base().Key
		if rm.Time != nil && *rm.Time == key ||
			slices.ContainsFunc(rm.Bindings, func(b icd.ReadBinding) bool {
				return b.Field == key
			}) {
			names = append(names, fmt.Sprintf("%q of %s", f.Base().Name, at))
		}
	}
	return names
}

// check checks each enabled endpoint of cfg, and the request that it sends, against
// its ICD, from pending or else retrieved through snap, and its channels. pending and
// enumerations hold what a write has yet to create. It goes on past each error that
// keep keeps.
func (r readResolver) check(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	pending map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
	keep config.Keep,
) error {
	if err := checkICDs(cfg, keep); err != nil {
		return err
	}
	icds, err := icdsOf(ctx, snap, r.icds, readICDs(cfg), pending)
	if err != nil {
		return err
	}
	if err = r.reads.Check(
		ctx,
		snap,
		readsOf(cfg, icds),
		icds,
		enumerations,
		keep,
	); err != nil {
		return err
	}
	return r.writes.Check(ctx, snap, requestsOf(cfg, icds), icds, enumerations, keep)
}

// hash writes to h how the Driver connects to the server of cfg, and the payload of
// each ICD message that an enabled endpoint of cfg reads or sends as its request, with
// the HTTP request of the message, so an edit to any of them changes the config hash
// of the task.
func (r readResolver) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	h *content.Hash,
) error {
	if err := r.servers.Hash(ctx, snap, h, cfg.Device); err != nil {
		return err
	}
	// A hash needs no names, so the reads and requests take no ICDs.
	if err := r.reads.Hash(ctx, snap, h, readsOf(cfg, nil)); err != nil {
		return err
	}
	return r.writes.Hash(ctx, snap, h, requestsOf(cfg, nil))
}

// checkReferences checks each enabled endpoint of cfg as check does. It also refuses an
// endpoint with no request, a message of an endpoint that binds no field, and a message
// that is not a reply of the request of its endpoint, which a save keeps as a draft.
func (r readResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	icds, err := icdsOf(ctx, snap, r.icds, readICDs(cfg), nil)
	if err != nil {
		return err
	}
	reads := readsOf(cfg, icds)
	if err = r.reads.Check(ctx, snap, reads, icds, nil, nil); err != nil {
		return err
	}
	requests := requestsOf(cfg, icds)
	if err = r.writes.Check(ctx, snap, requests, icds, nil, nil); err != nil {
		return err
	}
	if err = r.reads.CheckStart(ctx, snap, reads); err != nil {
		return err
	}
	return checkReplies(cfg, icds)
}

// checkUnits checks that each scale of cfg, read through snap, takes the unit of its
// field.
func (r readResolver) checkUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	icds, err := icdsOf(ctx, snap, r.icds, readICDs(cfg), nil)
	if err != nil {
		return err
	}
	return r.reads.CheckUnits(ctx, snap, readsOf(cfg, icds))
}

// detachReferences removes from the endpoints of cfg each binding of a field that its
// ICD, read through snap, no longer holds, in the messages that it reads and in its
// request.
func (r readResolver) detachReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) (bool, error) {
	reads, err := read.DetachEach(
		ctx,
		snap,
		r.reads,
		cfg.Endpoints,
		func(ep ReadEndpoint) (icd.Key, []icd.ReadMessage, bool) {
			if ep.ICD == nil {
				return icd.Key{}, nil, false
			}
			return *ep.ICD, ep.Messages, true
		},
		func(ep ReadEndpoint, msgs []icd.ReadMessage) ReadEndpoint {
			ep.Messages = msgs
			return ep
		},
	)
	if err != nil {
		return false, err
	}
	requests, err := write.DetachEach(
		ctx,
		snap,
		r.writes,
		cfg.Endpoints,
		func(ep ReadEndpoint) (icd.Key, icd.WriteMessage, bool) {
			if ep.ICD == nil || ep.Request == nil {
				return icd.Key{}, icd.WriteMessage{}, false
			}
			return *ep.ICD, *ep.Request, true
		},
		func(ep ReadEndpoint, wm icd.WriteMessage) ReadEndpoint {
			ep.Request = &wm
			return ep
		},
	)
	return reads || requests, err
}

// checkICDs returns a validation error for an endpoint of cfg with a request or a reply
// but no ICD to find them in. It goes on past each error that keep keeps.
func checkICDs(cfg *ReadConfig, keep config.Keep) error {
	for i, ep := range cfg.Endpoints {
		if ep.ICD != nil || (ep.Request == nil && len(ep.Messages) == 0) {
			continue
		}
		err := validate.PathedError(
			validate.Errorf("required for an endpoint with a request or replies"),
			"endpoints", strconv.Itoa(i), "icd",
		)
		if keep == nil || !keep(err) {
			return err
		}
	}
	return nil
}

// detachRequests clears the request and the replies of each endpoint of cfg that names
// no ICD, as a normalize leaves one whose ICD the Core lacks.
func detachRequests(cfg *ReadConfig) {
	for i := range cfg.Endpoints {
		if cfg.Endpoints[i].ICD == nil {
			cfg.Endpoints[i].Request = nil
			cfg.Endpoints[i].Messages = []icd.ReadMessage{}
		}
	}
}

// readICDs returns the keys of the ICDs that the enabled endpoints of cfg name.
func readICDs(cfg *ReadConfig) []icd.Key {
	return lo.Uniq(
		lo.FilterMap(cfg.Endpoints, func(ep ReadEndpoint, _ int) (icd.Key, bool) {
			if ep.Disabled || ep.ICD == nil {
				return icd.Key{}, false
			}
			return *ep.ICD, true
		}),
	)
}

// icdsOf returns the ICDs of keys, from pending or else retrieved through snap. An ICD
// that does not exist is absent.
func icdsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	svc *icd.Service,
	keys []icd.Key,
	pending map[icd.Key]icd.ICD,
) (map[icd.Key]icd.ICD, error) {
	missing := lo.Filter(keys, func(k icd.Key, _ int) bool {
		_, ok := pending[k]
		return !ok
	})
	icds := make(map[icd.Key]icd.ICD, len(keys))
	if len(missing) > 0 {
		found, err := svc.NewRetrieve().
			Where(icd.MatchKeys(missing...)).
			SkipMissingKeys().
			ByKey(ctx, snap)
		if err != nil {
			return nil, err
		}
		maps.Copy(icds, found)
	}
	maps.Copy(icds, pending)
	return icds, nil
}

// endpointName names the endpoint that sends request w of ic in an error by its
// address, as the task tree of the Console shows it: "endpoint GET /units/3", with the
// path that requestOf fills, or "new GET endpoint" for an empty path, which reads the
// base URL of the device. It is empty when ic has no such message with an HTTP
// request.
func endpointName(ic icd.ICD, w icd.WriteMessage) string {
	method, path, ok := requestOf(ic, w)
	if !ok {
		return ""
	}
	if path == "" {
		return "new " + string(method) + " endpoint"
	}
	return "endpoint " + string(method) + " " + path
}

// readName names the read endpoint ep after its request in icds.
func readName(ep ReadEndpoint, icds map[icd.Key]icd.ICD) string {
	if ep.ICD == nil || ep.Request == nil {
		return ""
	}
	return endpointName(icds[*ep.ICD], *ep.Request)
}

// readOf returns the read of ep, endpoint i of a config, which names an ICD.
func readOf(i int, ep ReadEndpoint, icds map[icd.Key]icd.ICD) read.Read {
	return read.Read{
		Path:     []string{"endpoints", strconv.Itoa(i)},
		Name:     readName(ep, icds),
		ICD:      *ep.ICD,
		Messages: ep.Messages,
	}
}

// readsOf returns the read of each enabled endpoint of cfg that names an ICD, named
// after its request in icds.
func readsOf(cfg *ReadConfig, icds map[icd.Key]icd.ICD) []read.Read {
	var reads []read.Read
	for i, ep := range cfg.Endpoints {
		if !ep.Disabled && ep.ICD != nil {
			reads = append(reads, readOf(i, ep, icds))
		}
	}
	return reads
}

// requestsOf returns the request write of each enabled endpoint of cfg that names an
// ICD and a request, at endpoints.i.request, named after the request in icds.
func requestsOf(cfg *ReadConfig, icds map[icd.Key]icd.ICD) []write.Write {
	var writes []write.Write
	for i, ep := range cfg.Endpoints {
		if ep.Disabled || ep.ICD == nil || ep.Request == nil {
			continue
		}
		writes = append(writes, write.Write{
			Path:    []string{"endpoints", strconv.Itoa(i), "request"},
			Name:    readName(ep, icds),
			ICD:     *ep.ICD,
			Message: *ep.Request,
			Request: true,
			HTTP:    true,
		})
	}
	return writes
}

// checkReplies returns a validation error for an enabled endpoint of cfg with an ICD
// in icds and no request, and for a message that it reads and that is not a reply of
// its request. An HTTP task reads the response of each request as one of the replies
// of the request.
func checkReplies(cfg *ReadConfig, icds map[icd.Key]icd.ICD) error {
	for i, ep := range cfg.Endpoints {
		if ep.Disabled || ep.ICD == nil {
			continue
		}
		path := []string{"endpoints", strconv.Itoa(i)}
		ic, ok := icds[*ep.ICD]
		if !ok {
			continue
		}
		if ep.Request == nil {
			return validate.PathedError(
				validate.Errorf("required for an enabled endpoint"),
				append(path, "request")...,
			)
		}
		request, ok := ic.Message(ep.Request.Message)
		if !ok {
			continue
		}
		for k, rm := range ep.Messages {
			if slices.Contains(request.Replies, rm.Message) {
				continue
			}
			name := rm.Message.String()
			if m, ok := ic.Message(rm.Message); ok {
				name = m.Name
			}
			return validate.PathedError(
				validate.Errorf(
					"message %s is not a reply of request %s",
					name,
					request.Name,
				),
				append(path, "messages", strconv.Itoa(k), "message")...,
			)
		}
	}
	return nil
}
