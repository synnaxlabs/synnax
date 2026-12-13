// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes calculations in a transaction.
type Writer struct {
	svc *Service
	tx  gorp.Tx
	// dispatchKey is stamped onto the broadcasts of the channel edits the writer makes.
	dispatchKey string
	table       *gorp.Table[Key, Calculation]
	indexes     indexes
	channels    *channel.Service
	dispatcher  actions.Dispatcher[Key, Action]
	// allowed is nil when the errors of the writer can name every channel.
	allowed func(resource.ID) bool
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	w.dispatchKey = dispatchKey
	return w
}

// WithAllowed returns a copy of the writer for a subject that can retrieve each record
// that allowed admits. Its errors name no channel that allowed refuses: a cycle through
// one fails with an error wrapping access.ErrDenied, and the hint of an expression that
// does not compile suggests none. A set of the expression with a base fails with an
// error wrapping access.ErrDenied when allowed refuses the calculation or a channel it
// links, whether or not the base matches.
func (w Writer) WithAllowed(allowed func(resource.ID) bool) Writer {
	w.allowed = allowed
	return w
}

func (w Writer) channelWriter() channel.Writer {
	return w.channels.NewWriter(w.tx).WithDispatchKey(w.dispatchKey)
}

// Create creates the calculation and gives it a key when it has none. Its output must
// be a virtual channel that is not an index or a built-in channel, and that no other
// record writes. It returns an error wrapping validate.ErrValidation when the
// calculation is not valid or its output breaks that rule, and an error wrapping
// query.ErrNotFound when the output does not exist. It fails as compile does, and sets
// the data type of the output to the type of the expression. The commit broadcasts a
// create action that holds the stored calculation, and to every reader of the output a
// set of its calculated flag to true.
func (w Writer) Create(ctx context.Context, c *Calculation) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return w.create(ctx, c)
}

// create creates c, which must be valid, as Create does.
func (w Writer) create(ctx context.Context, c *Calculation) error {
	if c.Key == uuid.Nil() {
		c.Key = uuid.New()
	}
	output, err := w.checkOutput(ctx, c.Output)
	if err != nil {
		return err
	}
	if err = w.compile(ctx, output, c, c.Primary != nil); err != nil {
		return err
	}
	if err := w.table.NewCreate().Exclusive().Entry(c).Exec(ctx, w.tx); err != nil {
		return err
	}
	w.svc.moveStamps(w.tx, c.Key)
	w.attach(*c, NewCreateAction(CreatePayload{Calculation: *c}))
	w.svc.announce(w.tx, w.channelWriter(), *c, true)
	return nil
}

// attach attaches acts on c as one batch, with the check of who may receive the batch,
// from c as the batch leaves it.
func (w Writer) attach(c Calculation, acts ...Action) {
	id := w.dispatcher.Attach(w.tx, c.Key, acts...)
	w.svc.checks.Add(w.tx, batchCheck[Key]{
		batch: batchID[Key]{key: c.Key, id: id},
		check: w.svc.Readable(c),
	})
}

