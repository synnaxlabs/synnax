// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"reflect"

	"github.com/synnaxlabs/arc/text"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
)

// Texts returns the texts of src, the source of an Arc of type t: the text of a text
// source, or the body of each graph function in order.
func Texts(t Type, src Source) []channelv1.Source {
	switch v := src.Variant.(type) {
	case TextSource:
		return []channelv1.Source{
			{Text: withDocument(v).Text.Materialize().Raw, Form: textForm(t)},
		}
	case GraphSource:
		fns := make([]channelv1.GraphFunction, len(v.Graph.Functions))
		for i, f := range v.Graph.Functions {
			fns[i] = channelv1.GraphFunction{Key: f.Key, Bodiless: f.Body.Raw == ""}
		}
		sources := make([]channelv1.Source, len(v.Graph.Functions))
		for i, f := range v.Graph.Functions {
			sources[i] = channelv1.Source{
				Text:      f.Body.Raw,
				Form:      channelv1.FormBody,
				Function:  f.Key,
				Inputs:    f.Inputs,
				Outputs:   f.Outputs,
				Functions: fns,
				Index:     i,
			}
		}
		return sources
	}
	return nil
}

// RewriteSource rewrites each text of src, the source of an Arc of type t, with w: the
// text of a text source, or the body of each graph function. It calls done, when not
// nil, with each text and what the rewrite made of it, and reports whether it changed
// src.
func RewriteSource(
	ctx context.Context,
	w channelv1.TextRewriter,
	t Type,
	src *Source,
	done func(channelv1.Source, channelv1.Result) error,
) (bool, error) {
	switch v := src.Variant.(type) {
	case TextSource:
		srcs := Texts(t, *src)
		out, err := rewriteTexts(ctx, w, srcs, done)
		if err != nil || out[0] == srcs[0].Text {
			return false, err
		}
		v.Text = text.Text{Doc: text.Create(out[0])}
		src.Variant = v
		return true, nil
	case GraphSource:
		out, err := rewriteTexts(ctx, w, Texts(t, *src), done)
		if err != nil {
			return false, err
		}
		changed := false
		for i, raw := range out {
			if raw != v.Graph.Functions[i].Body.Raw {
				v.Graph.Functions[i].Body.Raw = raw
				changed = true
			}
		}
		if changed {
			src.Variant = v
		}
		return changed, nil
	}
	return false, nil
}

// NameStructs writes the new name of w for each name struct in a that reads no channel:
// in its texts, as RewriteSource does with done, in its graph, and as its own name when
// a is a module, since an import path names it. It reports whether it changed a.
func NameStructs(
	ctx context.Context,
	w channelv1.Structs,
	a *Arc,
	done func(channelv1.Source, channelv1.Result) error,
) (bool, error) {
	b := a.Base()
	changed, err := RewriteSource(ctx, w, a.Type(), &b.Source, done)
	if err != nil {
		return false, err
	}
	if src, ok := b.Source.Variant.(GraphSource); ok {
		if g := v5.RenameInGraph(
			src.Graph, channelv1.HeldStruct, w.Name(),
		); !reflect.DeepEqual(g, src.Graph) {
			src.Graph, changed = g, true
			b.Source.Variant = src
		}
	}
	if a.Type() == TypeModule && b.Name == channelv1.StructWord {
		b.Name, changed = w.ModuleName(), true
	}
	a.SetBase(b)
	return changed, nil
}

// NameBuiltins writes the new names of w for each declaration of a that has the name of
// a built-in function: in its texts, as RewriteSource does, and in its graph. It
// reports whether it changed a.
func NameBuiltins(ctx context.Context, w channelv1.Builtins, a *Arc) (bool, error) {
	b := a.Base()
	changed, err := RewriteSource(ctx, w, a.Type(), &b.Source, nil)
	if err != nil {
		return false, err
	}
	if src, ok := b.Source.Variant.(GraphSource); ok {
		g := src.Graph
		for _, name := range channelv1.BuiltinNames() {
			g = v5.RenameInGraph(g, name, w.Name(name))
		}
		if !reflect.DeepEqual(g, src.Graph) {
			src.Graph, changed = g, true
			b.Source.Variant = src
		}
	}
	a.SetBase(b)
	return changed, nil
}

// rewriteTexts returns the text that w makes of each of sources, the texts of one Arc,
// and calls done, when not nil, with each source and its result.
func rewriteTexts(
	ctx context.Context,
	w channelv1.TextRewriter,
	sources []channelv1.Source,
	done func(channelv1.Source, channelv1.Result) error,
) ([]string, error) {
	results, err := w.RewriteAll(ctx, sources)
	if err != nil {
		return nil, err
	}
	texts := make([]string, len(sources))
	for i, src := range sources {
		texts[i] = results[i].Text
		if done == nil {
			continue
		}
		if err := done(src, results[i]); err != nil {
			return nil, err
		}
	}
	return texts, nil
}

func textForm(t Type) channelv1.Form {
	if t == TypeModule {
		return channelv1.FormModule
	}
	return channelv1.FormProgram
}
