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
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// newTimeNameMigration returns the migration that reports each place where an Arc or a
// calculation uses a time channel that a v0.62 Core gave a calculated channel, which
// calculation.Service.ClockMigration removes: a name in text, or a graph node input. It
// changes no Arc and no calculation, and writes a warning status for each place, with
// what a person can write there instead. It runs before newPathMigration, while text
// still holds the bare names.
func newTimeNameMigration(arcs *arc.Service, statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_calculation_time_names",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			p, err := newTimeNamePass(ctx, tx)
			if err != nil || p == nil {
				return err
			}
			p.service, p.statuses = arcs, statuses.NewWriter(tx)
			if err := p.arcs(ctx, tx); err != nil {
				return err
			}
			return p.calculations(ctx)
		},
	)
}

// oldTime is the time channel that a v0.62 Core gave one or more calculated channels.
type oldTime struct {
	name string
	// outputs are the calculated channels that it timed.
	outputs []channel.Key
	// clock holds the same samples, or is zero when no channel does.
	clock channel.Key
	// why is the reason that no text moves to clock, or empty when text can.
	why string
}

// timeNamePass is the old time channels, and how stored text reads each channel name.
type timeNamePass struct {
	service  *arc.Service
	statuses status.Writer
	// old holds each old time channel by its key.
	old   map[channel.Key]*oldTime
	calcs []calculation.Calculation
	// channels and calculated hold each channel, and the calculation of each output.
	channels   map[channel.Key]channel.Channel
	calculated map[channel.Key]calculation.Calculation
	// paths binds each name as the text does, with the path of each channel in a
	// folder.
	paths *channelv1.Renames
	// renames gives each old time channel the name to write for it.
	renames *channelv1.Renames
	// oldNames holds the old names of renamed channels that the text of each resource
	// still has (channelv1.StagedOldNames).
	oldNames map[resource.ID]set.Set[string]
}

// newTimeNamePass returns the pass over the channels and calculations of tx, or nil
// when tx holds no old time channel.
func newTimeNamePass(ctx context.Context, tx gorp.Tx) (*timeNamePass, error) {
	p := &timeNamePass{old: make(map[channel.Key]*oldTime)}
	if err := gorp.BindValues(gorp.NewRetrieve[calculation.Key, *calculation.Calculation](), &p.calcs).
		Exec(ctx, tx); err != nil ||
		len(p.calcs) == 0 {
		return nil, err
	}
	var channels []channel.Channel
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	p.channels = lo.KeyBy(channels, channel.Channel.Key)
	p.calculated = lo.KeyBy(p.calcs, func(c calculation.Calculation) channel.Key {
		return c.Output
	})
	p.findOld()
	if len(p.old) == 0 {
		return nil, nil
	}
	var err error
	if p.oldNames, err = channelv1.StagedOldNames(tx); err != nil {
		return nil, err
	}
	if p.paths, err = channel.PathRename(ctx, tx, channels); err != nil {
		return nil, err
	}
	for _, o := range p.old {
		if err = p.findClock(ctx, o); err != nil {
			return nil, err
		}
	}
	texts := make(map[channel.Key]channelv1.TextChannel, len(channels))
	for _, c := range channels {
		texts[c.Key()] = channelv1.TextChannel{Name: c.Name, DataType: c.DataType}
	}
	p.renames = channelv1.PathRename(texts, lo.MapValues(p.old, p.written))
	return p, nil
}

