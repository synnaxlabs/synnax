// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// ErrNoText is the error that ToText returns for a graph with no text form.
var ErrNoText = errors.New("graph has no text form")

// ToText returns Arc text whose program, compiled against root, writes the values that
// the program of g writes. nodes holds the nodes of the program of g, which give the
// types of its comparisons. root must resolve the channels that the nodes of g name.
// The text leaves out each node with no edges that reads a channel, holds a constant,
// or writes a channel. A constant that an edge carries into a param other than the
// trigger becomes a value of that param, a comparison of a constant with a node turns
// around, and a comparison and a not become calls of functions that the text declares,
// so the programs then differ. The Driver starts no graph with a comparison, and it
// starts the text. ToText returns an error that wraps ErrNoText and names each node and
// function with no text form. It returns a lookup error of root that is not about a
// missing symbol as it is.
func ToText(
	ctx context.Context,
	g Graph,
	nodes ir.Nodes,
	root *symbol.Symbol,
) (string, error) {
	w := textWriter{
		ctx:     ctx,
		g:       g,
		typed:   nodes,
		root:    root,
		nodes:   make(map[string]*textNode, len(g.Nodes)),
		imports: make(set.Set[string]),
		helpers: make(set.Set[string]),
	}
	w.resolveNodes()
	w.resolveFunctions()
	w.checkEdges()
	if len(w.problems) == 0 {
		w.writeFlows()
	}
	if w.err != nil {
		return "", w.err
	}
	if len(w.problems) > 0 {
		return "", errors.Wrap(ErrNoText, strings.Join(w.problems, "; "))
	}
	var b strings.Builder
	if len(w.imports) > 0 {
		mods := w.imports.Slice()
		slices.Sort(mods)
		b.WriteString("import ( " + strings.Join(mods, " ") + " )\n\n")
	}
	for _, f := range w.functions {
		b.WriteString(f)
		b.WriteString("\n\n")
	}
	for _, f := range w.flows {
		b.WriteString(f)
		b.WriteString("\n")
	}
	return b.String(), nil
}

// inert reports whether a node of type typ with no edges does nothing: it reads a
// channel, holds a constant, or writes a value it never gets.
func inert(typ string) bool {
	return typ == "on" || typ == "constant" || typ == "write"
}

// textNode is a node of the graph with the function it instantiates.
type textNode struct {
	key    string
	inputs map[string]any
	sym    *symbol.Symbol
	// name is the name that instantiates the function in text.
	name string
	// compares is the comparison that the function name in text does, or empty.
	compares string
	in       []Edge
	out      []Edge
}

// title returns the name of the function of n for a message.
func (n *textNode) title() string { return cmp.Or(n.compares, n.name) }

type textWriter struct {
	ctx context.Context
	g   Graph
	// typed holds the nodes of the program of g.
	typed     ir.Nodes
	root      *symbol.Symbol
	nodes     map[string]*textNode
	imports   set.Set[string]
	helpers   set.Set[string]
	functions []string
	flows     []string
	problems  []string
	// err is the first lookup error that is not about a missing symbol.
	err error
}

// resolve returns the function that a node of type typ instantiates. A function of the
// graph hides one of root, as it does in analysis.
func (w *textWriter) resolve(typ string) (*symbol.Symbol, error) {
	for _, fn := range w.g.Functions {
		if fn.Key == typ {
			return &symbol.Symbol{
				Name: fn.Key,
				Kind: symbol.KindFunction,
				Type: fn.Type(),
			}, nil
		}
	}
	return resolveQualified(w.ctx, w.root, typ)
}

func (w *textWriter) failf(format string, args ...any) {
	w.problems = append(w.problems, fmt.Sprintf(format, args...))
}

// lookupFailed records err, from a lookup for the node key, as a problem when the
// symbol is missing, and as the error of ToText otherwise.
func (w *textWriter) lookupFailed(err error, key string) {
	if missing(err) {
		w.failf("node %s: %v", key, err)
	} else if w.err == nil {
		w.err = err
	}
}

