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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/errors"
)

// ErrGraphCompile is returned by ConvertGraph for a graph that does not compile.
var ErrGraphCompile = errors.Wrap(graph.ErrNoText, "the graph does not compile")

// ConvertGraph writes the graph source of a as text that runs as the graph did, with
// the channels of tx. A graph with no text form becomes text that holds the graph as a
// comment, and ConvertGraph returns an error that wraps graph.ErrNoText and says why.
// It does not change an Arc that holds text.
func (s *Service) ConvertGraph(ctx context.Context, tx gorp.Tx, a *Arc) error {
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return nil
	}
	root := symbol.NewRoot(
		pathResolver{
			Resolver: resolver.New(s.cfg.Channel, tx),
			channels: s.cfg.Channel,
			snap:     tx,
		},
		standardSymbols(),
	)
	raw, convErr := graph.ToText(ctx, src.Graph, root)
	if errors.Is(convErr, graph.ErrNoText) {
		var err error
		if raw, err = commented(src.Graph); err != nil {
			return err
		}
	} else if convErr != nil {
		return convErr
	}
	b.Source = Source{Variant: TextSource{Text: text.Text{Doc: text.Create(raw)}}}
	a.SetBase(b)
	return convErr
}

// floats writes each float that JSON has no form for as text, such as "NaN". The layout
// of a stored graph can hold one.
var floats = json.WithMarshalers(json.MarshalToFunc(
	func(enc *jsontext.Encoder, f float64) error {
		return enc.WriteToken(jsontext.Float(f))
	},
))

// commented returns g as Arc comments.
func commented(g graph.Graph) (string, error) {
	data, err := json.Marshal(
		g,
		floats,
		json.Deterministic(true),
		jsontext.AllowInvalidUTF8(true),
		jsontext.WithIndent("  "),
	)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("// This Arc was a graph with no text form. The graph follows.\n")
	for line := range strings.SplitSeq(string(data), "\n") {
		b.WriteString("// " + line + "\n")
	}
	return b.String(), nil
}

// pathResolver resolves a key to the symbol of the path of its channel, so that text
// reads a channel in a folder.
type pathResolver struct {
	symbol.Resolver
	channels *channel.Service
	snap     gorp.Snapshot
}

func (r pathResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	var ch channel.Channel
	if err := r.channels.NewRetrieve().
		Where(channel.MatchKeys(channel.Key(key))).
		Entry(&ch).
		Exec(ctx, r.snap); err != nil {
		return nil, err
	}
	paths, err := channel.Paths(ctx, r.snap, []channel.Channel{ch})
	if err != nil {
		return nil, err
	}
	return r.Resolve(ctx, channel.PathTexts(paths)[0])
}