// findOld fills p.old with each virtual index that times the output of a calculation.
func (p *timeNamePass) findOld() {
	for _, c := range p.calcs {
		out, ok := p.channels[c.Output]
		if !ok || out.IsIndex || out.LocalIndex == 0 {
			continue
		}
		index, ok := p.channels[out.Index()]
		if !ok || !index.Virtual || !index.IsIndex {
			continue
		}
		if p.old[index.Key()] == nil {
			p.old[index.Key()] = &oldTime{name: index.Name}
		}
		o := p.old[index.Key()]
		o.outputs = append(o.outputs, c.Output)
	}
	for _, ch := range p.channels {
		o, ok := p.old[ch.Index()]
		if _, calculated := p.calculated[ch.Key()]; !ok || calculated || ch.IsIndex {
			continue
		}
		o.why = fmt.Sprintf("the channel also times %q, which no calculation writes",
			ch.Name)
	}
}

// findClock sets the clock of o, or the reason that text cannot use one.
func (p *timeNamePass) findClock(ctx context.Context, o *oldTime) error {
	if o.why != "" {
		return nil
	}
	for i, output := range o.outputs {
		clock, why, err := p.clockOf(ctx, output, make(set.Set[channel.Key]))
		if err != nil {
			return err
		}
		if why == "" && i > 0 && clock != o.clock {
			why = "it timed calculations with different clocks"
		}
		if why != "" {
			o.clock, o.why = 0, why
			return nil
		}
		o.clock = clock
	}
	name := p.channels[o.clock].Name
	if bound, ok := p.paths.Bound(name); !ok || bound != o.clock {
		o.why = fmt.Sprintf("the name of its clock, %q, reads another channel", name)
	}
	return nil
}

// clockOf returns the index of the stored channel whose samples the calculation of
// output maps one to one: the calculation has no operation and reads one channel, which
// is that channel or the output of another such calculation. It returns the reason when
// there is none. seen holds the outputs on the way to output.
func (p *timeNamePass) clockOf(
	ctx context.Context,
	output channel.Key,
	seen set.Set[channel.Key],
) (channel.Key, string, error) {
	c, name := p.calculated[output], p.channels[output].Name
	if seen.Contains(output) {
		return 0, fmt.Sprintf("calculated channel %q reads itself", name), nil
	}
	seen.Add(output)
	if len(c.Operations) > 0 {
		return 0, fmt.Sprintf("calculated channel %q has an operation, so its "+
			"samples can have other times than its input", name), nil
	}
	if len(p.oldNames[channel.ResourceID(output)]) > 0 {
		return 0, fmt.Sprintf("the expression of calculated channel %q names a "+
			"renamed channel", name), nil
	}
	reads, _, analyzed, err := p.rewriter(resource.ID{}, stl.NewSymbols(), p.paths).
		Channels(ctx, channelv1.Source{
			Text: c.Expression,
			Form: channelv1.FormCalculation,
		})
	if err != nil {
		return 0, "", err
	}
	if !analyzed {
		return 0, fmt.Sprintf("the expression of calculated channel %q does not "+
			"compile", name), nil
	}
	if len(reads) != 1 {
		return 0, fmt.Sprintf("calculated channel %q reads %d channels, not one",
			name, len(reads)), nil
	}
	if _, calculated := p.calculated[reads[0]]; calculated {
		return p.clockOf(ctx, reads[0], seen)
	}
	in := p.channels[reads[0]]
	if in.Virtual || in.Index() == 0 {
		return 0, fmt.Sprintf("the input of calculated channel %q is not stored",
			name), nil
	}
	return in.Index(), "", nil
}

// unchanged is why a holder whose text could move to the clock keeps its text.
const unchanged = "the upgrade changes no text"

// written returns the name that text gets in place of the old time channel o: its own
// name, so that a rewrite finds each place and changes none.
func (*timeNamePass) written(o *oldTime, _ channel.Key) string { return o.name }

// rewriter returns the rewriter of the text of holder with renames, which reads ambient
// with no import.
func (p *timeNamePass) rewriter(
	holder resource.ID,
	ambient []*symbol.Symbol,
	renames *channelv1.Renames,
) channelv1.Rewriter {
	return channelv1.Rewriter{
		Renames:  renames,
		Ambient:  ambient,
		OldNames: p.oldNames[holder],
	}
}

