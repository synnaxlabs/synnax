// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranges

import (
	"context"
	"maps"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sync/errgroup"
)

const (
	rangeRetrievePath = "/api/v1/range/retrieve"
	rangeCreatePath   = "/api/v1/range/create"
	pairRetrievePath  = "/api/v1/range/metadata/retrieve"
	labelRetrievePath = "/api/v1/label/retrieve"
	labelCreatePath   = "/api/v1/label/create"
	colorRetrievePath = "/api/v1/color/retrieve"
	batchPath         = "/api/v1/batch"
	// The endpoints that a batch names.
	rangeDispatch = "/range/dispatch"
	pairCreate    = "/range/metadata/create"
	pairDispatch  = "/range/metadata/dispatch"
	// maxPart is the most bytes of the items in one call, unless one item is larger.
	// The other Core reads calls of up to 4 MiB.
	maxPart = 2 << 20
	maxItem = 4<<20 - 1<<10
	// maxPairs is about the most bytes of metadata here that a pass holds at once.
	maxPairs = 8 << 20
)

// The messages of the routes of the other Core, with the fields that a copy uses.
type (
	retrieveRequest[Where any] struct {
		Where Where `json:"where"`
	}
	ranges struct {
		Ranges []ranger.Range `json:"ranges"`
	}
	labels struct {
		Labels []label.Label `json:"labels"`
	}
	colors struct {
		Colors []color.Named `json:"colors"`
	}
	pairs struct {
		Pairs []metadata.Pair `json:"pairs"`
	}
	pairRetrieveRequest struct {
		Ranges []ranger.Key `json:"ranges"`
	}
	dispatch[K, A any] struct {
		Key     K   `json:"key"`
		Actions []A `json:"actions"`
	}
	request struct {
		Endpoint string `json:"endpoint"`
		Payload  any    `json:"payload"`
	}
	batchRequest struct {
		Requests []request `json:"requests"`
	}
)

// errMoved is returned when another Core answers the link, or the same one after it was
// rebuilt.
var errMoved = errors.New("the Core that answers this link changed")

// edit holds what one range still needs on the other Core.
type edit struct {
	Key      ranger.Key `json:"key"`
	Requests []request  `json:"requests"`
}

// pass sends the current values of the ranges of a batch, with their parents.
type pass struct {
	cfg      Config
	progress *progress
	to       Target
	batch    *batch
	// here holds the ranges of the batch and their ancestors, by key.
	here   map[ranger.Key]ranger.Range
	labels map[label.Key]label.Label
	colors map[color.Key]color.Named
	// The rest holds what the other Core has.
	there       map[ranger.Key]ranger.Range
	labelsThere map[string]label.Key
	colorsThere set.Set[color.Key]
	creates     []ranger.Range
	// created holds the keys of creates.
	created set.Set[ranger.Key]
	updates []ranger.Range
	refused map[ranger.Key]refusal
}

// send makes the other Core of t hold the ranges of b as they are now. It returns those
// that the other Core refuses. After an error, no one knows which it holds.
func send(
	ctx context.Context,
	p *progress,
	t Target,
	b *batch,
) (map[ranger.Key]refusal, error) {
	s := &pass{
		cfg: p.cfg, progress: p, to: t, batch: b,
		here:    make(map[ranger.Key]ranger.Range),
		created: make(set.Set[ranger.Key]),
		refused: make(map[ranger.Key]refusal),
	}
	if err := s.readHere(ctx); err != nil {
		return nil, err
	}
	if len(s.here) == 0 {
		return nil, nil
	}
	if err := s.readThere(ctx); err != nil {
		return nil, err
	}
	s.plan()
	for _, do := range []func(context.Context) error{
		s.createLabels, s.createRanges, s.update,
	} {
		if err := do(ctx); err != nil {
			return nil, err
		}
	}
	return s.refused, nil
}

