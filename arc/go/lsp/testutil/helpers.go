// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds helpers for the Arc LSP specs. It starts a test server with a
// mock client and builds symbol roots that hold the STL and user modules.
package testutil

import (
	"context"
	"maps"
	"slices"

	"github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/arc/lsp"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lsp/testutil"
	xutil "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/uri"
)

// defaultNewRoot builds an STL-populated root with no dynamic resolver.
// Used as the default for test servers that don't override NewRoot.
func defaultNewRoot() *symbol.Symbol {
	root := symbol.NewRoot(nil, stl.NewSymbols())
	return root
}

// NewModuleRoot builds an STL-populated root that imports the user modules in
// sources, keyed by import path.
func NewModuleRoot(sources map[string]string) *symbol.Symbol {
	loader := text.NewLoader(text.LoaderConfig{
		Source: func(_ context.Context, path string) (text.Text, error) {
			src, ok := sources[path]
			if !ok {
				return text.Text{}, errors.Wrapf(symbol.ErrModuleNotFound, "%q", path)
			}
			return text.Text{Raw: src}, nil
		},
		Paths: func(context.Context) ([]string, error) {
			return slices.Sorted(maps.Keys(sources)), nil
		},
		Ambient: stl.NewSymbols,
	})
	return symbol.NewRoot(nil, stl.NewSymbols(), symbol.WithModules(loader))
}

// SetupTestServer creates a new arc LSP server with a MockClient for
// testing, and runs it until the spec ends. If the supplied configs do not provide a
// NewRoot, a default
// is applied that builds an STL-populated root with no dynamic resolver.
func SetupTestServer(cfgs ...lsp.Config) (*lsp.Server, uri.URI) {
	ginkgo.GinkgoHelper()
	cfgs = withDefaultNewRoot(cfgs)
	server := xutil.MustSucceed(lsp.New(cfgs...))
	xutil.StartRun(server.Run)
	docURI := uri.URI("file:///test.arc")
	server.SetClient(&testutil.MockClient{})
	return server, docURI
}

// SetupTestServerWithClient creates a new arc LSP server, runs it until the
// spec ends, and returns the server, URI, and the MockClient. NewRoot defaults as in
// SetupTestServer.
func SetupTestServerWithClient(
	cfgs ...lsp.Config,
) (*lsp.Server, uri.URI, *testutil.MockClient) {
	ginkgo.GinkgoHelper()
	cfgs = withDefaultNewRoot(cfgs)
	server := xutil.MustSucceed(lsp.New(cfgs...))
	xutil.StartRun(server.Run)
	docURI := uri.URI("file:///test.arc")
	client := &testutil.MockClient{}
	server.SetClient(client)
	return server, docURI, client
}

func withDefaultNewRoot(cfgs []lsp.Config) []lsp.Config {
	for _, c := range cfgs {
		if c.NewRoot != nil {
			return cfgs
		}
	}
	return append(cfgs, lsp.Config{NewRoot: defaultNewRoot})
}

// OpenArcDocument is a helper to open a document in the arc LSP server.
func OpenArcDocument(
	server *lsp.Server,
	ctx context.Context,
	docURI uri.URI,
	content string,
) {
	ginkgo.GinkgoHelper()
	testutil.OpenDocument(server, ctx, docURI, content, "arc")
}