func missing(err error) bool {
	_, undefined := errors.AsType[*symbol.UndefinedSymbolError](err)
	return undefined || errors.Is(err, query.ErrNotFound)
}

func (w *textWriter) resolveNodes() {
	var (
		negations []string
		compares  bool
	)
	for _, n := range w.g.Nodes {
		inputs := w.g.Inputs[n.Key]
		typ, _ := inputs["type"].(string)
		if typ == "" {
			w.failf("node %s has no function type", n.Key)
			continue
		}
		sym, err := w.resolve(typ)
		if err != nil {
			w.lookupFailed(err, n.Key)
			continue
		}
		if sym.Deprecated != nil {
			sym = sym.Deprecated
		}
		tn := &textNode{key: n.Key, inputs: maps.Clone(inputs), sym: sym, name: typ}
		if sym.Parent != nil && sym.Parent.Kind == symbol.KindModule {
			tn.name = sym.QualifiedName()
			w.imports.Add(sym.Parent.Name)
		}
		if h, ok := logicHelpers[typ]; ok && !w.isFunction(typ) {
			tn.name = w.helper(typ, h)
			negations = append(negations, n.Key)
		}
		if _, ok := turned[typ]; ok && !w.isFunction(typ) {
			compares = true
		}
		// A graph holds the value as a float64. The Core refuses it and the Driver
		// takes it, so text would start on the Core where the graph does not.
		if tn.name == "control.set_authority" {
			w.failf(
				"node %s (%s) does not start on the Core in a graph, but would as text",
				n.Key, tn.name,
			)
		}
		w.nodes[n.Key] = tn
	}
	// The Driver has no node for not, so it refuses a graph with one, and would start
	// the text. The same is true of a comparison, and the caller handles that start, so
	// a graph with both gets text.
	if !compares {
		for _, key := range negations {
			w.failf(
				"node %s (not) does not start on the Driver in a graph, but would as text",
				key,
			)
		}
	}
	for _, e := range w.g.Edges {
		src, tgt := w.nodes[e.Source.Node], w.nodes[e.Target.Node]
		if src == nil || tgt == nil {
			w.failf("edge %s joins a node that does not exist", e.Key)
			continue
		}
		src.out = append(src.out, e)
		tgt.in = append(tgt.in, e)
	}
	w.turnComparisons()
	w.inlineConstants()
	w.declareComparisons()
}

// turned maps each comparison to the one that gives the same result when its inputs
// trade places.
var turned = map[string]string{
	"ge": "le", "gt": "lt", "le": "ge", "lt": "gt", "eq": "eq", "ne": "ne",
}

// turnComparisons turns around each comparison of a constant with another node, as in
// gt(b=500) for 500 < a, so that the edge of the other node feeds its trigger.
func (w *textWriter) turnComparisons() {
	for _, n := range w.nodes {
		to, ok := turned[n.name]
		if !ok || w.isFunction(n.name) || !w.constantFirst(n) {
			continue
		}
		n.name = to
		for i, e := range n.in {
			if e.Target.Param == ir.LHSInputParam {
				n.in[i].Target.Param = ir.RHSInputParam
			} else {
				n.in[i].Target.Param = ir.LHSInputParam
			}
		}
	}
}

// declareComparisons makes each comparison a call of a function that the text declares
// for its operator and type. An operator in the flow would read only the newest sample
// of a batch, where the node compares each sample.
func (w *textWriter) declareComparisons() {
	names := make(map[string]string)
	for _, key := range w.order() {
		n := w.nodes[key]
		if !op.IsComparison(n.name) || w.isFunction(n.name) {
			continue
		}
		node, _ := w.typed.Find(key)
		p, ok := node.Inputs.Get(ir.LHSInputParam)
		if !ok {
			w.failf("node %s (%s) has no type", n.key, n.name)
			continue
		}
		call := n.name + " " + p.Type.String()
		if _, ok = names[call]; !ok {
			names[call] = w.freeName(
				op.DeclarationName(n.name, p.Type), slices.Collect(maps.Values(names)),
			)
			w.functions = append(
				w.functions, op.Declaration(n.name, names[call], p.Type),
			)
		}
		n.compares, n.name = n.name, names[call]
	}
}

