// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package lsp is the Oracle language server. It gives editors diagnostics, hover,
// completion, semantic tokens, and formatting for schema files.
package lsp

import (
	"context"
	"io"
	"log"
	"strings"
	"sync"

	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/formatter"
	"github.com/synnaxlabs/oracle/parser"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	xlsp "github.com/synnaxlabs/x/lsp"
	xmath "github.com/synnaxlabs/x/math"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// Server implements the Language Server Protocol for Oracle schema files.
type Server struct {
	protocol.UnimplementedServer
	capabilities protocol.ServerCapabilities
	documents    map[uri.URI]*document
	client       protocol.Client
	logger       *log.Logger
	mu           sync.RWMutex
}

const translateSource = "oracle-analyzer"

type document struct {
	Content string
}

var _ protocol.Server = (*Server)(nil)

// New creates an Oracle LSP server that logs the errors it cannot return to the client
// to logger.
func New(logger *log.Logger) *Server {
	return &Server{
		logger:    logger,
		documents: make(map[uri.URI]*document),
		capabilities: protocol.ServerCapabilities{
			TextDocumentSync: &protocol.TextDocumentSyncOptions{
				OpenClose: new(true),
				Change:    new(protocol.TextDocumentSyncKindFull),
			},
			HoverProvider:              protocol.Boolean(true),
			CompletionProvider:         &protocol.CompletionOptions{},
			DocumentFormattingProvider: protocol.Boolean(true),
			SemanticTokensProvider: &protocol.SemanticTokensOptions{
				Legend: protocol.SemanticTokensLegend{TokenTypes: semanticTokenTypes},
				Full:   protocol.Boolean(true),
			},
		},
	}
}

// gatedStream delays the first Read until ready closes, so the connection cannot
// dispatch a handler before Serve wires the client.
type gatedStream struct {
	jsonrpc2.Stream
	ready chan struct{}
}

func (g *gatedStream) Read(ctx context.Context) (jsonrpc2.Message, int64, error) {
	select {
	case <-g.ready:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	return g.Stream.Read(ctx)
}

// Serve starts the LSP server on rwc.
func (s *Server) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	stream := &gatedStream{Stream: jsonrpc2.NewStream(rwc), ready: make(chan struct{})}
	conn, client := xlsp.NewConn(ctx, s, stream)
	s.client = client
	close(stream.ready)
	<-conn.Done()
	return conn.Err()
}

// getDocument returns a copy of the cached document at docURI, so a call handler can
// read it while DidChange edits the cached one.
func (s *Server) getDocument(docURI uri.URI) (*document, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	doc, ok := s.documents[docURI]
	if !ok {
		return nil, false
	}
	snapshot := *doc
	return &snapshot, true
}

// Initialize handles the initialize request.
func (s *Server) Initialize(
	_ context.Context,
	params *protocol.InitializeParams,
) (*protocol.InitializeResult, error) {
	return &protocol.InitializeResult{
		Capabilities: s.capabilities,
		ServerInfo: protocol.ServerInfo{
			Name:    "oracle-lsp",
			Version: protocol.NewOptional("0.1.0"),
		},
	}, nil
}

// Shutdown handles the shutdown request.
func (*Server) Shutdown(context.Context) error { return nil }

// DidOpen handles opening a document.
func (s *Server) DidOpen(
	ctx context.Context,
	params *protocol.DidOpenTextDocumentParams,
) error {
	docURI := params.TextDocument.URI
	s.mu.Lock()
	s.documents[docURI] = &document{Content: params.TextDocument.Text}
	s.mu.Unlock()
	s.publishDiagnostics(ctx, docURI, params.TextDocument.Text)
	return nil
}

// DidChange handles document changes.
func (s *Server) DidChange(
	ctx context.Context,
	params *protocol.DidChangeTextDocumentParams,
) error {
	docURI := params.TextDocument.URI
	s.mu.Lock()
	if doc, ok := s.documents[docURI]; ok {
		if len(params.ContentChanges) > 0 {
			for _, change := range params.ContentChanges {
				doc.Content = xlsp.ApplyIncrementalChange(doc.Content, change)
			}
		}
	}
	s.mu.Unlock()
	s.mu.RLock()
	var content string
	if doc, ok := s.documents[docURI]; ok {
		content = doc.Content
	}
	s.mu.RUnlock()
	s.publishDiagnostics(ctx, docURI, content)
	return nil
}

// DidClose handles closing a document.
func (s *Server) DidClose(
	ctx context.Context,
	params *protocol.DidCloseTextDocumentParams,
) error {
	docURI := params.TextDocument.URI
	s.mu.Lock()
	delete(s.documents, docURI)
	s.mu.Unlock()
	s.publish(ctx, docURI, []protocol.Diagnostic{})
	return nil
}

// publishDiagnostics parses the document and publishes diagnostics.
func (s *Server) publishDiagnostics(
	ctx context.Context,
	docURI uri.URI,
	content string,
) {
	s.mu.Lock()
	_, ok := s.documents[docURI]
	s.mu.Unlock()
	if !ok {
		return
	}

	_, parseDiag := parser.Parse(content)
	if parseDiag != nil && !parseDiag.Ok() {
		s.publish(ctx, docURI, xlsp.TranslateDiagnostics(*parseDiag, translateSource))
		return
	}
	namespace := deriveNamespaceFromURI(docURI)
	// The real file path distinguishes version files from live schemas so the
	// analyzer's placement rules key correctly.
	filePath := strings.TrimPrefix(string(docURI), "file://")
	table := resolution.NewTable()
	analyzeDiag := analyzer.AnalyzeSeeded(
		content, filePath, namespace, noopLoader{}, table,
	)
	if analyzeDiag != nil {
		flat := analyzeDiag.Flat()
		s.publish(ctx, docURI, xlsp.TranslateDiagnostics(flat, translateSource))
		return
	}
	s.publish(ctx, docURI, []protocol.Diagnostic{})
}

// publish sends diagnostics to the client. A notification handler error fails the
// jsonrpc2 v1 connection, so publish logs the error instead.
func (s *Server) publish(
	ctx context.Context,
	docURI uri.URI,
	diagnostics []protocol.Diagnostic,
) {
	if err := s.client.PublishDiagnostics(ctx, &protocol.PublishDiagnosticsParams{
		URI:         docURI,
		Diagnostics: diagnostics,
	}); err != nil {
		s.logger.Printf("failed to publish diagnostics for %s: %v", docURI, err)
	}
}

// deriveNamespaceFromURI extracts a namespace from the document URI. A version file's
// namespace is its resource ("crdt" for versions/crdt/v0.oracle), never the vN base
// name.
func deriveNamespaceFromURI(docURI uri.URI) string {
	return paths.DeriveNamespace(strings.TrimPrefix(string(docURI), "file://"))
}

// noopLoader is a FileLoader that doesn't load any files. It's used by the LSP server
// for analyzing single files without import resolution.
type noopLoader struct{}

func (noopLoader) Load(path string) (source, filePath string, err error) {
	return "", path, nil
}

// Versioned reports every resource as versioned: with no files to consult, the stricter
// answer keeps the editor from suggesting an import the pipeline rejects.
func (noopLoader) Versioned(string) bool { return true }

func (noopLoader) RepoRoot() string { return "" }

// Formatting handles document formatting requests.
func (s *Server) Formatting(
	_ context.Context,
	params *protocol.DocumentFormattingParams,
) ([]protocol.TextEdit, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	formatted, err := formatter.Format(doc.Content)
	if err != nil {
		return nil, err
	}

	if formatted == doc.Content {
		return nil, nil
	}

	// Return a single edit that replaces the entire document
	lines := strings.Split(doc.Content, "\n")
	lastLine := xmath.MustNarrow[uint32](len(lines) - 1)
	lastChar := uint32(0)
	if len(lines) > 0 {
		lastChar = xmath.MustNarrow[uint32](len(lines[lastLine]))
	}

	return []protocol.TextEdit{
		{
			Range: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 0},
				End:   protocol.Position{Line: lastLine, Character: lastChar},
			},
			NewText: formatted,
		},
	}, nil
}