// timePlace is one place that holds an old time channel.
type timePlace struct {
	old *oldTime
	// at says where the place is, such as "at line 2, column 5".
	at string
}

// places returns each reference to an old time channel in src, a text that res rewrote.
func (p *timeNamePass) places(src channelv1.Source, res channelv1.Result) []timePlace {
	var out []timePlace
	for _, r := range res.References {
		key, _ := p.renames.Bound(r.Name)
		o, ok := p.old[key]
		if !ok || res.Parsed && (!r.Bound || r.Binding != symbol.KindChannel) {
			continue
		}
		at := fmt.Sprintf("at line %d, column %d", r.Line, r.Column+1)
		if src.Function != "" {
			at += fmt.Sprintf(" of function %q", src.Function)
		}
		out = append(out, timePlace{old: o, at: at})
	}
	return out
}

// refused returns why the text that res rewrote, of holder, cannot move the names of
// places, or empty when it can.
func (p *timeNamePass) refused(
	holder resource.ID,
	res channelv1.Result,
	places []timePlace,
) string {
	if !res.Parsed {
		return "the text does not compile"
	}
	for _, pl := range places {
		if pl.old.why != "" {
			return pl.old.why
		}
		if p.oldNames[holder].Contains(p.written(pl.old, 0)) {
			return "the text also names a renamed channel"
		}
	}
	for _, r := range res.References {
		key, _ := p.renames.Bound(r.Name)
		if _, ok := p.old[key]; ok && r.Kept {
			return "the upgrade could not write the new name at each place"
		}
	}
	return ""
}

// arcs reports the old time channels of each Arc.
func (p *timeNamePass) arcs(ctx context.Context, tx gorp.Tx) error {
	arcs, err := storedArcs(ctx, tx)
	if err != nil {
		return err
	}
	for _, a := range arcs {
		if err := p.arc(ctx, tx, a); err != nil {
			return err
		}
	}
	return nil
}

// arc reports every old time channel in the texts and node inputs of a.
func (p *timeNamePass) arc(ctx context.Context, tx gorp.Tx, a arc.Arc) error {
	b, id := a.Base(), a.ResourceID()
	rw := p.rewriter(id, storedArcSymbols(), p.renames)
	srcs := arc.Texts(a.Type(), b.Source)
	results, err := rw.RewriteAll(ctx, srcs)
	if err != nil {
		return err
	}
	var (
		places []timePlace
		why    string
	)
	for i, res := range results {
		found := p.places(srcs[i], res)
		places = append(places, found...)
		if why == "" && len(found) > 0 {
			why = p.refused(id, res, found)
		}
	}
	inputs := p.service.NodeInputs(b.Source)
	for _, in := range inputs {
		o, ok := p.old[in.Channel]
		if !ok {
			continue
		}
		places = append(places, timePlace{
			old: o,
			at:  fmt.Sprintf("in input %q of a node of type %q", in.Param, in.Type),
		})
		if why == "" {
			why = o.why
		}
	}
	if len(places) == 0 {
		return nil
	}
	if why == "" {
		if why, err = p.beside(ctx, rw, a.Type(), srcs, inputs); err != nil {
			return err
		}
	}
	if why == "" {
		why = unchanged
	}
	starts, err := p.service.AutoStarts(ctx, tx, b.Key)
	if err != nil {
		return err
	}
	return p.report(ctx, "Arc", b.Name, places, why, starts)
}