// CreateOutput creates c with a new output: a virtual channel with the name, group, and
// description of output, at the root when output has no group, typed by the expression
// of c, with a free index that timestamps it. It sets every other field of output. It
// returns the output, then its index. It returns an error wrapping
// validate.ErrValidation when c names an output or the output is not valid, with the
// path of the field at fault, and fails as Create does.
func (w Writer) CreateOutput(
	ctx context.Context,
	c *Calculation,
	output channel.Channel,
) ([]channel.Channel, error) {
	if c.Output != 0 {
		return nil, validate.PathedError(errors.Wrap(
			validate.ErrValidation,
			"a calculation that makes its output names none",
		), "output")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	output = channel.Channel{
		Name:        output.Name,
		Group:       output.Group,
		Description: output.Description,
		Virtual:     true,
		Leaseholder: node.KeyFree,
	}
	result, err := w.newAnalyzer().AnalyzeExpression(
		ctx,
		output,
		c.Expression,
		compiler.HasDerivative(c.Operations),
	)
	if err != nil {
		return nil, validate.PathedError(err, "expression")
	}
	output.DataType = result.ChanDataType
	created := []channel.Channel{output}
	if err = w.channelWriter().
		CreateMany(ctx, &created, channel.FreeIndex()); err != nil {
		return nil, withoutPosition(err)
	}
	c.Output = created[0].Key()
	if err = w.create(ctx, c); err != nil {
		return nil, err
	}
	return created, nil
}

// withoutPosition returns err, an error of a channel create of one output, without the
// position 0 that starts its path.
func withoutPosition(err error) error {
	pe, ok := errors.AsType[validate.PathError](err)
	if !ok || len(pe.Path) == 0 || pe.Path[0] != "0" {
		return err
	}
	if len(pe.Path) == 1 {
		return pe.Err
	}
	return validate.PathedError(pe.Err, pe.Path[1:]...)
}

// checkOutput returns the channel with key. It fails when the channel does not exist,
// stores its samples, is an index or a built-in channel, or has a record that writes
// it.
func (w Writer) checkOutput(
	ctx context.Context,
	key channel.Key,
) (channel.Channel, error) {
	var ch channel.Channel
	if err := w.channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, w.tx); err != nil {
		return channel.Channel{}, err
	}
	switch {
	case !ch.Virtual:
		return channel.Channel{}, outputError(
			"channel %s stores its samples, so no calculation writes it",
			ch,
		)
	case ch.IsIndex:
		return channel.Channel{}, outputError(
			"channel %s is an index, so no calculation writes it",
			ch,
		)
	case w.channels.IsBuiltin(key):
		return channel.Channel{}, outputError(
			"the Core writes channel %s, so no calculation writes it",
			ch,
		)
	}
	uses, err := w.channels.Uses(ctx, w.tx, []channel.Key{key})
	if err != nil {
		return channel.Channel{}, err
	}
	for _, u := range uses[0] {
		if u.Direction == channel.DirectionWrite {
			return channel.Channel{}, outputError(
				"another record already writes channel %s",
				ch,
			)
		}
	}
	return ch, nil
}

func outputError(format string, ch channel.Channel) error {
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, format, ch.Name),
		"output",
	)
}

// Apply applies the actions to the calculation with the given key. The commit
// broadcasts an action for each field that they changed, with its new value, in place
// of the actions. When the expression or the operations change, the commit also sends
// all the calculation fields of the output on the channel stream to each subject who
// reads the calculation. It returns an error wrapping validate.ErrValidation when an
// action is a create or the result is not valid, an error wrapping query.ErrNotFound
// when no calculation has the key, and an ExpressionChangedError when the base of a
// set of the expression differs from the expression. It fails as compile does, and sets
// the data type of the output to the type of the expression. It returns the actions it
// adds to acts: a set of the reads that the new expression changed, and a set of the
// primary that it picks when that is not the primary that acts leave, or a remove when
// it picks none. A primary that an action sets is named, and the save fails on it as
// compile does, even when it is the stored primary. Otherwise it picks when acts leave
// no primary, one that the new expression no longer reads, or one with no clock beside
// a read with one, and it attaches a Repick when the pick replaces a primary.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var c Calculation
	if err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Calculation](key)).
		Entry(&c).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	if err := w.checkBase(c, acts); err != nil {
		return nil, err
	}
	next, err := Reduce(c, acts...)
	if err != nil {
		return nil, err
	}
	if err = next.Validate(); err != nil {
		return nil, err
	}
	var output channel.Channel
	if err = w.channels.NewRetrieve().
		Where(channel.MatchKeys(next.Output)).
		Entry(&output).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	reduced := next.Primary
	named := next.Primary != nil && slices.ContainsFunc(acts, func(a Action) bool {
		return a.Set != nil && slices.Equal(a.Set.Path, []string{"primary"})
	})
	if err = w.compile(ctx, output, &next, named); err != nil {
		return nil, err
	}
	if err = w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Calculation](c.Key)).
		Change(func(gorp.Context, Calculation) Calculation { return next }).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	if next.Expression != c.Expression {
		w.svc.moveStamps(w.tx, c.Key)
	}
	var computed []Action
	if !slices.Equal(next.Reads, c.Reads) {
		computed = append(computed, NewSetAction(SetPayload{
			Path:  []string{"reads"},
			Value: next.Reads,
		}))
	}
	if !samePrimary(next.Primary, reduced) {
		computed = append(computed, primaryAction(next.Primary))
		if reduced != nil {
			w.svc.repicks.Add(w.tx, Repick{
				Output: next.Output,
				From:   *reduced,
				To:     next.Primary,
			})
		}
	}
	// The broadcast holds the fields that acts changed, then computed, as the sender
	// applies them. The primary that the save picks is in computed, not in changes.
	sent := next
	sent.Primary = reduced
	w.attach(next, slices.Concat(changes(c, sent), computed)...)
	if next.Expression != c.Expression || !sameOperations(next, c) {
		w.svc.announceFields(w.tx, w.channelWriter(), next, true)
	}
	return computed, nil
}

