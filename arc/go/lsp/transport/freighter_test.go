// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package transport_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/lsp"
	"github.com/synnaxlabs/arc/lsp/transport"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/observe"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Freighter Transport", func() {
	var (
		server       *lsp.Server
		clientStream *freightertestutil.ClientStream[transport.JSONRPCMessage, transport.JSONRPCMessage]
		ctx          context.Context
		cancel       context.CancelFunc
		errChan      chan error
	)

	sendRequest := func(id int, method string, params any) {
		GinkgoHelper()
		req := map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
		}
		if params != nil {
			req["params"] = params
		}
		content := MustSucceed(json.Marshal(req))
		Expect(clientStream.Send(ctx, transport.JSONRPCMessage{
			Content: string(content),
		})).To(Succeed())
	}

	sendNotification := func(method string, params any) {
		GinkgoHelper()
		req := map[string]any{
			"jsonrpc": "2.0",
			"method":  method,
		}
		if params != nil {
			req["params"] = params
		}
		content := MustSucceed(json.Marshal(req))
		Expect(clientStream.Send(ctx, transport.JSONRPCMessage{
			Content: string(content),
		})).To(Succeed())
	}

	receiveResponse := func(id int) map[string]any {
		GinkgoHelper()
		for {
			msg := MustSucceed(clientStream.Receive(ctx))
			var response map[string]any
			Expect(json.Unmarshal([]byte(msg.Content), &response)).To(Succeed())
			if respID, ok := response["id"]; ok && respID != nil {
				Expect(respID).To(BeEquivalentTo(id))
				return response
			}
		}
	}

	// ctx is derived from context.Background() because it is stored in a shared
	// var and used by helper functions and a goroutine, so it must outlive BeforeEach.
	BeforeEach(func() {
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		DeferCleanup(cancel)
		server = MustSucceed(lsp.New(lsp.Config{
			Instrumentation: alamos.New("test"),
			NewRoot: func() *symbol.Symbol {
				return NewRoot(nil)
			},
		}))
		var serverStream *freightertestutil.ServerStream[transport.JSONRPCMessage, transport.JSONRPCMessage]
		clientStream, serverStream = freightertestutil.NewStreams[transport.JSONRPCMessage, transport.JSONRPCMessage](
			ctx,
		)
		errChan = make(chan error, 1)
		go func() {
			errChan <- transport.ServeFreighter(ctx, transport.Config{
				Server: server,
				Stream: serverStream,
			})
		}()
	})

	AfterEach(func() {
		cancel()
		Eventually(errChan).Should(Receive())
	})

	Describe("Initialize", func() {
		It(
			"Should handle an initialize request and return capabilities",
			func() {
				sendRequest(1, "initialize", map[string]any{
					"clientInfo": map[string]any{"name": "test-client"},
				})
				response := receiveResponse(1)
				result, ok := response["result"].(map[string]any)
				Expect(ok).To(BeTrue())
				Expect(result).To(HaveKey("capabilities"))
			},
		)
	})

	Describe("DidOpen + Hover", func() {
		It(
			"Should handle document open notification followed by hover request",
			func() {
				sendRequest(1, "initialize", map[string]any{
					"clientInfo": map[string]any{"name": "test-client"},
				})
				receiveResponse(1)
				sendNotification("initialized", map[string]any{})
				sendNotification("textDocument/didOpen", map[string]any{
					"textDocument": map[string]any{
						"uri":        "file:///test.arc",
						"languageId": "arc",
						"version":    1,
						"text":       "x := 1\n",
					},
				})
				sendRequest(2, "textDocument/hover", map[string]any{
					"textDocument": map[string]any{"uri": "file:///test.arc"},
					"position":     map[string]any{"line": 0, "character": 0},
				})
				receiveResponse(2)
			},
		)
	})

	Describe("Symbol requests", func() {
		// The TS client probes these methods without checking capabilities; they must
		// answer with an empty result, not method-not-found.
		It(
			"Should return empty results for documentSymbol and workspace/symbol",
			func() {
				sendRequest(1, "initialize", map[string]any{
					"clientInfo": map[string]any{"name": "test-client"},
				})
				receiveResponse(1)
				sendRequest(2, "workspace/symbol", map[string]any{"query": "test"})
				Expect(receiveResponse(2)).ToNot(HaveKey("error"))
				sendRequest(3, "textDocument/documentSymbol", map[string]any{
					"textDocument": map[string]any{"uri": "file:///test.arc"},
				})
				Expect(receiveResponse(3)).ToNot(HaveKey("error"))
			},
		)
	})

	Describe("Multiple sequential requests", func() {
		It(
			"Should handle multiple requests over the same connection",
			func() {
				sendRequest(1, "initialize", map[string]any{
					"clientInfo": map[string]any{"name": "test-client"},
				})
				receiveResponse(1)

				sendRequest(2, "shutdown", nil)
				receiveResponse(2)
			},
		)
	})

	Describe("Notification ordering", func() {
		// Each didChange replaces the span of its predecessor's text, so the edits
		// are only correct when applied in wire order. The formatting probe reveals
		// the server's final content.
		It(
			"Should apply rapid incremental didChange edits in wire order",
			func() {
				sendRequest(1, "initialize", map[string]any{
					"clientInfo": map[string]any{"name": "test-client"},
				})
				receiveResponse(1)
				docURI := "file:///ordering.arc"
				content := "x:=0"
				sendNotification("textDocument/didOpen", map[string]any{
					"textDocument": map[string]any{
						"uri":        docURI,
						"languageId": "arc",
						"version":    1,
						"text":       content,
					},
				})
				for i := 1; i <= 100; i++ {
					next := fmt.Sprintf("x:=%d", 1000+i)
					sendNotification("textDocument/didChange", map[string]any{
						"textDocument": map[string]any{"uri": docURI, "version": i + 1},
						"contentChanges": []map[string]any{{
							"range": map[string]any{
								"start": map[string]any{"line": 0, "character": 0},
								"end": map[string]any{
									"line":      0,
									"character": len(content),
								},
							},
							"text": next,
						}},
					})
					content = next
				}
				sendRequest(2, "textDocument/formatting", map[string]any{
					"textDocument": map[string]any{"uri": docURI},
					"options":      map[string]any{"tabSize": 4, "insertSpaces": true},
				})
				response := receiveResponse(2)
				result, ok := response["result"].([]any)
				Expect(ok).To(BeTrue(), "formatting should return edits")
				Expect(result).To(HaveLen(1))
				edit, ok := result[0].(map[string]any)
				Expect(ok).To(BeTrue())
				Expect(edit["newText"]).To(Equal(formatter.Format(content)))
			},
		)
	})

	Describe("Connection close", func() {
		It("Should exit cleanly when the client stream closes", func() {
			sendRequest(1, "initialize", map[string]any{
				"clientInfo": map[string]any{"name": "test-client"},
			})
			receiveResponse(1)
			Expect(clientStream.CloseSend()).To(Succeed())
		})
	})

	Describe("Eager client", func() {
		// Pins the streamAdapter ready gate: a notification queued before
		// ServeFreighter starts must not reach a handler until SetClient has wired the
		// client, or publishDiagnostics would panic on a nil client.
		It(
			"Should publish diagnostics for a didOpen queued before the server starts",
			func() {
				eagerCtx, eagerCancel := context.WithTimeout(
					context.Background(),
					5*time.Second,
				)
				defer eagerCancel()
				eagerServer := MustSucceed(lsp.New(lsp.Config{
					Instrumentation: alamos.New("eager"),
					NewRoot:         func() *symbol.Symbol { return NewRoot(nil) },
				}))
				eagerClient, eagerStream := freightertestutil.NewStreams[transport.JSONRPCMessage, transport.JSONRPCMessage](
					eagerCtx,
					1,
				)
				content := MustSucceed(json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"method":  "textDocument/didOpen",
					"params": map[string]any{
						"textDocument": map[string]any{
							"uri":        "file:///eager.arc",
							"languageId": "arc",
							"version":    1,
							"text":       "func broken( {",
						},
					},
				}))
				Expect(eagerClient.Send(ctx, transport.JSONRPCMessage{
					Content: string(content),
				})).To(Succeed())
				eagerErr := make(chan error, 1)
				go func() {
					eagerErr <- transport.ServeFreighter(eagerCtx, transport.Config{
						Server: eagerServer,
						Stream: eagerStream,
					})
				}()
				for {
					msg := MustSucceed(eagerClient.Receive(ctx))
					var note map[string]any
					Expect(json.Unmarshal([]byte(msg.Content), &note)).To(Succeed())
					if note["method"] == "textDocument/publishDiagnostics" {
						break
					}
				}
				eagerCancel()
				Eventually(eagerErr).Should(Receive())
			},
		)
	})

	Describe("JSONRPCMessage", func() {
		Describe("Decoding", func() {
			It("Should unmarshal valid JSON object", func() {
				var msg transport.JSONRPCMessage
				input := `{"content":"test message"}`
				Expect(json.Unmarshal([]byte(input), &msg)).To(Succeed())
				Expect(msg.Content).To(Equal("test message"))
			})
			It("Should reject a JSON value that is not an object", func() {
				var msg transport.JSONRPCMessage
				Expect(json.Unmarshal([]byte(`"raw string content"`), &msg)).
					To(MatchError(ContainSubstring("unmarshal JSON string into Go")))
			})
			It("Should handle empty object", func() {
				var msg transport.JSONRPCMessage
				input := `{}`
				Expect(json.Unmarshal([]byte(input), &msg)).To(Succeed())
				Expect(msg.Content).To(Equal(""))
			})
		})
	})
})