// beside returns why an Arc of type t with srcs and inputs would act in another way on
// a clock than on an old time channel, or empty when it would not. A v0.62 Core sent a
// calculated channel and its time channel in one frame, and the clock comes first, so
// an Arc that starts on the clock reads the last value of the calculated channel.
func (p *timeNamePass) beside(
	ctx context.Context,
	rw channelv1.Rewriter,
	t arc.Type,
	srcs []channelv1.Source,
	inputs []arc.NodeInput,
) (string, error) {
	if t == arc.TypeModule {
		return "an Arc that imports the module can also read a calculated channel", nil
	}
	var reads, writes []channel.Key
	for _, src := range srcs {
		r, w, analyzed, err := rw.Channels(ctx, src)
		if err != nil {
			return "", err
		}
		if !analyzed {
			return "the text does not compile, or it imports a module", nil
		}
		reads, writes = append(reads, r...), append(writes, w...)
	}
	for _, in := range inputs {
		if in.Writes {
			writes = append(writes, in.Channel)
		} else {
			reads = append(reads, in.Channel)
		}
	}
	for _, k := range writes {
		if o, ok := p.old[k]; ok {
			return fmt.Sprintf("the Arc writes to %q", o.name), nil
		}
	}
	for _, k := range reads {
		if _, ok := p.calculated[k]; ok {
			return fmt.Sprintf("the Arc also reads calculated channel %q, whose "+
				"value comes after its clock", p.channels[k].Name), nil
		}
	}
	return "", nil
}

// calculations reports the old time channels in the expression of each calculation.
func (p *timeNamePass) calculations(ctx context.Context) error {
	for _, c := range p.calcs {
		id := channel.ResourceID(c.Output)
		src := channelv1.Source{Text: c.Expression, Form: channelv1.FormCalculation}
		res, err := p.rewriter(id, stl.NewSymbols(), p.renames).Rewrite(ctx, src)
		if err != nil {
			return err
		}
		places := p.places(src, res)
		if len(places) == 0 {
			continue
		}
		why := p.refused(id, res, places)
		if why == "" {
			why = unchanged
		}
		name := p.channels[c.Output].Name
		if err := p.report(
			ctx,
			"calculated channel",
			name,
			places,
			why,
			nil,
		); err != nil {
			return err
		}
	}
	return nil
}

// report writes a warning status for each of places, in the noun named holder. why is
// the reason that holder keeps them, and starts names each task that starts it by
// itself.
func (p *timeNamePass) report(
	ctx context.Context,
	noun, holder string,
	places []timePlace,
	why string,
	starts []string,
) error {
	started := ""
	if len(starts) > 0 {
		started = " These tasks start it without a person: " + quoted(starts) + "."
	}
	for _, pl := range places {
		outputs := lo.Map(pl.old.outputs, func(k channel.Key, _ int) string {
			return p.path(k)
		})
		instead := "To act on each new value, use " + quoted(outputs) + "."
		if pl.old.clock != 0 {
			instead += " To act on each sample of the input, use " +
				quoted([]string{p.path(pl.old.clock)}) + "."
		}
		if err := p.statuses.Set(ctx, &status.Status[any]{
			Name:    holder,
			Variant: status.VariantWarning,
			Message: "Kept a deleted time channel",
			Description: fmt.Sprintf(
				"%s %q uses `%s` %s. An earlier version wrote the times of %s to that "+
					"channel, and the upgrade retired it. The upgrade changed nothing "+
					"in %s %q, because %s. Until you change it, it does not compile, "+
					"or it gets no data.%s %s",
				capitalized(noun),
				holder,
				pl.old.name,
				pl.at,
				quoted(outputs),
				noun,
				holder,
				why,
				started,
				instead,
			),
			Time: telem.Now(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// path returns the name by which text reads the channel with key after the upgrade.
func (p *timeNamePass) path(key channel.Key) string {
	if path, folded := p.paths.Path(key); folded {
		return path
	}
	return p.channels[key].Name
}

// quoted returns names as code, sorted and separated by commas.
func quoted(names []string) string {
	names = slices.Sorted(slices.Values(names))
	return "`" + strings.Join(names, "`, `") + "`"
}

// capitalized returns noun with an upper case first letter.
func capitalized(noun string) string { return strings.ToUpper(noun[:1]) + noun[1:] }