// freeName returns base, or base with a number at its end, that names no function of
// the graph, no symbol of root, and is not in used.
func (w *textWriter) freeName(base string, used []string) string {
	name := base
	for i := 1; ; i++ {
		if !w.isFunction(name) && !slices.Contains(used, name) {
			_, err := w.root.Resolve(w.ctx, name)
			if err != nil {
				if !missing(err) && w.err == nil {
					w.err = err
				}
				return name
			}
		}
		name = fmt.Sprintf("%s_%d", base, i)
	}
}

// constantFirst reports whether a constant feeds the first input of the comparison n,
// and another node the second.
func (w *textWriter) constantFirst(n *textNode) bool {
	return len(n.in) == 2 && !slices.ContainsFunc(n.in, func(e Edge) bool {
		constant := w.nodes[e.Source.Node].name == "constant"
		return constant != (e.Target.Param == ir.LHSInputParam)
	})
}

// inlineConstants writes each constant that an edge carries into a param other than
// the trigger of a node as the value of that param, as in gt(b=500).
func (w *textWriter) inlineConstants() {
	for _, key := range w.order() {
		n := w.nodes[key]
		trigger := n.sym.Trigger.Target
		if trigger == "" {
			continue
		}
		n.in = slices.DeleteFunc(n.in, func(e Edge) bool {
			src := w.nodes[e.Source.Node]
			if src.name != "constant" || e.Target.Param == trigger ||
				e.Kind == ir.EdgeKindConditional {
				return false
			}
			n.inputs[e.Target.Param] = src.inputs["value"]
			src.out = slices.DeleteFunc(src.out, func(o Edge) bool {
				return o.Key == e.Key
			})
			return true
		})
	}
}

// logicHelper is a function that text declares for an operator whose name is a
// keyword that text cannot call.
type logicHelper struct {
	name string
	decl string
}

var logicHelpers = map[string]logicHelper{
	"not": {name: "negate", decl: "() {input bool} bool {\n\treturn not input\n}"},
}

func (w *textWriter) isFunction(name string) bool {
	return slices.ContainsFunc(w.g.Functions, func(fn ir.Function) bool {
		return fn.Key == name
	})
}

// helper declares h for the operator op once, and returns its name.
func (w *textWriter) helper(op string, h logicHelper) string {
	if w.helpers.Contains(h.name) {
		return h.name
	}
	w.helpers.Add(h.name)
	if w.isFunction(h.name) {
		w.failf("function %s of the graph has the name that %s needs", h.name, op)
		return h.name
	}
	if _, err := w.root.Resolve(w.ctx, h.name); err == nil {
		w.failf("%s has the name that %s needs", h.name, op)
	} else if !missing(err) && w.err == nil {
		w.err = err
	}
	w.functions = append(w.functions, "func "+h.name+h.decl)
	return h.name
}

