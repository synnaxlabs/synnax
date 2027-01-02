// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package lsp implements the Language Server Protocol for Arc. It gives editors
// diagnostics, completion, hover, formatting, and rename.
package lsp

import (
	"context"
	"io"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/alamos"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/debounce"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/lifetime"
	lsp "github.com/synnaxlabs/x/lsp"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
	"go.uber.org/zap"
)

// OnRename renames the resource that a symbol refers to, such as a Synnax channel. The
// LSP calls it after it computes the text edits of a rename. Returning an error aborts
// the rename and surfaces the error to the client. Callbacks should return nil for
// symbols they do not handle.
type OnRename func(_ context.Context, _ *symbol.Symbol, oldName, newName string) error

// Analysis is an analysis of a document that has no errors.
type Analysis struct {
	// Locate returns the range of each token of the document that reads a channel by
	// name.
	Locate func(name string) []protocol.Range
	// Analyze analyzes the document again with another root.
	Analyze func(root *symbol.Symbol) diagnostics.Diagnostics
}

// Check checks an analysis. It runs after the analysis on the root of NewDocumentRoot,
// so the root holds the lookups of the document (symbol.Symbol.ResolvedChannels). A
// *diagnostics.Diagnostics error adds its diagnostics to the analysis, and any other
// error adds one error diagnostic.
type Check func(ctx context.Context, analysis Analysis) error

// Config defines the configuration for opening an arc LSP Server.
type Config struct {
	// NewRoot builds a fresh analyzer root scope. The LSP calls it once per document
	// analysis (so per-document imports don't bleed across files), once per completion,
	// and for a hover on a document with no analyzed scope yet. Callers compose STL,
	// their custom globals, and any dynamic resolvers (cluster channels, etc.) into the
	// returned root.
	//
	// [REQUIRED]
	NewRoot func() *symbol.Symbol
	// NewDocumentRoot builds each root for the document at doc in place of NewRoot, and
	// the check of its analysis. A nil Check checks nothing. An error becomes one error
	// diagnostic of an analysis, gives a completion no items, and fails a hover.
	//
	// [OPTIONAL] - Defaults to NewRoot and no check.
	NewDocumentRoot func(ctx context.Context, doc uri.URI) (*symbol.Symbol, Check, error)
	// OnRename is called on each channel rename, and on each other rename that has text
	// edits. When nil, a rename changes only the source text.
	//
	// [OPTIONAL]
	OnRename OnRename
	// OnExternalChange is an observable that fires when external state (such as Synnax
	// channels) changes. When this fires, the server will republish diagnostics for all
	// open documents to ensure they reflect the current state.
	//
	// [OPTIONAL]
	OnExternalChange observe.Observable[struct{}]
	// RepublishTimeout is the maximum time to wait for a republish operation to
	// complete.
	//
	// [OPTIONAL] - Defaults to 30 seconds.
	RepublishTimeout time.Duration
	// DebounceDelay is the trailing-edge delay after the last keystroke before
	// diagnostics are published.
	//
	// [OPTIONAL] - Defaults to 200ms.
	DebounceDelay time.Duration
	// MaxDebounceDelay caps the total delay from the first unprocessed change, so fast
	// typists still get periodic diagnostic updates.
	//
	// [OPTIONAL] - Defaults to 1s.
	MaxDebounceDelay time.Duration
	// FaultGuard checks each panic that the server recovers from an analysis.
	//
	// [OPTIONAL]
	FaultGuard fault.Guard
	// Instrumentation is used for logging, tracing, metrics, etc.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var (
	_             config.Config[Config] = &Config{}
	defaultConfig                       = Config{
		RepublishTimeout: 30 * time.Second,
		DebounceDelay:    200 * time.Millisecond,
		MaxDebounceDelay: 1 * time.Second,
	}
)

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.NewRoot = override.Nil(c.NewRoot, other.NewRoot)
	c.NewDocumentRoot = override.Nil(c.NewDocumentRoot, other.NewDocumentRoot)
	c.OnRename = override.Nil(c.OnRename, other.OnRename)
	c.OnExternalChange = override.Nil(c.OnExternalChange, other.OnExternalChange)
	c.RepublishTimeout = override.Numeric(c.RepublishTimeout, other.RepublishTimeout)
	c.DebounceDelay = override.Numeric(c.DebounceDelay, other.DebounceDelay)
	c.MaxDebounceDelay = override.Numeric(c.MaxDebounceDelay, other.MaxDebounceDelay)
	c.FaultGuard.OS = override.String(c.FaultGuard.OS, other.FaultGuard.OS)
	c.FaultGuard.Exit = override.Nil(c.FaultGuard.Exit, other.FaultGuard.Exit)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("new_root", c.NewRoot)
	return v.Error()
}

