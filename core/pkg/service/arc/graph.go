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
	"encoding/json"
	"strings"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/errors"
)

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
		resolver.New(s.cfg.Channel, tx),
		standardSymbols(),
		symbol.WithParserConfig(parser.Config{AllowDashedNames: s.allowDashedNames()}),
	)
	raw, convErr := graph.ToText(ctx, src.Graph, root)
	if convErr != nil && !errors.Is(convErr, graph.ErrNoText) {
		return convErr
	}
	if convErr != nil {
		var err error
		if raw, err = commented(src.Graph); err != nil {
			return err
		}
	}
	b.Source = Source{Variant: TextSource{Text: text.Text{Doc: text.Create(raw)}}}
	a.SetBase(b)
	return convErr
}

// commented returns g as Arc comments.
func commented(g graph.Graph) (string, error) {
	data, err := json.MarshalIndent(g, "", "  ")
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