// resolveFunctions writes the declaration of each function of the graph. The trigger
// list starts at the param that edges feed, so the params keep their order.
func (w *textWriter) resolveFunctions() {
	keys := make(set.Set[string], len(w.g.Functions))
	for _, fn := range w.g.Functions {
		keys.Add(fn.Key)
	}
	for _, fn := range w.g.Functions {
		if p := slices.IndexFunc(fn.Inputs, func(p types.Param) bool {
			return keys.Contains(p.Name)
		}); p >= 0 {
			w.failf(
				"param %s of function %s has the name of a function",
				fn.Inputs[p].Name,
				fn.Key,
			)
			continue
		}
		fed := make(set.Set[string])
		for _, n := range w.nodes {
			if n.name == fn.Key {
				for _, e := range n.in {
					fed.Add(e.Target.Param)
				}
			}
		}
		split := len(fn.Inputs)
		if len(fed) > 1 {
			w.failf("edges feed more than one param of function %s", fn.Key)
			continue
		}
		for p := range fed {
			split = fn.Inputs.GetIndex(p)
			if split < 0 {
				w.failf(
					"an edge feeds param %s that function %s does not have",
					p,
					fn.Key,
				)
			}
		}
		if split < 0 {
			continue
		}
		if decl, ok := w.declaration(fn, split); ok {
			w.functions = append(w.functions, decl)
		}
	}
}

func (w *textWriter) declaration(fn ir.Function, split int) (string, bool) {
	inputs, ok := w.params(fn.Key, fn.Inputs[:split], true)
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.WriteString("func " + fn.Key + "(" + inputs + ")")
	if split < len(fn.Inputs) {
		triggers, ok := w.params(fn.Key, fn.Inputs[split:], true)
		if !ok {
			return "", false
		}
		b.WriteString(" {" + triggers + "}")
	}
	switch {
	case len(fn.Outputs) == 1 && fn.Outputs[0].Name == ir.DefaultOutputParam:
		b.WriteString(" " + fn.Outputs[0].Type.String())
	case len(fn.Outputs) == 1:
		b.WriteString(" " + fn.Outputs[0].Name + " " + fn.Outputs[0].Type.String())
	case len(fn.Outputs) > 1:
		outputs, ok := w.params(fn.Key, fn.Outputs, false)
		if !ok {
			return "", false
		}
		b.WriteString(" (" + outputs + ")")
	}
	body := strings.TrimSpace(fn.Body.Raw)
	if body == "" {
		body = "{}"
	}
	b.WriteString(" " + body)
	w.importModules(body)
	return b.String(), true
}

func (w *textWriter) params(
	fn string,
	params types.Params,
	defaults bool,
) (string, bool) {
	parts := make([]string, len(params))
	for i, p := range params {
		parts[i] = p.Name + " " + p.Type.String()
		if !defaults || p.Value == nil {
			continue
		}
		v, ok := literalText(p.Value, p.Type)
		if !ok {
			w.failf("function %s param %s has a default with no text form", fn, p.Name)
			return "", false
		}
		parts[i] += " = " + v
	}
	return strings.Join(parts, ", "), true
}

// importModules imports each module whose member body names, as graph mode imports
// every module.
func (w *textWriter) importModules(body string) {
	lexer := parser.NewLexer(body, parser.Config{})
	lexer.RemoveErrorListeners()
	tokens := lexer.GetAllTokens()
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i].GetTokenType() != parser.ArcLexerIDENTIFIER ||
			tokens[i+1].GetTokenType() != parser.ArcLexerDOT {
			continue
		}
		mod := w.root.Parent.FindChild(tokens[i].GetText())
		if mod != nil && mod.Kind == symbol.KindModule && !mod.Internal {
			w.imports.Add(mod.Name)
		}
	}
}

func (w *textWriter) checkEdges() {
	for _, key := range w.order() {
		n := w.nodes[key]
		if len(n.in) > 1 {
			w.failf("edges feed %d params of node %s (%s)", len(n.in), n.key, n.title())
			continue
		}
		if len(n.in) == 1 && n.sym.Trigger.Target != "" &&
			n.in[0].Target.Param != n.sym.Trigger.Target {
			w.failf(
				"an edge feeds param %s of node %s (%s), not its trigger",
				n.in[0].Target.Param, n.key, n.title(),
			)
		}
	}
}

// order returns the keys of the nodes in the order of the graph.
func (w *textWriter) order() []string {
	keys := make([]string, 0, len(w.nodes))
	for _, n := range w.g.Nodes {
		if _, ok := w.nodes[n.Key]; ok {
			keys = append(keys, n.Key)
		}
	}
	return keys
}