const (
	translateSource = "arc-analyzer"
	// errorsPage is the docs page with an entry for each diagnostic code.
	errorsPage = "https://docs.synnaxlabs.com/reference/control/arc/reference/errors"
)

// translateDiagnostics converts diags of content to protocol diagnostics, with ranges
// in the UTF-16 units of LSP clients. Each one with a code links to the entry of its
// code on the errors page.
func translateDiagnostics(
	diags diagnostics.Diagnostics,
	content string,
) []protocol.Diagnostic {
	translated := lsp.TranslateDiagnostics(diags, translateSource)
	lines := strings.Split(content, "\n")
	for i, d := range diags {
		translated[i].Range = utf16Range(lines, translated[i].Range)
		for j, note := range translated[i].RelatedInformation {
			translated[i].RelatedInformation[j].Location.Range = utf16Range(
				lines, note.Location.Range,
			)
		}
		if d.Code != "" {
			translated[i].CodeDescription.Href = uri.URI(
				errorsPage + "#" + strings.ToLower(string(d.Code)),
			)
		}
	}
	return translated
}

// ErrAnalysisPanic is returned by a request whose analysis panics.
var ErrAnalysisPanic = errors.New("internal error while analyzing the program")

// Server implements the Language Server Protocol for arc.
type Server struct {
	protocol.UnimplementedServer
	capabilities protocol.ServerCapabilities
	client       protocol.Client
	documents    map[uri.URI]*document
	cfg          Config
	mu           sync.RWMutex
	// generation counts external changes. An analysis that read an older generation
	// used old external state, and the republish of the newer generation replaces it.
	generation uint64
	// externalChanges holds a value while an external change waits for a republish.
	externalChanges          chan struct{}
	externalChangeDisconnect observe.Disconnect
	// semanticTokensRefreshable is whether the client declared in initialize that it
	// takes a semantic tokens refresh request.
	semanticTokensRefreshable atomic.Bool
	// analyses runs the debounced analysis of each changed document.
	analyses *debounce.Keyed[uri.URI]
	// refreshes holds a value while an analysis waits for a semantic tokens refresh.
	refreshes chan struct{}
	guard     lifetime.Guard
}

var _ protocol.Server = (*Server)(nil)

// New creates a new LSP server.
func New(cfgs ...Config) (*Server, error) {
	cfg, err := config.New(defaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:             cfg,
		documents:       make(map[uri.URI]*document),
		refreshes:       make(chan struct{}, 1),
		externalChanges: make(chan struct{}, 1),
		capabilities: protocol.ServerCapabilities{
			TextDocumentSync: &protocol.TextDocumentSyncOptions{
				OpenClose: new(true),
				Change:    new(protocol.TextDocumentSyncKindIncremental),
				Save:      &protocol.SaveOptions{IncludeText: new(false)},
			},
			HoverProvider: protocol.Boolean(true),
			CompletionProvider: &protocol.CompletionOptions{
				// The dot always precedes a member name, so it is the only trigger.
				// Every other separator can end a line, where a popup takes the enter
				// key from the user. A prefix still raises one anywhere.
				TriggerCharacters: []string{parser.LiteralDOT},
			},
			DefinitionProvider:              protocol.Boolean(true),
			DocumentFormattingProvider:      protocol.Boolean(true),
			DocumentRangeFormattingProvider: protocol.Boolean(true),
			FoldingRangeProvider:            protocol.Boolean(true),
			CodeActionProvider: &protocol.CodeActionOptions{
				CodeActionKinds: []protocol.CodeActionKind{
					protocol.CodeActionKindQuickFix,
				},
			},
			RenameProvider: &protocol.RenameOptions{
				PrepareProvider: new(true),
			},
			SemanticTokensProvider: &protocol.SemanticTokensOptions{
				Legend: protocol.SemanticTokensLegend{
					TokenTypes: semanticTokenTypes,
				},
				Full: protocol.Boolean(true),
			},
		},
	}
	if s.analyses, err = debounce.NewKeyed(debounce.KeyedConfig[uri.URI]{
		Delay:    cfg.DebounceDelay,
		MaxDelay: cfg.MaxDebounceDelay,
		Callback: s.analyzeChanged,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Run analyzes changed documents, and republishes the diagnostics of each open document
// after an external change, until ctx ends. A change before Run starts is analyzed when
// Run starts, and one after Run returns is not analyzed. A second Run returns an error.
func (s *Server) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.sendRefreshes(ctx) })
	wg.Go(func() { s.republishChanges(ctx) })
	return s.analyses.Run(ctx)
}

