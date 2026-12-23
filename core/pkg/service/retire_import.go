// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// lastV062 holds the last version of a v0.62 file of each type that can link an index
// channel through a read. The upgrade changes a file of such a version as it changed
// the records of the store. A later version of a type never adds to it.
var lastV062 = map[string]imex.Version{
	string(resource.TypeLineplot):            10,
	string(resource.TypeLog):                 5,
	string(resource.TypeSchematic):           13,
	string(resource.TypeTable):               6,
	string(resource.TypeArc):                 4,
	arcversions.FileType(arc.TypeAutomation): 4,
	arcversions.FileType(arc.TypeModule):     4,
	"http_write":                             4,
	kafka.WriteTaskType:                      0,
	mqtt.EdgeTaskType:                        2,
	mqtt.WriteTaskType:                       2,
}

// indexImport takes the channel links of a v0.62 file off the index channels that the
// upgrade removed.
type indexImport struct {
	ins          alamos.Instrumentation
	framer       *framer.Service
	channels     *channel.Service
	calculations *calculation.Service
	statuses     *status.Service
}

// config returns the config of the import service.
func (i indexImport) config() imex.ServiceConfig {
	return imex.ServiceConfig{Moves: i.moves, PlanMove: i.planMove}
}

// isV062 reports whether env is a file of v0.62 whose links move.
func isV062(env imex.Envelope) bool {
	last, ok := lastV062[env.Type]
	return ok && env.Version <= last
}

// isArc reports whether env is a file of an Arc.
func isArc(env imex.Envelope) bool {
	return env.Type == string(resource.TypeArc) ||
		env.Type == arcversions.FileType(arc.TypeAutomation) ||
		env.Type == arcversions.FileType(arc.TypeModule)
}

// planMove implements imex.ServiceConfig.PlanMove. It plans no move for an Arc, whose
// reads move to nodes and calls and not to a channel.
func (i indexImport) planMove(
	ctx context.Context,
	snap gorp.Snapshot,
	env imex.Envelope,
	opts imex.ImportOptions,
	target gorp.Target,
) (path string, moves bool, err error) {
	if !isV062(env) || isArc(env) || target.Table != string(resource.TypeChannel) {
		return "", false, nil
	}
	key, err := channel.ParseKey(target.Key)
	if err != nil {
		return "", false, err
	}
	clocks, err := channel.RetiredClocks(ctx, snap)
	if err != nil {
		return "", false, err
	}
	clock, ok := clocks[key]
	if !ok {
		return "", false, nil
	}
	body, err := env.Decode[map[string]any]()
	if err != nil || !reads(env.Type, body, key) {
		return "", false, err
	}
	p, err := i.plan(ctx, snap, clock, allowsOf(opts))
	if err != nil || p.stays || p.problem != "" {
		return "", false, err
	}
	return p.path, true, nil
}

// reads reports whether a link of body, the body of a file of type t, reads the samples
// of the channel with key. A plot reads those of its Y axes only, since the import
// clears an X axis that holds a removed index.
func reads(t string, body map[string]any, key channel.Key) bool {
	if t != string(resource.TypeLineplot) {
		return holds(body, key)
	}
	axes, _ := body["channels"].(map[string]any)
	return slices.ContainsFunc([]string{"y1", "y2", "y3", "y4"}, func(a string) bool {
		return holds(axes[a], key)
	})
}

// holds reports whether v, a decoded JSON value, holds key outside the fields that
// write a channel.
func holds(v any, key channel.Key) bool {
	switch v := v.(type) {
	case float64:
		return v == float64(key)
	case []any:
		return slices.ContainsFunc(v, func(e any) bool { return holds(e, key) })
	case map[string]any:
		for field, e := range v {
			if field != "command_channel" && holds(e, key) {
				return true
			}
		}
	}
	return false
}

// allowsOf returns opts.Allows, or a function that accepts nothing when it is nil.
func allowsOf(opts imex.ImportOptions) func(access.Action, resource.ID) bool {
	if opts.Allows != nil {
		return opts.Allows
	}
	return func(access.Action, resource.ID) bool { return false }
}

// moves implements imex.ServiceConfig.Moves. A link that reads the samples of a removed
// index moves to the calculated channel of its times, which the import makes when the
// store has none. A link whose channel the importer may not make, or that has no source
// left, leaves the record, and a warning says so. A link that writes stays.
func (i indexImport) moves(
	env imex.Envelope,
	opts imex.ImportOptions,
) gorp.MoveFunc {
	if !isV062(env) {
		return nil
	}
	return importMove{
		indexImport: i,
		name:        env.Name,
		allows:      allowsOf(opts),
		moved:       make(map[gorp.Target]gorp.Target),
	}.move
}

// importMove is the move of the links of one file.
type importMove struct {
	indexImport
	// name is the name of the imported record.
	name   string
	allows func(access.Action, resource.ID) bool
	// moved holds what move returned for each channel, so that two references share one
	// new channel and one warning.
	moved map[gorp.Target]gorp.Target
}