func (w *textWriter) writeFlows() {
	written := make(set.Set[string])
	for _, key := range w.order() {
		n := w.nodes[key]
		if len(n.in) > 0 {
			continue
		}
		if len(n.out) == 0 {
			if !inert(n.name) {
				w.failf("node %s (%s) has no edges", n.key, n.title())
			}
			written.Add(key)
			continue
		}
		head, ok := w.source(n)
		if !ok {
			continue
		}
		written.Add(key)
		// A routing table cannot follow a channel or a literal, so each edge that
		// leaves one starts a flow of its own.
		if inert(n.name) && len(n.out) > 1 {
			for _, e := range n.out {
				if tail, ok := w.edge(e, written, false); ok {
					w.flows = append(w.flows, head+tail)
				}
			}
			continue
		}
		if tail, ok := w.downstream(n, written, false); ok {
			w.flows = append(w.flows, head+tail)
		}
	}
	for _, key := range w.order() {
		if !written.Contains(key) && len(w.problems) == 0 {
			w.failf("node %s (%s) is in a cycle", key, w.nodes[key].name)
		}
	}
}

// source returns the text of n at the head of a flow.
func (w *textWriter) source(n *textNode) (string, bool) {
	switch n.name {
	case "on":
		return w.channel(n, "channel")
	case "constant":
		v, ok := literalText(n.inputs["value"], types.Type{})
		if !ok {
			w.failf("node %s (constant) has a value with no text form", n.key)
		}
		return v, ok
	}
	return w.call(n)
}

// downstream returns the text of the edges that leave n, and adds each node it writes
// to written. A routing table cannot hold one, so n in a table entry needs a chain.
func (w *textWriter) downstream(
	n *textNode,
	written set.Set[string],
	inTable bool,
) (string, bool) {
	if len(n.out) == 0 {
		return "", true
	}
	if n.name == "write" {
		w.failf("node %s (write) has edges that leave it", n.key)
		return "", false
	}
	first := ir.DefaultOutputParam
	if outputs := n.sym.Type.Outputs; len(outputs) > 0 {
		first = outputs[0].Name
	}
	if len(n.out) == 1 && n.out[0].Source.Param == first {
		return w.edge(n.out[0], written, inTable)
	}
	if inTable {
		w.failf(
			"node %s (%s) needs a routing table in a routing table",
			n.key,
			n.title(),
		)
		return "", false
	}
	entries := make([]string, len(n.out))
	for i, e := range n.out {
		target, ok := w.target(e, written, true)
		if !ok {
			return "", false
		}
		entries[i] = e.Source.Param + ": " + target
	}
	return " -> { " + strings.Join(entries, ", ") + " }", true
}

func (w *textWriter) edge(
	e Edge,
	written set.Set[string],
	inTable bool,
) (string, bool) {
	target, ok := w.target(e, written, inTable)
	return " -> " + target, ok
}

// target returns the text of the node that e enters and of the edges after it. In
// text, => starts a stage, so a conditional edge has no text form.
func (w *textWriter) target(
	e Edge,
	written set.Set[string],
	inTable bool,
) (string, bool) {
	n := w.nodes[e.Target.Node]
	if e.Kind == ir.EdgeKindConditional {
		w.failf("a conditional edge enters node %s (%s)", n.key, n.title())
		return "", false
	}
	written.Add(n.key)
	var (
		head string
		ok   bool
	)
	switch n.name {
	case "write":
		if len(n.out) > 0 {
			w.failf("node %s (write) has edges that leave it", n.key)
			return "", false
		}
		head, ok = w.channel(n, "channel")
	case "on", "constant":
		w.failf("an edge enters node %s (%s)", n.key, n.title())
		return "", false
	default:
		head, ok = w.call(n)
	}
	if !ok {
		return "", false
	}
	tail, ok := w.downstream(n, written, inTable)
	return head + tail, ok
}