// checkBase returns an error wrapping access.ErrDenied when an action of acts sets the
// expression with a base and the allowed of the writer refuses c or a channel that c
// links. The error comes before the compare, so it tells the subject nothing about the
// expression.
func (w Writer) checkBase(c Calculation, acts []Action) error {
	if w.allowed == nil || !slices.ContainsFunc(acts, func(a Action) bool {
		return a.SetExpression != nil && a.SetExpression.Base != nil
	}) {
		return nil
	}
	if _, refused := w.svc.Denied(c, w.allowed); refused {
		return errors.Wrap(
			access.ErrDenied,
			"the subject cannot retrieve the calculation, so it cannot compare a base "+
				"with its expression",
		)
	}
	return nil
}

// changes returns an action for each editable field that differs between c and next,
// with its value in next. The broadcast carries no value of a state before next, which
// a reader of next may not read.
func changes(c, next Calculation) []Action {
	var acts []Action
	if next.Expression != c.Expression {
		acts = append(acts, NewSetExpressionAction(SetExpressionPayload{
			Expression: next.Expression,
		}))
	}
	if !sameOperations(next, c) {
		acts = append(acts, NewSetAction(SetPayload{
			Path:  []string{"operations"},
			Value: next.Operations,
		}))
	}
	if !samePrimary(next.Primary, c.Primary) {
		acts = append(acts, primaryAction(next.Primary))
	}
	return acts
}

// primaryAction returns the action that sets the primary input of a calculation to
// primary, or that removes it when primary is nil.
func primaryAction(primary *channel.Key) Action {
	if primary == nil {
		return NewRemoveAction(RemovePayload{Key: "primary"})
	}
	return NewSetAction(SetPayload{Path: []string{"primary"}, Value: *primary})
}

func sameOperations(a, b Calculation) bool {
	return slices.Equal(
		ToChannelOperations(a.Operations),
		ToChannelOperations(b.Operations),
	)
}

// compile analyzes c as the calculation that writes output. It returns the analysis
// error when the expression does not compile, and an error wrapping
// validate.ErrValidation when the calculations the expression reads lead back to
// output, or when setPrimary refuses the primary of c, which named marks as the user's.
// It sets the data type of output to the type of the expression, the reads of c to the
// channels the expression reads, and the primary of c as setPrimary does.
func (w Writer) compile(
	ctx context.Context,
	output channel.Channel,
	c *Calculation,
	named bool,
) error {
	analyzer := w.newAnalyzer()
	result, err := analyzer.AnalyzeExpression(
		ctx,
		output,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Reads...,
	)
	if err != nil {
		return validate.PathedError(err, "expression")
	}
	return w.compileAnalyzed(ctx, analyzer, output, c, result, named)
}

// compileAnalyzed compiles c, which result analyzes, as compile does.
func (w Writer) compileAnalyzed(
	ctx context.Context,
	analyzer *compiler.Analyzer,
	output channel.Channel,
	c *Calculation,
	result compiler.AnalysisResult,
	named bool,
) error {
	reads := slices.Concat(result.Deps, resets(c.Operations))
	if err := w.checkCycle(ctx, analyzer, output, reads); err != nil {
		return err
	}
	if output.DataType != result.ChanDataType {
		if err := w.channels.NewWriter(w.tx).
			ChangeDataType(ctx, output.Key(), result.ChanDataType); err != nil {
			return err
		}
		output.DataType = result.ChanDataType
	}
	unclocked, err := w.svc.Unclocked(ctx, w.tx, result.TextOrder)
	if err != nil {
		return err
	}
	if err = w.setPrimary(ctx, c, result, named, unclocked); err != nil {
		return err
	}
	if err = validate.PathedError(compiler.Check(ctx, w.tx, result, compiler.Config{
		ChannelService: w.channels,
		Channel:        output,
		Calculation:    *c,
		Unclocked:      unclocked,
	}), "operations"); err != nil {
		return err
	}
	c.Reads = result.Deps
	return nil
}