// readHere reads the ranges of the batch with their ancestors, and their labels.
func (s *pass) readHere(ctx context.Context) error {
	keys := append(s.batch.added.Slice(), s.batch.changed.Slice()...)
	for len(keys) > 0 {
		var found []ranger.Range
		if err := s.cfg.Range.NewRetrieve().
			Where(ranger.MatchKeys(keys...)).
			SkipMissingKeys().
			Entries(&found).
			Exec(ctx, s.cfg.DB); err != nil {
			return err
		}
		for _, r := range found {
			s.here[r.Key] = r
		}
		keys = nil
		for _, r := range found {
			if r.Parent != nil && !lo.HasKey(s.here, *r.Parent) {
				keys = append(keys, *r.Parent)
			}
		}
		keys = lo.Uniq(keys)
	}
	var (
		held []label.Label
		all  = slices.Collect(maps.Values(s.here))
		used = lo.FlatMap(
			all, func(r ranger.Range, _ int) []label.Key { return r.Labels },
		)
	)
	if err := s.cfg.Label.NewRetrieve().
		Where(label.MatchKeys(lo.Uniq(used)...)).
		SkipMissingKeys().
		Entries(&held).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	s.labels = lo.KeyBy(held, func(l label.Label) label.Key { return l.Key })
	return nil
}

// colorKeys returns the named colors of the ranges and the labels here.
func (s *pass) colorKeys() []color.Key {
	keys := make(set.Set[color.Key])
	for _, r := range s.here {
		if r.Color != nil {
			if named, ok := r.Color.Variant.(color.NamedRef); ok {
				keys.Add(named.Key)
			}
		}
	}
	for _, l := range s.labels {
		if named, ok := l.Color.Variant.(color.NamedRef); ok {
			keys.Add(named.Key)
		}
	}
	return keys.Slice()
}

// readThere reads what the other Core has of what the ranges need, all at once. It
// returns errMoved when it is not the target any more.
func (s *pass) readThere(ctx context.Context) error {
	var (
		id          remote.Identity
		foundRanges ranges
		foundLabels labels
		foundColors colors
		names       = lo.MapToSlice(
			s.labels, func(_ label.Key, l label.Label) string { return l.Name },
		)
		colorKeys = s.colorKeys()
		calls     errgroup.Group
	)
	calls.Go(func() (err error) {
		id, err = s.to.Core.Identity(ctx)
		return err
	})
	calls.Go(func() (err error) {
		foundRanges, err = s.to.Core.Send[retrieveRequest[ranger.Where], ranges](
			ctx, rangeRetrievePath, retrieveRequest[ranger.Where]{Where: ranger.Where{
				Key: &filter.Set[ranger.Key]{In: lo.Keys(s.here)},
			}},
		)
		return err
	})
	if len(names) > 0 {
		calls.Go(func() (err error) {
			foundLabels, err = s.to.Core.Send[retrieveRequest[label.Where], labels](
				ctx, labelRetrievePath, retrieveRequest[label.Where]{Where: label.Where{
					Name: &filter.String{In: names},
				}},
			)
			return err
		})
	}
	if len(colorKeys) > 0 {
		calls.Go(func() (err error) {
			foundColors, err = s.to.Core.Send[retrieveRequest[color.Where], colors](
				ctx, colorRetrievePath, retrieveRequest[color.Where]{Where: color.Where{
					Key: &filter.Set[color.Key]{In: colorKeys},
				}},
			)
			return err
		})
	}
	if err := calls.Wait(); err != nil {
		return err
	}
	if id != s.to.Identity {
		return errMoved
	}
	s.keepThere(foundRanges.Ranges, foundLabels.Labels, foundColors.Colors)
	return s.readColors(ctx, colorKeys)
}

// keepThere keeps what the other Core has.
func (s *pass) keepThere(
	ranges []ranger.Range,
	labels []label.Label,
	colors []color.Named,
) {
	s.there = lo.KeyBy(ranges, func(r ranger.Range) ranger.Key { return r.Key })
	s.labelsThere = make(map[string]label.Key, len(labels))
	for _, l := range labels {
		s.labelsThere[l.Name] = l.Key
	}
	s.colorsThere = make(set.Set[color.Key], len(colors))
	for _, c := range colors {
		s.colorsThere.Add(c.Key)
	}
}