// call returns the instantiation of the function of n with the values of its params
// that no edge feeds.
func (w *textWriter) call(n *textNode) (string, bool) {
	if !callable(n.name) {
		w.failf("node %s (%s) names a function that text cannot call", n.key, n.title())
		return "", false
	}
	var args []string
	for _, p := range n.sym.Type.Inputs {
		v, given := n.inputs[p.Name]
		if !given || slices.ContainsFunc(n.in, func(e Edge) bool {
			return e.Target.Param == p.Name
		}) {
			continue
		}
		var (
			text string
			ok   bool
		)
		if p.Type.Kind == types.KindChan {
			text, ok = w.channel(n, p.Name)
		} else if text, ok = literalText(v, p.Type); !ok {
			w.failf(
				"param %s of node %s (%s) has no text form",
				p.Name,
				n.key,
				n.title(),
			)
		}
		if !ok {
			return "", false
		}
		args = append(args, p.Name+"="+text)
	}
	return n.name + "(" + strings.Join(args, ", ") + ")", true
}

// callable reports whether text can call the function name, whose head is not a
// keyword such as not.
func callable(name string) bool {
	head, _, _ := strings.Cut(name, ".")
	t := token(head)
	return t == parser.ArcLexerIDENTIFIER || t == parser.ArcLexerAUTHORITY
}

// token returns the type of the one token that s lexes to, or -1 when s is not one
// token.
func token(s string) int {
	lexer := parser.NewLexer(s, parser.Config{})
	lexer.RemoveErrorListeners()
	tokens := lexer.GetAllTokens()
	if len(tokens) != 1 {
		return -1
	}
	return tokens[0].GetTokenType()
}

// channel returns the text that names the channel in param of n.
func (w *textWriter) channel(n *textNode, param string) (string, bool) {
	k, ok := ChannelKey(n.inputs[param])
	if !ok {
		w.failf(
			"param %s of node %s (%s) is not a channel key",
			param,
			n.key,
			n.title(),
		)
		return "", false
	}
	ch, err := w.root.ResolveChannelKey(w.ctx, k)
	if err != nil {
		w.lookupFailed(err, n.key)
		return "", false
	}
	if !w.names(ch.Name, k) {
		w.failf(
			"the name %s of the channel of node %s (%s) does not resolve to it",
			ch.Name, n.key, n.title(),
		)
		return "", false
	}
	return parser.ChannelText(ch.Name, w.captures), true
}

// captures reports whether a module, a function, or another symbol of the text can take
// name, a channel name or path.
func (w *textWriter) captures(name string) bool {
	head, _, _ := strings.Cut(name, ".")
	return w.imports.Contains(head) || w.isFunction(head) || w.root.Captures(name)
}

// names reports whether name, as a channel path, resolves to the channel key. A name
// with no folder resolves only to a top-level channel.
func (w *textWriter) names(name string, key uint32) bool {
	sym, err := w.root.ResolveName(w.ctx, parser.Name{Head: name, Quoted: true})
	if err != nil {
		if !missing(err) && w.err == nil {
			w.err = err
		}
		return false
	}
	return uint32(sym.ID) == key
}

// literalText returns the Arc literal of the value v of a param of type t.
func literalText(v any, t types.Type) (string, bool) {
	switch x := types.DecodeValue(v, t).(type) {
	case string:
		return quote(x)
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return number(x)
	case float32:
		return number(float64(x))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(x), true
	}
	return "", false
}

func number(f float64) (string, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", false
	}
	text := strconv.FormatFloat(f, 'f', -1, 64)
	// Arc reads digits with no point as an integer literal, which holds at most 63
	// bits for a target that is not u64 or a float.
	if math.Abs(f) >= 0x1p63 {
		text += ".0"
	}
	return text, true
}

// quote returns s as an Arc string literal, with only the escapes that Arc decodes.
func quote(s string) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String(), true
}