// rewrite compiles c, which a heal of a channel path or EditText rewrote in the
// transaction of w, as a save does, stores it with the reads that the compile finds,
// and sends it as a create. When the expression of c does not analyze, c keeps its
// reads, and only the cycle check runs. Any other failure refuses the write with an
// error that names no channel, since the subject of the request may not see the
// channels of c.
func (w Writer) rewrite(ctx context.Context, c Calculation) error {
	var output channel.Channel
	if err := w.channels.NewRetrieve().
		Where(channel.MatchKeys(c.Output)).
		Entry(&output).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.recompile(ctx, output, &c); err != nil {
		return unnamed(err)
	}
	if err := w.table.NewCreate().Entry(&c).Exec(ctx, w.tx); err != nil {
		return err
	}
	w.svc.moveStamps(w.tx, c.Key)
	w.attach(c, NewCreateAction(CreatePayload{Calculation: c}))
	w.svc.announceFields(w.tx, w.channelWriter(), c, true)
	return nil
}

// recompile compiles c, which writes output, for rewrite.
func (w Writer) recompile(
	ctx context.Context,
	output channel.Channel,
	c *Calculation,
) error {
	analyzer := w.newAnalyzer()
	result, err := analyzer.AnalyzeExpression(
		ctx,
		output,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Reads...,
	)
	_, unanalyzed := errors.AsType[*diagnostics.Diagnostics](err)
	switch {
	case unanalyzed:
		reads := slices.Concat(c.Reads, resets(c.Operations))
		return w.checkCycle(ctx, analyzer, output, reads)
	case err != nil:
		return validate.PathedError(err, "expression")
	}
	return w.compileAnalyzed(ctx, analyzer, output, c, result, false)
}

var (
	// errCycle marks the error of calculations that read each other.
	errCycle = errors.New("calculations read each other")
	// errRewriteCycle is the error of a heal after which calculations read each other.
	errRewriteCycle = errors.Wrap(
		validate.ErrValidation,
		"calculations that read the new channel path would read each other",
	)
	// errRewriteCompile is the error of a heal after which a calculation does not
	// compile.
	errRewriteCompile = errors.Wrap(
		validate.ErrValidation,
		"a calculation that reads the new channel path would not compile",
	)
)

// unnamed returns err, an error of recompile, as an error that names no channel. An
// error that names none, such as one of storage or of the context, passes unchanged.
func unnamed(err error) error {
	_, diagnosed := errors.AsType[*diagnostics.Diagnostics](err)
	switch {
	case errors.Is(err, errCycle):
		return errRewriteCycle
	case diagnosed,
		errors.Is(err, validate.ErrValidation),
		errors.Is(err, query.ErrNotFound):
		return errRewriteCompile
	}
	return err
}

// checkCycle returns the error of cycleError when a calculation among the channels with
// keys deps reads output, directly or through other calculations.
func (w Writer) checkCycle(
	ctx context.Context,
	analyzer *compiler.Analyzer,
	output channel.Channel,
	deps channel.Keys,
) error {
	type step struct {
		key  channel.Key
		path channel.Keys
	}
	queue := make([]step, 0, len(deps))
	for _, d := range deps {
		queue = append(queue, step{key: d, path: channel.Keys{output.Key(), d}})
	}
	visited := set.New[channel.Key]()
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if s.key == output.Key() {
			return w.cycleError(ctx, s.path)
		}
		if visited.Contains(s.key) {
			continue
		}
		visited.Add(s.key)
		level, err := w.svc.pendingOf(ctx, w.tx, channel.Keys{s.key})
		if err != nil {
			return err
		}
		for _, p := range level {
			reads, err := calculationReads(ctx, analyzer, p, true)
			if err != nil {
				return err
			}
			for _, r := range reads {
				queue = append(
					queue,
					step{key: r, path: append(slices.Clone(s.path), r)},
				)
			}
		}
	}
	return nil
}