// readColors reads the named colors with keys that the other Core does not have.
func (s *pass) readColors(ctx context.Context, keys []color.Key) error {
	var found []color.Named
	if err := s.cfg.Color.NewRetrieve().
		Where(color.MatchKeys(lo.Reject(keys, func(key color.Key, _ int) bool {
			return s.colorsThere.Contains(key)
		})...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	s.colors = lo.KeyBy(found, func(c color.Named) color.Key { return c.Key })
	return nil
}

// colorOf returns ref as the other Core can hold it: a named color that it does not
// have becomes its light value.
func (s *pass) colorOf(ref color.Ref) color.Ref {
	named, ok := ref.Variant.(color.NamedRef)
	if !ok || s.colorsThere.Contains(named.Key) {
		return ref
	}
	return color.Ref{Variant: color.FixedRef{Value: s.colors[named.Key].Light}}
}

// plan decides what to create and what to change. A range that a person deleted there
// gets neither, nor does one that the other Core has from elsewhere.
func (s *pass) plan() {
	added, changed := s.batch.added.Slice(), s.batch.changed.Slice()
	for _, key := range slices.Concat(added, changed) {
		r, isHere := s.here[key]
		if !isHere || r.Origin != nil {
			continue
		}
		held, isThere := s.there[key]
		switch {
		case s.isCopy(key):
			if held.Parent != nil || r.Parent != nil && !s.place(*r.Parent) {
				r.Parent = held.Parent
			}
			s.updates = append(s.updates, r)
		case !isThere && s.batch.added.Contains(key) && !s.created.Contains(key):
			s.create(r)
		}
	}
	s.progress.hold(s.batch, lo.Filter(
		slices.Collect(maps.Values(s.here)),
		func(r ranger.Range, _ int) bool { return s.isCopy(r.Key) },
	)...)
}

// isCopy reports whether the other Core has the range with key from this Core.
func (s *pass) isCopy(key ranger.Key) bool {
	held, ok := s.there[key]
	return ok && held.Origin != nil && *held.Origin == s.cfg.ClusterKey
}

// place reports whether the other Core has the range with key once creates are made. It
// adds a parent that the copy has not sent yet to them.
func (s *pass) place(key ranger.Key) bool {
	if lo.HasKey(s.there, key) || s.created.Contains(key) {
		return true
	}
	r, ok := s.here[key]
	if !ok || r.Origin != nil || !s.progress.isUnsent(s.batch, r) {
		return false
	}
	s.create(r)
	return true
}

// create adds r to the creates, after its parent.
func (s *pass) create(r ranger.Range) {
	s.created.Add(r.Key)
	if r.Parent != nil && !s.place(*r.Parent) {
		r.Parent = nil
	}
	s.creates = append(s.creates, r)
}

// refuse keeps err for the range with key, which the pass then leaves out.
func (s *pass) refuse(key ranger.Key, err error) {
	s.refused[key] = refusal{name: s.here[key].Name, reason: err.Error()}
	isIt := func(r ranger.Range, _ int) bool { return r.Key == key }
	s.creates = lo.Reject(s.creates, isIt)
	s.updates = lo.Reject(s.updates, isIt)
}

// createLabels creates the labels that the other Core does not have.
func (s *pass) createLabels(ctx context.Context) error {
	sent := slices.Concat(s.creates, s.updates)
	missing := make(map[string]label.Label)
	for _, r := range sent {
		for _, key := range r.Labels {
			l, ok := s.labels[key]
			if ok && !lo.HasKey(s.labelsThere, l.Name) {
				l.Color = s.colorOf(l.Color)
				missing[l.Name] = label.Label{
					Key: uuid.New(), Name: l.Name, Color: l.Color,
				}
			}
		}
	}
	return inParts(lo.Values(missing), func(part []label.Label) error {
		if _, err := s.to.Core.Send[labels, labels](
			ctx, labelCreatePath, labels{Labels: part},
		); err != nil {
			return err
		}
		for _, l := range part {
			s.labelsThere[l.Name] = l.Key
		}
		return nil
	}, func(l label.Label, err error) {
		for _, r := range sent {
			if slices.ContainsFunc(r.Labels, func(key label.Key) bool {
				return s.labels[key].Name == l.Name
			}) {
				s.refuse(r.Key, errors.Wrapf(err, "its label %s", l.Name))
			}
		}
	})
}

// valuesOf returns r with the labels, the color, and the origin that it has there.
func (s *pass) valuesOf(r ranger.Range) ranger.Range {
	r.Labels = lo.FilterMap(r.Labels, func(key label.Key, _ int) (label.Key, bool) {
		there, ok := s.labelsThere[s.labels[key].Name]
		return there, ok
	})
	if r.Color != nil {
		r.Color = new(s.colorOf(*r.Color))
	}
	r.Configuration, r.Origin = nil, &s.cfg.ClusterKey
	return r
}

// parentOf returns the parent of r, or nil when the other Core refused to make it.
func (s *pass) parentOf(r ranger.Range) *ranger.Key {
	if r.Parent != nil && lo.HasKey(s.refused, *r.Parent) &&
		!lo.HasKey(s.there, *r.Parent) {
		return nil
	}
	return r.Parent
}

func (s *pass) createRanges(ctx context.Context) error {
	made := lo.Map(s.creates, func(r ranger.Range, _ int) ranger.Range {
		return s.valuesOf(r)
	})
	return inParts(made, func(part []ranger.Range) error {
		// The parts go in order, so a refused parent is known before its children go.
		for i, r := range part {
			part[i].Parent = s.parentOf(r)
		}
		if _, err := s.to.Core.Send[ranges, ranges](
			ctx, rangeCreatePath, ranges{Ranges: part},
		); err != nil {
			return err
		}
		s.progress.hold(s.batch, part...)
		return nil
	}, func(r ranger.Range, err error) { s.refuse(r.Key, err) })
}

// update sends the pairs of the new ranges, and what differs in the others. It holds
// the pairs of a few ranges at a time when they are large.
func (s *pass) update(ctx context.Context) error {
	var (
		part   []ranger.Range
		size   int
		held   = make(map[ranger.Key][]metadata.Pair)
		reader = s.cfg.Pair.NewReader(s.cfg.DB)
	)
	for _, r := range slices.Concat(s.creates, s.updates) {
		found, err := reader.List(ctx, r.Key)
		if err != nil {
			return err
		}
		part, held[r.Key] = append(part, r), found
		for _, p := range found {
			size += len(p.Key) + len(p.Value)
		}
		if size < maxPairs {
			continue
		}
		if err = s.updatePart(ctx, part, held); err != nil {
			return err
		}
		part, size = nil, 0
		clear(held)
	}
	return s.updatePart(ctx, part, held)
}

// valuesThere returns the values there of the pairs of the ranges with keys, by the
// keys of the pairs.
func (s *pass) valuesThere(
	ctx context.Context,
	keys []ranger.Key,
) (map[string]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	res, err := s.to.Core.Send[pairRetrieveRequest, pairs](
		ctx, pairRetrievePath, pairRetrieveRequest{Ranges: keys},
	)
	if err != nil {
		return nil, err
	}
	return lo.SliceToMap(res.Pairs, func(p metadata.Pair) (string, string) {
		return p.GorpKey(), p.Value
	}), nil
}

// updatePart updates the ranges of part. held holds their pairs here.
func (s *pass) updatePart(
	ctx context.Context,
	part []ranger.Range,
	held map[ranger.Key][]metadata.Pair,
) error {
	var ask []ranger.Key
	for _, r := range part {
		if lo.HasKey(s.there, r.Key) && len(held[r.Key]) > 0 {
			ask = append(ask, r.Key)
		}
	}
	values, err := s.valuesThere(ctx, ask)
	if err != nil {
		return err
	}
	edits := lo.Map(part, func(r ranger.Range, _ int) edit {
		requests := pairRequests(held[r.Key], values)
		if there, ok := s.there[r.Key]; ok {
			r.Parent = s.parentOf(r)
			requests = append(rangeRequests(s.valuesOf(r), there), requests...)
		}
		return edit{Key: r.Key, Requests: requests}
	})
	edits = lo.Filter(edits, func(e edit, _ int) bool { return len(e.Requests) > 0 })
	return inParts(edits, func(part []edit) error {
		_, err := s.to.Core.Send[batchRequest, struct{}](
			ctx, batchPath, batchRequest{Requests: lo.FlatMap(
				part, func(e edit, _ int) []request { return e.Requests },
			)},
		)
		return err
	}, func(e edit, err error) { s.refuse(e.Key, err) })
}

// pairRequests returns the requests that make the other Core hold own. there holds the
// values of its pairs by their keys.
func pairRequests(own []metadata.Pair, there map[string]string) []request {
	var (
		requests []request
		missing  []metadata.Pair
	)
	for _, p := range own {
		value, ok := there[p.GorpKey()]
		if !ok {
			missing = append(missing, p)
		} else if value != p.Value {
			requests = append(requests, request{
				Endpoint: pairDispatch,
				Payload: dispatch[string, metadata.Action]{
					Key: p.GorpKey(),
					Actions: []metadata.Action{
						metadata.NewSetAction(metadata.SetPayload{
							Path: []string{"value"}, Value: p.Value,
						}),
					},
				},
			})
		}
	}
	if len(missing) > 0 {
		requests = append(
			requests, request{Endpoint: pairCreate, Payload: pairs{Pairs: missing}},
		)
	}
	return requests
}

// rangeRequests returns the requests that give there the values of r. Labels are only
// added.
func rangeRequests(r, there ranger.Range) []request {
	var acts []ranger.Action
	set := func(field string, value any) {
		acts = append(acts, ranger.NewSetAction(ranger.SetPayload{
			Path: []string{field}, Value: value,
		}))
	}
	if r.Name != there.Name {
		set("name", r.Name)
	}
	if r.TimeRange != there.TimeRange {
		set("time_range", r.TimeRange)
	}
	if r.Color != nil && (there.Color == nil || *r.Color != *there.Color) {
		set("color", r.Color)
	}
	if r.Color == nil && there.Color != nil {
		acts = append(acts, ranger.NewRemoveAction(ranger.RemovePayload{
			Path: []string{}, Key: "color",
		}))
	}
	if r.Parent != nil && there.Parent == nil {
		set("parent", r.Parent)
	}
	for _, key := range lo.Without(r.Labels, there.Labels...) {
		acts = append(acts, ranger.NewInsertAction(ranger.InsertPayload{
			Path: []string{"labels"}, Value: key,
		}))
	}
	if len(acts) == 0 {
		return nil
	}
	return []request{{
		Endpoint: rangeDispatch,
		Payload:  dispatch[ranger.Key, ranger.Action]{Key: r.Key, Actions: acts},
	}}
}

// inParts sends items in as few calls as their size allows. When the other Core refuses
// a call, inParts sends each half on its own, down to the items at fault, which go to
// refused.
func inParts[T any](
	items []T,
	send func([]T) error,
	refused func(T, error),
) error {
	var (
		part []T
		size int
	)
	for _, item := range items {
		encoded, err := json.Codec.Encode(item)
		if err != nil {
			return err
		}
		if len(encoded) > maxItem {
			refused(item, errors.Wrap(
				validate.ErrValidation, "it is larger than 4 MiB with its metadata",
			))
			continue
		}
		if size += len(encoded); size > maxPart && len(part) > 0 {
			if err = halve(part, send, refused); err != nil {
				return err
			}
			part, size = nil, len(encoded)
		}
		part = append(part, item)
	}
	return halve(part, send, refused)
}

func halve[T any](
	items []T,
	send func([]T) error,
	refused func(T, error),
) error {
	if len(items) == 0 {
		return nil
	}
	err := send(items)
	if err == nil || !errors.IsAny(err, validate.ErrValidation, query.ErrNotFound) {
		return err
	}
	if len(items) == 1 {
		refused(items[0], err)
		return nil
	}
	middle := len(items) / 2
	if err = halve(items[:middle], send, refused); err != nil {
		return err
	}
	return halve(items[middle:], send, refused)
}