// move is a gorp.MoveFunc.
func (m importMove) move(
	ctx context.Context,
	tx gorp.Tx,
	tag uint8,
	held []gorp.Target,
) (map[gorp.Target]gorp.Target, error) {
	if direction, ok := channel.DirectionOfTag(tag); !ok ||
		direction != channel.DirectionRead {
		return nil, nil
	}
	clocks, err := channel.RetiredClocks(ctx, tx)
	if err != nil || len(clocks) == 0 {
		return nil, err
	}
	moves := make(map[gorp.Target]gorp.Target)
	for _, from := range held {
		if from.Table != string(resource.TypeChannel) {
			continue
		}
		if to, ok := m.moved[from]; ok {
			moves[from] = to
			continue
		}
		key, err := channel.ParseKey(from.Key)
		if err != nil {
			return nil, err
		}
		clock, ok := clocks[key]
		if !ok {
			continue
		}
		to, ok, err := m.replace(ctx, tx, clock)
		if err != nil {
			return nil, err
		}
		if ok {
			m.moved[from], moves[from] = to, to
		}
	}
	return moves, nil
}

// replace returns what a link to the channel of clock moves to, the zero Target when it
// leaves the record. It returns false for a channel that still has a record.
func (m importMove) replace(
	ctx context.Context,
	tx gorp.Tx,
	clock channel.RetiredClock,
) (gorp.Target, bool, error) {
	p, err := m.plan(ctx, tx, clock, m.allows)
	if err != nil || p.stays {
		return gorp.Target{}, false, err
	}
	if p.key == 0 && p.problem == "" {
		p.key, err = m.calculations.NewWriter(tx).CreateTimeOf(
			ctx,
			p.source,
			channel.Channel{Name: p.place.Name, Group: p.place.Group},
		)
		if errors.Is(err, validate.ErrValidation) {
			p.problem = "The import could not create the channel of its times: " +
				err.Error()
		} else if err != nil {
			return gorp.Target{}, false, err
		}
	}
	if p.problem != "" {
		return gorp.Target{}, true, m.warn(ctx, tx, clock, p.problem)
	}
	return gorp.NewTarget(string(resource.TypeChannel), p.key), true, nil
}

// warn tells a person that the record lost its link to the channel of clock. It logs
// the warning when the importer may not create a status, since the import must not
// fail.
func (m importMove) warn(
	ctx context.Context,
	tx gorp.Tx,
	clock channel.RetiredClock,
	problem string,
) error {
	warning := status.Status[any]{
		Name:    m.name,
		Variant: status.VariantWarning,
		Message: "Imported without a time channel",
		Description: fmt.Sprintf(
			"The file reads the time channel %s, which the upgrade to v0.63 removed, "+
				"since each channel now has its own times. %s",
			m.label(clock),
			problem,
		),
		Time: telem.Now(),
	}
	if !m.allows(access.ActionCreate, status.ResourceID("")) {
		m.ins.L.Warn(
			warning.Message,
			zap.String("name", warning.Name),
			zap.String("description", warning.Description),
		)
		return nil
	}
	return m.statuses.NewWriter(tx).Set(ctx, &warning)
}

// label names the channel of clock by its name, or by its key when the importer may not
// retrieve it. It names no folder, since the reader of a warning may not see it.
func (m importMove) label(clock channel.RetiredClock) string {
	if !m.allows(access.ActionRetrieve, channel.ResourceID(clock.Key)) {
		return fmt.Sprintf("with key %d", clock.Key)
	}
	name := clock.Path[strings.LastIndexByte(clock.Path, channel.PathSeparator)+1:]
	return "`" + name + "`"
}

// importPlan is what an import does with a link that reads a removed index.
type importPlan struct {
	// stays is true when the channel still has a record, so the link stays.
	stays bool
	// key is the channel that the link moves to, or 0 when the import makes one.
	key channel.Key
	// path is the path of the channel that the link moves to, or empty when the
	// importer cannot retrieve a folder on it.
	path string
	// source and place are those of the channel to make.
	source channel.Key
	place  channel.Place
	// problem says why the link leaves the record, and is empty when it moves.
	problem string
}