// cycleError returns an error wrapping validate.ErrValidation that names the channels
// of path, a cycle of calculations that read each other. When the allowed of the writer
// refuses a channel of path, the error wraps access.ErrDenied and names no channel.
func (w Writer) cycleError(ctx context.Context, path channel.Keys) error {
	keys := path.Unique()
	if w.allowed != nil && slices.ContainsFunc(keys, func(k channel.Key) bool {
		return !w.allowed(channel.ResourceID(k))
	}) {
		return errors.Wrap(
			access.ErrDenied,
			"the calculations that the expression reads lead back to its output "+
				"through a channel that the subject cannot retrieve",
		)
	}
	var channels []channel.Channel
	if err := w.channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	names := make(map[channel.Key]string, len(channels))
	for _, ch := range channels {
		names[ch.Key()] = ch.Name
	}
	steps := make([]string, len(path))
	for i, k := range path {
		steps[i] = names[k]
	}
	return errors.Mark(validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"the calculations of %s read each other",
		strings.Join(steps, " -> "),
	), "expression"), errCycle)
}

// newAnalyzer returns an analyzer that resolves every channel. When the writer has
// allowed, the analyzer names only a channel that a subject with allowed sees, and
// otherwise none that the expression does not.
func (w Writer) newAnalyzer() *compiler.Analyzer {
	symbols := resolver.New(w.channels, w.tx)
	if w.allowed == nil {
		return w.svc.newAnalyzer(w.tx, symbols, nil)
	}
	symbols = suggesting{
		SymbolResolver: symbols,
		search: resolver.NewSubject(w.channels, w.tx, func(
			context.Context,
		) (func(resource.ID) bool, error) {
			return w.allowed, nil
		}),
	}
	return w.svc.newAnalyzer(w.tx, symbols, nil).WithAllowed(w.allowed)
}

// suggesting resolves as its SymbolResolver does and searches as search does, so a "did
// you mean" hint names only a channel that search finds.
type suggesting struct {
	arc.SymbolResolver
	search arc.SymbolResolver
}

// Search implements arc.SymbolResolver.
func (s suggesting) Search(ctx context.Context, term string) ([]*symbol.Symbol, error) {
	return s.search.Search(ctx, term)
}

// SetReads stores reads, in order and each once, as the reads of c, and broadcasts a
// set of them. It writes nothing when c already holds the same channels.
func (w Writer) SetReads(
	ctx context.Context,
	c Calculation,
	reads []channel.Key,
) error {
	if sameKeys(reads, c.Reads) {
		return nil
	}
	reads = slices.Sorted(slices.Values(lo.Uniq(reads)))
	var next Calculation
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Calculation](c.Key)).
		Change(func(_ gorp.Context, stored Calculation) Calculation {
			stored.Reads = reads
			next = stored
			return stored
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.attach(next, NewSetAction(SetPayload{Path: []string{"reads"}, Value: reads}))
	return nil
}

// Delete deletes the calculations with the given keys. A key with no calculation is not
// an error. The output of each one stays as a channel with no producer, and the commit
// broadcasts to every reader of the output a set of its calculated flag to false.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	var deleted []Calculation
	if err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Calculation](keys...)).
		SkipMissingKeys().
		Entries(&deleted).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.table.NewDelete().
		Where(gorp.MatchKeys[Key, Calculation](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.svc.moveStamps(w.tx, keys...)
	for _, c := range deleted {
		w.svc.announce(w.tx, w.channelWriter(), c, false)
	}
	return nil
}

// sameKeys reports whether a and b hold the same keys, in any order and with any
// repeats, without allocating.
func sameKeys(a, b []channel.Key) bool {
	for _, k := range a {
		if !slices.Contains(b, k) {
			return false
		}
	}
	for _, k := range b {
		if !slices.Contains(a, k) {
			return false
		}
	}
	return true
}