// republishChanges republishes diagnostics after each external change until ctx ends. A
// new change cancels the republish before it.
func (s *Server) republishChanges(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	cancel := func() {}
	defer func() { cancel() }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.externalChanges:
			cancel()
			cancel = s.startRepublish(ctx, &wg)
		}
	}
}

// startRepublish starts a republish in wg and returns the function that cancels it.
func (s *Server) startRepublish(
	ctx context.Context,
	wg *sync.WaitGroup,
) context.CancelFunc {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RepublishTimeout)
	wg.Go(func() { s.republishAllDiagnostics(ctx) })
	return cancel
}

// sendRefreshes sends the refreshes that analyses ask for until ctx ends. A refresh
// waits for the reply of the client, so it runs apart from the analyses, and one covers
// every analysis that asked before it.
func (s *Server) sendRefreshes(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.refreshes:
			s.refreshSemanticTokens(ctx)
		}
	}
}

// analyzeChanged analyzes the document at docURI, if it is still open.
func (s *Server) analyzeChanged(ctx context.Context, docURI uri.URI) {
	s.mu.RLock()
	doc, ok := s.documents[docURI]
	s.mu.RUnlock()
	if ok {
		s.runAnalysis(ctx, doc, docURI)
	}
}

// SetClient sets the LSP client for sending notifications.
func (s *Server) SetClient(client protocol.Client) {
	s.client = client
	if s.cfg.OnExternalChange != nil {
		s.externalChangeDisconnect = s.cfg.OnExternalChange.OnChange(
			func(context.Context, struct{}) {
				s.mu.Lock()
				s.generation++
				s.mu.Unlock()
				select {
				case s.externalChanges <- struct{}{}:
				default:
				}
			},
		)
	}
}

// getDocument returns a copy of the document at docURI, taken under the read lock, so
// callers may read its fields without a lock. A write to the copy is lost.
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
	s.cfg.L.Debug("initializing Arc LSP", zap.String("client", params.ClientInfo.Name))
	ws := params.Capabilities.Workspace
	s.semanticTokensRefreshable.Store(
		ws != nil && ws.SemanticTokens != nil &&
			ws.SemanticTokens.RefreshSupport != nil && *ws.SemanticTokens.RefreshSupport,
	)
	return &protocol.InitializeResult{
		Capabilities: s.capabilities,
		ServerInfo: protocol.ServerInfo{
			Name:    "arc-lsp",
			Version: protocol.NewOptional("0.1.0"),
		},
	}, nil
}

// Initialized handles the initialized notification.
func (s *Server) Initialized(context.Context, *protocol.InitializedParams) error {
	s.cfg.L.Debug("Arc LSP initialized")
	return nil
}

// DocumentSymbol returns an empty result. Existing clients probe this method without
// checking capabilities; the embedded UnimplementedServer would error instead.
func (s *Server) DocumentSymbol(
	context.Context,
	*protocol.DocumentSymbolParams,
) (protocol.DocumentSymbolResult, error) {
	return nil, nil
}

// Symbols returns an empty result; see DocumentSymbol.
func (s *Server) Symbols(
	context.Context,
	*protocol.WorkspaceSymbolParams,
) (protocol.WorkspaceSymbolResult, error) {
	return nil, nil
}

// Shutdown handles the shutdown request.
func (s *Server) Shutdown(context.Context) error {
	s.cfg.L.Info("Shutting down server")
	if s.externalChangeDisconnect != nil {
		s.externalChangeDisconnect()
	}
	return nil
}