// plan returns what an import by an importer with allows does with a link that reads
// the channel of clock. It writes nothing.
func (i indexImport) plan(
	ctx context.Context,
	snap gorp.Snapshot,
	clock channel.RetiredClock,
	allows func(access.Action, resource.ID) bool,
) (importPlan, error) {
	stays, err := i.channels.NewRetrieve().
		Where(channel.MatchKeys(clock.Key)).
		Exists(ctx, snap)
	if err != nil || stays {
		return importPlan{stays: stays}, err
	}
	readable := func(id resource.ID) bool {
		return allows(access.ActionRetrieve, id)
	}
	kept, ok, err := i.kept(ctx, snap, clock, readable)
	if err != nil {
		return importPlan{}, err
	}
	if ok {
		path, err := visiblePath(ctx, snap, kept, readable)
		return importPlan{key: kept.Key(), path: path}, err
	}
	ch, err := i.channel(ctx, snap, clock, readable)
	if err != nil {
		return importPlan{}, err
	}
	source, found := ch.Source(nil)
	if !found {
		return importPlan{
			problem: "No channel that had its times is left that the import may read. " +
				"Pick a channel in the imported record.",
		}, nil
	}
	p := importPlan{source: source.Key}
	// A folder that is gone leaves the channel beside its source.
	for _, at := range []string{clock.Path, beside(source.Path, clock.Path)} {
		if p.place, ok, err = i.channels.VacantPlace(ctx, snap, at); err != nil {
			return importPlan{}, err
		}
		if ok {
			break
		}
	}
	made := channel.Channel{Name: p.place.Name, Group: p.place.Group}
	if p.path, err = visiblePath(ctx, snap, made, readable); err != nil {
		return importPlan{}, err
	}
	if !allows(access.ActionCreate, channel.ResourceID(0)) ||
		!allows(access.ActionCreate, calculation.ResourceID(calculation.Key{})) {
		p.problem = "The import needs the right to create channels and calculations " +
			"to make a channel of its times. Import the file again with that right."
	} else if g := p.place.Group; g != nil &&
		!allows(access.ActionUpdate, group.ResourceID(*g)) {
		p.problem = "The import needs the right to change its folder to make a " +
			"channel of its times there. Import the file again with that right."
	}
	return p, nil
}

// visiblePath returns the path of ch, or "" when readable refuses a folder on it.
func visiblePath(
	ctx context.Context,
	snap gorp.Snapshot,
	ch channel.Channel,
	readable func(resource.ID) bool,
) (string, error) {
	paths, err := channel.Paths(ctx, snap, []channel.Channel{ch})
	if err != nil || !paths[0].Visible(readable) {
		return "", err
	}
	return channel.PathTexts(paths)[0], nil
}

// beside returns the path in the folder of path with the name at the end of name.
func beside(path, name string) string {
	folder := path[:strings.LastIndexByte(path, channel.PathSeparator)+1]
	return folder + name[strings.LastIndexByte(name, channel.PathSeparator)+1:]
}

// channel returns the time channel of clock with its users that have a record and that
// readable allows. The newest sample of each user is set when there are several.
func (i indexImport) channel(
	ctx context.Context,
	snap gorp.Snapshot,
	clock channel.RetiredClock,
	readable func(resource.ID) bool,
) (retired.Channel, error) {
	ch := retired.Channel{Key: clock.Key, Path: clock.Path}
	users, paths, err := retrieveReadable(ctx, snap, clock.Users, readable)
	if err != nil {
		return retired.Channel{}, err
	}
	for n, user := range users {
		u := retired.User{Key: user.Key(), Path: paths[n]}
		if len(users) > 1 && !user.Virtual {
			if u.Last, err = lastStamp(ctx, i.ins, i.framer, u.Key); err != nil {
				return retired.Channel{}, err
			}
		}
		ch.Users = append(ch.Users, u)
	}
	return ch, nil
}

// kept returns the calculated channel of the times of a user of clock that readable
// allows: the one at the path of clock, else the one with the lowest key. It returns
// false when there is none.
func (i indexImport) kept(
	ctx context.Context,
	snap gorp.Snapshot,
	clock channel.RetiredClock,
	readable func(resource.ID) bool,
) (channel.Channel, bool, error) {
	users, _, err := retrieveReadable(ctx, snap, clock.Users, readable)
	if err != nil {
		return channel.Channel{}, false, err
	}
	var outputs channel.Keys
	for _, user := range users {
		times, err := i.calculations.TimesOf(ctx, snap, user.Key())
		if err != nil {
			return channel.Channel{}, false, err
		}
		outputs = append(outputs, times...)
	}
	kept, paths, err := retrieveReadable(ctx, snap, outputs, readable)
	if err != nil || len(kept) == 0 {
		return channel.Channel{}, false, err
	}
	n := max(slices.Index(paths, clock.Path), 0)
	return kept[n], true, nil
}

// retrieveReadable returns the channels of keys that have a record and that readable
// allows, in key order, and the path of each.
func retrieveReadable(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
	readable func(resource.ID) bool,
) ([]channel.Channel, []string, error) {
	if len(keys) == 0 {
		return nil, nil, nil
	}
	var channels []channel.Channel
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel]().
		Where(gorp.MatchKeys[channel.Key, *channel.Channel](keys...)).
		SkipMissingKeys(), &channels).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	channels = slices.DeleteFunc(channels, func(c channel.Channel) bool {
		return !readable(channel.ResourceID(c.Key()))
	})
	slices.SortFunc(channels, func(a, b channel.Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
	paths, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, nil, err
	}
	return channels, channel.PathTexts(paths), nil
}
