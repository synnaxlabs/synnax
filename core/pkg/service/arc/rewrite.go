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

	"github.com/synnaxlabs/arc/text"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
)

// RewriteSource rewrites each text of src, the source of an Arc of type t, with w: the
// text of a text source, or the body of each graph function. It calls done, when not
// nil, with each text and what the rewrite made of it, and reports whether it changed
// src.
func RewriteSource(
	ctx context.Context,
	w channelv1.Rewriter,
	t Type,
	src *Source,
	done func(channelv1.Source, channelv1.Result) error,
) (bool, error) {
	rewrite := func(source channelv1.Source) (string, error) {
		res, err := w.Rewrite(ctx, source)
		if err != nil || done == nil {
			return res.Text, err
		}
		return res.Text, done(source, res)
	}
	changed := false
	switch v := src.Variant.(type) {
	case TextSource:
		raw := withDocument(v).Text.Materialize().Raw
		out, err := rewrite(channelv1.Source{Text: raw, Form: TextForm(t)})
		if err != nil {
			return false, err
		}
		if out != raw {
			v.Text = text.Text{Doc: text.Create(out)}
			src.Variant, changed = v, true
		}
	case GraphSource:
		fns := make([]channelv1.GraphFunction, len(v.Graph.Functions))
		for i, f := range v.Graph.Functions {
			fns[i] = channelv1.GraphFunction{Key: f.Key, Bodiless: f.Body.Raw == ""}
		}
		for i, f := range v.Graph.Functions {
			out, err := rewrite(channelv1.Source{
				Text:      f.Body.Raw,
				Form:      channelv1.FormBody,
				Function:  f.Key,
				Inputs:    f.Inputs,
				Outputs:   f.Outputs,
				Functions: fns,
				Index:     i,
			})
			if err != nil {
				return false, err
			}
			if out != f.Body.Raw {
				v.Graph.Functions[i].Body.Raw = out
				src.Variant, changed = v, true
			}
		}
	}
	return changed, nil
}

// TextForm returns the form in which a v0.62 Core analyzed the text of an Arc of type
// t.
func TextForm(t Type) channelv1.Form {
	if t == TypeModule {
		return channelv1.FormModule
	}
	return channelv1.FormProgram
}