// DidOpen handles opening a document.
func (s *Server) DidOpen(
	ctx context.Context,
	params *protocol.DidOpenTextDocumentParams,
) error {
	docURI := params.TextDocument.URI
	s.cfg.L.Debug("document opened", zap.String("uri", string(docURI)))
	metadata := extractMetadataFromURI(docURI)
	s.cfg.L.Debug("file meta-data",
		zap.String("uri", string(docURI)),
		zap.Bool("hasMetadata", metadata != nil),
		zap.Bool("isBlock", metadata != nil && metadata.isFunctionBlock))
	doc := &document{
		URI:       docURI,
		Version:   params.TextDocument.Version,
		Content:   params.TextDocument.Text,
		metadata:  metadata,
		wordChars: lsp.DefaultWordChars,
		tokens:    &tokenCache{},
	}
	s.mu.Lock()
	s.documents[docURI] = doc
	s.mu.Unlock()

	s.publishDiagnostics(ctx, docURI, params.TextDocument.Text)

	return nil
}

// DidChange handles document changes.
func (s *Server) DidChange(
	_ context.Context,
	params *protocol.DidChangeTextDocumentParams,
) error {
	docURI := params.TextDocument.URI
	s.cfg.L.Debug("Document changed", zap.String("uri", string(docURI)))

	s.mu.Lock()
	doc, ok := s.documents[docURI]
	if !ok {
		s.mu.Unlock()
		return nil
	}
	for _, change := range params.ContentChanges {
		doc.Content = lsp.ApplyIncrementalChange(doc.Content, change)
	}
	doc.Version = params.TextDocument.Version
	s.mu.Unlock()

	if err := s.analyses.Trigger(docURI); err != nil {
		// A notification handler error fails the jsonrpc2 v1 connection.
		s.cfg.L.Debug("dropped the analysis of a change", zap.Error(err))
	}
	return nil
}

// DidSave handles document save - force-flushes any pending analysis.
func (s *Server) DidSave(
	ctx context.Context,
	params *protocol.DidSaveTextDocumentParams,
) error {
	docURI := params.TextDocument.URI
	s.cfg.L.Debug("Document saved", zap.String("uri", string(docURI)))

	s.mu.RLock()
	doc, ok := s.documents[docURI]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	// A change after the read schedules a new analysis, so its content gets one.
	s.analyses.Forget(docURI)
	s.mu.RLock()
	content := doc.Content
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
	s.cfg.L.Debug("Document closed", zap.String("uri", string(docURI)))

	s.mu.Lock()
	_, ok := s.documents[docURI]
	delete(s.documents, docURI)
	s.mu.Unlock()

	if ok {
		s.analyses.Forget(docURI)
	}

	// A notification handler error fails the jsonrpc2 v1 connection; log it instead.
	if err := s.client.PublishDiagnostics(ctx, &protocol.PublishDiagnosticsParams{
		URI:         docURI,
		Diagnostics: []protocol.Diagnostic{},
	}); err != nil {
		s.cfg.L.Error(
			"failed to clear diagnostics",
			zap.Error(err),
			zap.String("uri", string(docURI)),
		)
	}
	return nil
}

func (s *Server) runAnalysis(
	ctx context.Context,
	doc *document,
	docURI uri.URI,
) {
	if ctx.Err() != nil {
		return
	}

	s.mu.RLock()
	content := doc.Content
	meta := *doc.metadata
	generation := s.generation
	s.mu.RUnlock()

	pDiagnostics, docIR, docDiag := s.analyze(ctx, docURI, content, meta, doc.tokens)
	if ctx.Err() != nil {
		return
	}
	if !s.storeAnalysis(doc, docURI, content, generation, docIR, docDiag) {
		return
	}
	s.sendDiagnostics(ctx, docURI, pDiagnostics)
	select {
	case s.refreshes <- struct{}{}:
	default:
	}
}

// storeAnalysis sets the analysis of content on doc, and returns false without a change
// when doc closed, or its content or the external state changed after the analysis read
// them. The analysis of the new state publishes its own diagnostics.
func (s *Server) storeAnalysis(
	doc *document,
	docURI uri.URI,
	content string,
	generation uint64,
	docIR ir.IR,
	docDiag diagnostics.Diagnostics,
) bool {
	// Lex content here instead of in the next request by position.
	doc.tokens.of(content)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.documents[docURI] != doc ||
		doc.Content != content ||
		s.generation != generation {
		return false
	}
	doc.IR = docIR
	doc.Diagnostics = docDiag
	doc.analyzed = content
	return true
}

func (s *Server) sendDiagnostics(
	ctx context.Context,
	docURI uri.URI,
	pDiagnostics []protocol.Diagnostic,
) {
	if err := s.client.PublishDiagnostics(ctx, &protocol.PublishDiagnosticsParams{
		URI:         docURI,
		Diagnostics: pDiagnostics,
	}); err != nil && !errors.IsAny(err, io.ErrClosedPipe, context.Canceled) {
		s.cfg.L.Error(
			"failed to publish diagnostics",
			zap.Error(err),
			zap.String("uri", string(docURI)),
		)
	}
}

