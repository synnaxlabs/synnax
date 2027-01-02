// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filename"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// Service is the central import/export registry. Handlers are registered via
// [Service.RegisterImportExporter], [Service.RegisterImporter], or
// [Service.RegisterExporter], and [Service.Import] and [Service.Export] route to them
// by type. Service is safe for concurrent registration and lookup.
type Service struct {
	cfg       ServiceConfig
	mu        sync.RWMutex
	importers map[string]Importer
	exporters map[resource.Type]Exporter
}

// ServiceConfig is the configuration of a [Service].
type ServiceConfig struct {
	// Moves returns the ImportOptions.Move of the import of a file, or nil when no link
	// of the file moves.
	//
	// [OPTIONAL]
	Moves func(Envelope, ImportOptions) gorp.MoveFunc
	// PlanMove reports whether the function that Moves returns moves a link that reads
	// a target, and the path of the target that it moves to. The path is empty when the
	// importer cannot retrieve a group on it. PlanMove writes nothing.
	//
	// [OPTIONAL]
	PlanMove func(
		context.Context,
		gorp.Snapshot,
		Envelope,
		ImportOptions,
		gorp.Target,
	) (path string, moves bool, err error)
}

// NewService creates a new, empty [Service], safe for concurrent use. A later config
// overrides an earlier one.
func NewService(cfgs ...ServiceConfig) *Service {
	var cfg ServiceConfig
	for _, c := range cfgs {
		cfg.Moves = override.Nil(cfg.Moves, c.Moves)
		cfg.PlanMove = override.Nil(cfg.PlanMove, c.PlanMove)
	}
	return &Service{
		cfg:       cfg,
		importers: make(map[string]Importer),
		exporters: make(map[resource.Type]Exporter),
	}
}

// RegisterImportExporter registers a single handler for both halves under its own type.
// Use this for symmetric services (one resource type for both import and export) —
// e.g., logs, schematics. It returns ErrTypeTaken if either half of the type is already
// registered, leaving both halves untouched.
func (s *Service) RegisterImportExporter(ie ImportExporter) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := ie.Type()
	if _, taken := s.importers[string(t)]; taken {
		return typeTakenError("importer", string(t))
	}
	if _, taken := s.exporters[t]; taken {
		return typeTakenError("exporter", string(t))
	}
	s.importers[string(t)] = ie
	s.exporters[t] = ie
	return nil
}

// RegisterImporter adds an Importer for t. Use it when a service registers under
// fine-grained type strings ("http_read") but exports under one coarse type ("task").
// It returns ErrTypeTaken if an Importer is already registered for t.
func (s *Service) RegisterImporter(t string, i Importer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.importers[t]; taken {
		return typeTakenError("importer", t)
	}
	s.importers[t] = i
	return nil
}

// RegisterExporter adds an [Exporter] for the given resource type. See
// [Service.RegisterImporter] for the asymmetric-registration use case. It returns
// ErrTypeTaken if an Exporter is already registered for the type.
func (s *Service) RegisterExporter(e Exporter) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.exporters[e.Type()]; taken {
		return typeTakenError("exporter", string(e.Type()))
	}
	s.exporters[e.Type()] = e
	return nil
}

// ErrTypeTaken is returned when a handler is registered for a type another handler
// already claims. Two services claiming one type is a wiring mistake: the second
// registration would silently shadow the first.
var ErrTypeTaken = errors.New("import/export type already registered")

func typeTakenError(kind, typ string) error {
	return errors.Wrapf(ErrTypeTaken, "%s for type %q", kind, typ)
}

func notFoundError[T ~string](typ T, kind string) error {
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, "no %s registered for type %q", kind, typ),
		"type",
	)
}

// ResolveType returns the registration type string Import will route envelope to. A
// non-empty envelope.Type passes through; a typeless envelope's body is offered to
// every Importer's Match in sorted type order, first claim winning. It returns a
// validation error scoped to the "type" field when nothing claims the body.
func (s *Service) ResolveType(envelope Envelope) (string, error) {
	if envelope.Type != "" {
		return envelope.Type, nil
	}
	body := envelope.body
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range slices.Sorted(maps.Keys(s.importers)) {
		if s.importers[t].Match(body) {
			return t, nil
		}
	}
	return "", newFieldError("type", "file does not match any known resource format")
}

// RequiresLinks returns the Importer.RequiresLinks of the Importer that Decode routes
// envelope to. It fails as Decode fails when nothing claims envelope.
func (s *Service) RequiresLinks(envelope Envelope) (bool, error) {
	importer, _, err := s.importerOf(envelope)
	if err != nil {
		return false, err
	}
	return importer.RequiresLinks(), nil
}