// contractStream flags a Send that is still in flight, or starts, after
// ServeFreighter has returned. Freighter streams are single-writer: once the
// handler exits, Freighter writes its own teardown frames, so any later Send is a
// contract violation that panics the real websocket transport.
type contractStream struct {
	freighter.ServerStream[transport.JSONRPCMessage, transport.JSONRPCMessage]
	returned atomic.Bool
	violated atomic.Bool
	attempts atomic.Int64
	inFlight atomic.Int64
}

func (c *contractStream) Send(
	ctx context.Context,
	msg transport.JSONRPCMessage,
) error {
	c.attempts.Add(1)
	c.inFlight.Add(1)
	defer c.inFlight.Add(-1)
	if c.returned.Load() {
		c.violated.Store(true)
	}
	err := c.ServerStream.Send(ctx, msg)
	if c.returned.Load() {
		c.violated.Store(true)
	}
	return err
}

var _ = Describe("Teardown", func() {
	var (
		tCtx     context.Context
		tCancel  context.CancelFunc
		external observe.Observer[struct{}]
		client   *freightertestutil.ClientStream[transport.JSONRPCMessage, transport.JSONRPCMessage]
		stream   *contractStream
		errs     chan error
		drained  chan struct{}
	)

	initialize := func() {
		GinkgoHelper()
		content := MustSucceed(json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params":  map[string]any{"clientInfo": map[string]any{"name": "t"}},
		}))
		Expect(client.Send(tCtx, transport.JSONRPCMessage{
			Content: string(content),
		})).To(Succeed())
		MustSucceed(client.Receive(tCtx))
	}

	openDoc := func() {
		GinkgoHelper()
		content := MustSucceed(json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/didOpen",
			"params": map[string]any{
				"textDocument": map[string]any{
					"uri":        "file:///teardown.arc",
					"languageId": "arc",
					"version":    1,
					"text":       "x := 1\n",
				},
			},
		}))
		Expect(client.Send(tCtx, transport.JSONRPCMessage{
			Content: string(content),
		})).To(Succeed())
	}

	receiveDiagnostics := func() {
		GinkgoHelper()
		Eventually(func() bool {
			msg := MustSucceed(client.Receive(tCtx))
			var note map[string]any
			Expect(json.Unmarshal([]byte(msg.Content), &note)).To(Succeed())
			return note["method"] == "textDocument/publishDiagnostics"
		}).Should(BeTrue())
	}

	changeDoc := func() {
		GinkgoHelper()
		content := MustSucceed(json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/didChange",
			"params": map[string]any{
				"textDocument": map[string]any{
					"uri":     "file:///teardown.arc",
					"version": 2,
				},
				"contentChanges": []map[string]any{{"text": "x := 2\n"}},
			},
		}))
		Expect(client.Send(tCtx, transport.JSONRPCMessage{
			Content: string(content),
		})).To(Succeed())
	}

	// expectCleanTeardown drops the connection while a write is in flight, and expects
	// no write once ServeFreighter returns.
	expectCleanTeardown := func() {
		GinkgoHelper()
		Expect(client.CloseSend()).To(Succeed())
		// Drain the blocked write so a fenced teardown can complete. The delay
		// leaves the write in flight across the disconnect, which is the window an
		// unfenced teardown returns in.
		drained = make(chan struct{})
		go func(
			c *freightertestutil.ClientStream[transport.JSONRPCMessage, transport.JSONRPCMessage],
			done chan<- struct{},
		) {
			defer close(done)
			time.Sleep(50 * time.Millisecond)
			for {
				if _, err := c.Receive(tCtx); err != nil {
					return
				}
			}
		}(client, drained)
		Eventually(errs).Should(Receive())
		Eventually(stream.inFlight.Load).Should(BeZero())
		Expect(stream.violated.Load()).To(BeFalse())
	}

	BeforeEach(func() {
		tCtx, tCancel = context.WithTimeout(context.Background(), 10*time.Second)
		DeferCleanup(tCancel)
		external = observe.New[struct{}]()
		server := MustSucceed(lsp.New(lsp.Config{
			Instrumentation:  alamos.New("teardown"),
			NewRoot:          func() *symbol.Symbol { return NewRoot(nil) },
			OnExternalChange: external,
			DebounceDelay:    time.Millisecond,
		}))
		var serverStream *freightertestutil.ServerStream[transport.JSONRPCMessage, transport.JSONRPCMessage]
		client, serverStream = freightertestutil.NewStreams[transport.JSONRPCMessage, transport.JSONRPCMessage](
			tCtx,
			0,
		)
		stream = &contractStream{ServerStream: serverStream}
		errs = make(chan error, 1)
		drained = nil
		go func() {
			err := transport.ServeFreighter(tCtx, transport.Config{
				Server: server,
				Stream: stream,
			})
			stream.returned.Store(true)
			errs <- err
		}()
	})

	AfterEach(func() {
		tCancel()
		Eventually(stream.returned.Load).Should(BeTrue())
		if drained != nil {
			Eventually(drained).Should(BeClosed())
		}
	})

	It("drains an in-flight republish write before returning", func() {
		initialize()
		openDoc()
		receiveDiagnostics()
		// The unbuffered stream blocks the republish write until the client
		// receives, holding a Send in flight across the disconnect below.
		attemptsBefore := stream.attempts.Load()
		external.Notify(tCtx, struct{}{})
		Eventually(func() int64 {
			return stream.attempts.Load()
		}).Should(BeNumerically(">", attemptsBefore))
		expectCleanTeardown()
	})

	It("Should publish the diagnostics of a debounced change", func() {
		initialize()
		openDoc()
		receiveDiagnostics()
		changeDoc()
		receiveDiagnostics()
		Expect(client.CloseSend()).To(Succeed())
		Eventually(errs).Should(Receive())
	})

	It("Should drain the write of a debounced analysis before it returns", func() {
		initialize()
		openDoc()
		receiveDiagnostics()
		before := stream.attempts.Load()
		changeDoc()
		Eventually(stream.attempts.Load).Should(BeNumerically(">", before))
		expectCleanTeardown()
	})

	It("stops observing external changes after the connection drops", func() {
		initialize()
		Expect(client.CloseSend()).To(Succeed())
		Eventually(errs).Should(Receive())
		attempts := stream.attempts.Load()
		external.Notify(tCtx, struct{}{})
		Consistently(func() int64 {
			return stream.attempts.Load()
		}).Should(Equal(attempts))
		Expect(stream.violated.Load()).To(BeFalse())
	})
})