func (s *Server) refreshSemanticTokens(ctx context.Context) {
	if s.client == nil || !s.semanticTokensRefreshable.Load() {
		return
	}
	if err := s.client.SemanticTokensRefresh(ctx); err != nil &&
		!errors.IsAny(err, io.ErrClosedPipe, context.Canceled) {
		s.cfg.L.Warn("failed to refresh semantic tokens", zap.Error(err))
	}
}

// recoverAnalysis recovers a panic in analysis, logs it, and calls onPanic with
// ErrAnalysisPanic. Callers must defer it directly, since recover only works there.
func (s *Server) recoverAnalysis(onPanic func(error)) {
	r := recover()
	if r == nil {
		return
	}
	s.cfg.L.Error(
		"recovered from panic in Arc analysis",
		zap.Any("panic", r),
		zap.ByteString("stack", debug.Stack()),
	)
	s.cfg.FaultGuard.Check(r)
	onPanic(ErrAnalysisPanic)
}

// analyze performs parse+analyze on the content of the document at docURI, whose lexed
// tokens tokens caches, and returns protocol diagnostics, the resulting IR, and the raw
// diagnostics. It does NOT mutate any Document fields. A panic in analysis becomes an
// error diagnostic, as analysis runs on goroutines that nothing else recovers.
func (s *Server) analyze(
	ctx context.Context,
	docURI uri.URI,
	content string,
	meta documentMetadata,
	tokens *tokenCache,
) (pDiagnostics []protocol.Diagnostic, docIR ir.IR, docDiag diagnostics.Diagnostics) {
	defer s.recoverAnalysis(func(err error) {
		pDiagnostics, docIR, docDiag = failedAnalysis(err)
	})
	s.cfg.L.Debug("analyzing program")
	cfg := parser.Config{}
	if meta.isFunctionBlock {
		return s.analyzeFunctionBlock(ctx, docURI, content, cfg, tokens)
	}
	return s.analyzeProgram(ctx, docURI, content, meta.isModule, cfg, tokens)
}

// failedAnalysis returns the result of an analysis that err stopped: one error
// diagnostic and no IR.
func failedAnalysis(err error) ([]protocol.Diagnostic, ir.IR, diagnostics.Diagnostics) {
	docDiag := failure(err)
	return translateDiagnostics(docDiag, ""), ir.IR{}, docDiag
}

// failure returns the one error diagnostic of err.
func failure(err error) diagnostics.Diagnostics {
	return diagnostics.Diagnostics{{
		Severity: protocol.DiagnosticSeverityError,
		Message:  err.Error(),
	}}
}

// documentRoot returns the root and the check of an analysis of the document at docURI.
func (s *Server) documentRoot(
	ctx context.Context,
	docURI uri.URI,
) (*symbol.Symbol, Check, error) {
	if s.cfg.NewDocumentRoot == nil {
		return s.cfg.NewRoot(), nil, nil
	}
	return s.cfg.NewDocumentRoot(ctx, docURI)
}

// analyzeFunctionBlock analyzes content as the body of a function block.
func (s *Server) analyzeFunctionBlock(
	ctx context.Context,
	docURI uri.URI,
	content string,
	cfg parser.Config,
	tokens *tokenCache,
) ([]protocol.Diagnostic, ir.IR, diagnostics.Diagnostics) {
	t, parseDiag := parser.ParseBody(content, cfg)
	if t == nil {
		docDiag := *parser.UnwrapDiagnostics(parseDiag, content)
		return translateDiagnostics(docDiag, content), ir.IR{}, docDiag
	}
	root, check, err := s.documentRoot(ctx, docURI)
	if err != nil {
		return failedAnalysis(err)
	}
	analyze := func(root *symbol.Symbol) (ir.IR, diagnostics.Diagnostics) {
		aCtx := acontext.NewRoot(ctx, t, root).WithConfig(cfg)
		if parseDiag != nil {
			*aCtx.Diagnostics = append(*aCtx.Diagnostics, *parseDiag...)
		}
		statement.AnalyzeFunctionBody(aCtx)
		return ir.IR{Symbols: aCtx.Scope},
			*parser.UnwrapDiagnostics(aCtx.Diagnostics, content)
	}
	docIR, docDiag := analyze(root)
	if check != nil && docDiag.Ok() {
		docDiag = append(
			docDiag,
			checkAnalysis(ctx, check, tokens, content, docIR, true, analyze)...,
		)
	}
	return translateDiagnostics(docDiag, content), docIR, docDiag
}