// Format returns the Importer.Format of the type that envelope holds. It returns a
// validation error scoped to "type" when nothing is registered for it.
func (s *Service) Format(envelope Envelope) (Format, error) {
	s.mu.RLock()
	importer, ok := s.importers[envelope.Type]
	s.mu.RUnlock()
	if !ok {
		return Format{}, notFoundError(envelope.Type, "importer")
	}
	return importer.Format(envelope.Type), nil
}

// Formats returns the Importer.Format of each type that has an Importer, by the type.
func (s *Service) Formats() map[string]Format {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return lo.MapValues(s.importers, func(i Importer, typ string) Format {
		return i.Format(typ)
	})
}

// importerOf returns the Importer of envelope and its type, which ResolveType finds
// when envelope has none.
func (s *Service) importerOf(envelope Envelope) (Importer, string, error) {
	typ, err := s.ResolveType(envelope)
	if err != nil {
		return nil, "", err
	}
	s.mu.RLock()
	importer, ok := s.importers[typ]
	s.mu.RUnlock()
	if !ok {
		return nil, "", notFoundError(typ, "importer")
	}
	return importer, typ, nil
}

// NameOf returns the name of the record that the import of envelope makes: its name, or
// the extension-stripped base of file when it has none, with no whitespace at the ends.
func NameOf(envelope Envelope, file string) string {
	return lo.CoalesceOrEmpty(
		strings.TrimSpace(envelope.Name),
		strings.TrimSpace(filename.Stem(file)),
	)
}

// Decode routes envelope to its Importer, which decodes and migrates it with no
// transaction, and returns the Write that persists it. The record gets the name of
// NameOf. It returns a validation error scoped to "type" when nothing is registered,
// and to "name" when the envelope is still nameless after the fallback.
func (s *Service) Decode(
	ctx context.Context,
	envelope Envelope,
	file string,
) (Write, error) {
	importer, typ, err := s.importerOf(envelope)
	if err != nil {
		return nil, err
	}
	envelope.Type = typ
	envelope.Name = NameOf(envelope, file)
	if envelope.Name == "" {
		return nil, newFieldError("name", "name must be a non-empty string")
	}
	write, err := importer.Decode(ctx, envelope)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts ImportOptions,
	) (resource.ID, error) {
		opts.Move = nil
		if s.cfg.Moves != nil {
			opts.Move = s.cfg.Moves(envelope, opts)
		}
		id, err := write(ctx, tx, opts)
		if err != nil {
			return resource.ID{}, err
		}
		return id, nil
	}, nil
}

// Lift routes envelope to its Importer, which returns it with the body that an export
// of its record has today (Importer.Lift). It returns a validation error scoped to
// "type" when nothing is registered.
func (s *Service) Lift(ctx context.Context, envelope Envelope) (Envelope, error) {
	importer, _, err := s.importerOf(envelope)
	if err != nil {
		return Envelope{}, err
	}
	return importer.Lift(ctx, envelope)
}

// PlanMove reports whether the import of envelope with opts moves a link that reads
// target, and the path that ServiceConfig.PlanMove returns. It fails as Decode fails
// when nothing claims envelope.
func (s *Service) PlanMove(
	ctx context.Context,
	snap gorp.Snapshot,
	envelope Envelope,
	opts ImportOptions,
	target gorp.Target,
) (path string, moves bool, err error) {
	if s.cfg.PlanMove == nil {
		return "", false, nil
	}
	if _, envelope.Type, err = s.importerOf(envelope); err != nil {
		return "", false, err
	}
	return s.cfg.PlanMove(ctx, snap, envelope, opts, target)
}

// Import decodes envelope as Decode does, with opts.Filename, then persists it on tx
// and returns the ID of the resource.
func (s *Service) Import(
	ctx context.Context,
	tx gorp.Tx,
	envelope Envelope,
	opts ImportOptions,
) (resource.ID, error) {
	write, err := s.Decode(ctx, envelope, opts.Filename)
	if err != nil {
		return resource.ID{}, err
	}
	return write(ctx, tx, opts)
}

// Export routes resource to its Exporter, which reads it from snap, and returns the
// resulting envelope. It returns a validation error scoped to the "type" field when no
// Exporter is registered.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	resource resource.ID,
) (Envelope, error) {
	s.mu.RLock()
	exporter, ok := s.exporters[resource.Type]
	s.mu.RUnlock()
	if !ok {
		return Envelope{}, notFoundError(resource.Type, "exporter")
	}
	env, err := exporter.Export(ctx, snap, resource)
	if err != nil {
		return Envelope{}, errors.Wrap(err, "export resource")
	}
	return env, nil
}