var _ = Describe("Transport Failure Modes", func() {
	var fCtx context.Context

	BeforeEach(func() {
		var cancel context.CancelFunc
		fCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		DeferCleanup(cancel)
	})

	serve := func(maxLen int) (
		*freightertestutil.ClientStream[transport.JSONRPCMessage, transport.JSONRPCMessage],
		chan error,
	) {
		GinkgoHelper()
		server := MustSucceed(lsp.New(lsp.Config{
			Instrumentation: alamos.New("failure"),
			NewRoot:         func() *symbol.Symbol { return NewRoot(nil) },
		}))
		client, stream := freightertestutil.NewStreams[transport.JSONRPCMessage, transport.JSONRPCMessage](
			fCtx,
			1,
		)
		errs := make(chan error, 1)
		go func() {
			errs <- transport.ServeFreighter(fCtx, transport.Config{
				Server:           server,
				Stream:           stream,
				MaxContentLength: maxLen,
			})
		}()
		return client, errs
	}

	It("Should reject a config missing the server and stream", func(ctx SpecContext) {
		Expect(
			transport.ServeFreighter(ctx),
		).To(MatchError(ContainSubstring("must be non-nil")))
	})

	It(
		"Should fail the connection when an incoming message exceeds the max length",
		func() {
			client, errs := serve(8)
			Expect(client.Send(fCtx, transport.JSONRPCMessage{
				Content: `{"jsonrpc":"2.0","method":"initialized","params":{}}`,
			})).To(Succeed())
			Eventually(errs, 10*time.Second).Should(
				Receive(MatchError(ContainSubstring("content length"))),
			)
		},
	)

	It("Should fail the connection on a malformed JSON payload", func() {
		client, errs := serve(transport.DefaultMaxContentLength)
		Expect(
			client.Send(fCtx, transport.JSONRPCMessage{Content: "{not json"}),
		).To(Succeed())
		Eventually(errs, 10*time.Second).Should(
			Receive(MatchError(ContainSubstring("parse error"))),
		)
	})

	It("Should fail the connection when a response exceeds the max length", func() {
		client, errs := serve(150)
		content := MustSucceed(json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params":  map[string]any{"clientInfo": map[string]any{"name": "t"}},
		}))
		Expect(
			client.Send(fCtx, transport.JSONRPCMessage{Content: string(content)}),
		).To(Succeed())
		Eventually(errs, 10*time.Second).Should(
			Receive(MatchError(ContainSubstring("content length"))),
		)
	})
})