// analyzeProgram analyzes content as a program, or as a module when module is true.
func (s *Server) analyzeProgram(
	ctx context.Context,
	docURI uri.URI,
	content string,
	module bool,
	cfg parser.Config,
	tokens *tokenCache,
) ([]protocol.Diagnostic, ir.IR, diagnostics.Diagnostics) {
	t, diag := text.Parse(text.Text{Raw: content}, cfg)
	if t.AST == nil {
		return translateDiagnostics(*diag, content), ir.IR{}, *diag
	}
	root, check, err := s.documentRoot(ctx, docURI)
	if err != nil {
		return failedAnalysis(err)
	}
	analyze := func(root *symbol.Symbol) (ir.IR, diagnostics.Diagnostics) {
		analyze := text.Analyze
		if module {
			analyze = text.AnalyzeModule
		}
		docIR, analysisDiag := analyze(ctx, t, root, cfg)
		var docDiag diagnostics.Diagnostics
		if diag != nil {
			docDiag = append(docDiag, *diag...)
		}
		if analysisDiag != nil {
			docDiag = append(docDiag, *analysisDiag...)
		}
		return docIR, docDiag
	}
	docIR, docDiag := analyze(root)
	if check != nil && docDiag.Ok() {
		docDiag = append(
			docDiag,
			checkAnalysis(ctx, check, tokens, content, docIR, false, analyze)...,
		)
	}
	if len(docDiag) == 0 {
		return nil, docIR, nil
	}
	return translateDiagnostics(docDiag, content), docIR, docDiag
}

// checkAnalysis returns the diagnostics of check. analysis is the analysis of content,
// a block when block is true, tokens holds the tokens of content, and analyze analyzes
// content with a root.
func checkAnalysis(
	ctx context.Context,
	check Check,
	tokens *tokenCache,
	content string,
	analysis ir.IR,
	block bool,
	analyze func(*symbol.Symbol) (ir.IR, diagnostics.Diagnostics),
) diagnostics.Diagnostics {
	err := check(ctx, Analysis{
		Locate: func(name string) []protocol.Range {
			return channelReads(ctx, tokens.of(content), analysis, block, name)
		},
		Analyze: func(root *symbol.Symbol) diagnostics.Diagnostics {
			_, diag := analyze(root)
			return diag
		},
	})
	if err == nil {
		return nil
	}
	if diag, ok := errors.AsType[*diagnostics.Diagnostics](err); ok {
		return *diag
	}
	return failure(err)
}

// publishDiagnostics synchronously parses and publishes diagnostics. Used for DidOpen,
// DidSave, and republish where immediate feedback is expected.
func (s *Server) publishDiagnostics(
	ctx context.Context,
	docURI uri.URI,
	content string,
) {
	s.mu.RLock()
	doc, ok := s.documents[docURI]
	if !ok {
		s.mu.RUnlock()
		return
	}
	meta := *doc.metadata
	generation := s.generation
	s.mu.RUnlock()

	pDiagnostics, docIR, docDiag := s.analyze(ctx, docURI, content, meta, doc.tokens)
	if s.storeAnalysis(doc, docURI, content, generation, docIR, docDiag) {
		s.sendDiagnostics(ctx, docURI, pDiagnostics)
	}
}

// republishAllDiagnostics re-analyzes and publishes diagnostics for all open documents.
// This is called when external state changes (e.g., channels are created or deleted).
func (s *Server) republishAllDiagnostics(ctx context.Context) {
	s.mu.RLock()
	docs := make(map[uri.URI]string, len(s.documents))
	for docURI, doc := range s.documents {
		docs[docURI] = doc.Content
	}
	s.mu.RUnlock()
	// A document opens only after initialized, so a refresh with none open could reach
	// the client before the initialize result.
	if len(docs) == 0 {
		return
	}
	for docURI, content := range docs {
		if ctx.Err() != nil {
			return
		}
		s.publishDiagnostics(ctx, docURI, content)
	}
	if ctx.Err() != nil {
		return
	}
	s.refreshSemanticTokens(ctx)
}
