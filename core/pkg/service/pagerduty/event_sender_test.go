// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pagerduty_test

import (
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	pd "github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("HTTPSender", func() {
	var (
		status   int
		reply    string
		length   string
		hang     bool
		received map[string]any
		sender   *pd.HTTPSender
		client   *http.Client
		url      string
	)
	BeforeEach(func() {
		status, reply, length, received = http.StatusAccepted, "", "", nil
		hang = false
		srv := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				Expect(r.Method).To(Equal(http.MethodPost))
				Expect(r.Header.Get("Content-Type")).To(Equal("application/json"))
				body := MustSucceed(io.ReadAll(r.Body))
				Expect(json.Unmarshal(body, &received)).To(Succeed())
				if hang {
					<-r.Context().Done()
					return
				}
				if length != "" {
					w.Header().Set("Content-Length", length)
				}
				w.WriteHeader(status)
				MustSucceed(w.Write([]byte(reply)))
			},
		))
		DeferCleanup(srv.Close)
		url = srv.URL
		client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		sender = MustSucceed(pd.NewHTTPSender(url, client))
	})

	It("Should post the event in the Events API v2 format", func(ctx SpecContext) {
		reply = `{"status":"success","dedup_key":"k1","message":"Event processed"}`
		resp := MustSucceed(sender.SendEvent(ctx, pd.Event{
			RoutingKey: "rk",
			Action:     "trigger",
			DedupKey:   "k1",
			Client:     "Synnax",
			Payload: &pd.Payload{
				Summary:  "Pressure high",
				Source:   "sensor",
				Severity: "error",
				Details:  map[string]any{"value": 12.5},
			},
		}))
		Expect(resp).To(Equal(&pd.Response{
			Status:   "success",
			DedupKey: "k1",
			Message:  "Event processed",
		}))
		Expect(received).To(Equal(map[string]any{
			"routing_key":  "rk",
			"event_action": "trigger",
			"dedup_key":    "k1",
			"client":       "Synnax",
			"payload": map[string]any{
				"summary":        "Pressure high",
				"source":         "sensor",
				"severity":       "error",
				"custom_details": map[string]any{"value": 12.5},
			},
		}))
	})

	It("Should replace invalid UTF-8 in the payload", func(ctx SpecContext) {
		reply = `{"status":"success"}`
		MustSucceed(sender.SendEvent(ctx, pd.Event{
			RoutingKey: "rk",
			Action:     "trigger",
			Payload: &pd.Payload{
				Summary:  "bad \xff byte",
				Source:   "sensor",
				Severity: "error",
				Details:  map[string]any{"raw": "\xfe"},
			},
		}))
		Expect(received).To(HaveKeyWithValue("payload", map[string]any{
			"summary":        "bad � byte",
			"source":         "sensor",
			"severity":       "error",
			"custom_details": map[string]any{"raw": "�"},
		}))
	})

	It("Should omit an empty payload and dedup key", func(ctx SpecContext) {
		reply = `{"status":"success"}`
		MustSucceed(
			sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "resolve"}),
		)
		Expect(received).To(Equal(map[string]any{
			"routing_key":  "rk",
			"event_action": "resolve",
		}))
	})

	It(
		"Should return the reason when PagerDuty rejects the event",
		func(ctx SpecContext) {
			status = http.StatusBadRequest
			reply = `{"status":"invalid event","message":"Event object is invalid","errors":["bad routing key"]}`
			Expect(
				sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"}),
			).
				Error().
				To(MatchError(
					"PagerDuty rejected the event with status 400: invalid event: " +
						"Event object is invalid: bad routing key",
				))
		},
	)

	It(
		"Should return the raw body when a rejection is not JSON",
		func(ctx SpecContext) {
			status = http.StatusBadGateway
			reply = "upstream down"
			Expect(
				sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"}),
			).
				Error().
				To(MatchError(
					"PagerDuty rejected the event with status 502: upstream down",
				))
		},
	)

	It(
		"Should return an error when PagerDuty does not answer in time",
		func(ctx SpecContext) {
			hang = true
			client.Timeout = 50 * time.Millisecond
			Expect(
				sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"}),
			).
				Error().
				To(MatchError(ContainSubstring("Client.Timeout exceeded")))
		},
	)

	It("Should return an error when the response is not JSON", func(ctx SpecContext) {
		reply = "not json"
		Expect(sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"})).
			Error().To(MatchError(ContainSubstring("invalid character 'o'")))
	})

	It(
		"Should return an error when the response body ends early",
		func(ctx SpecContext) {
			reply, length = `{"status":`, "100"
			Expect(
				sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"}),
			).
				Error().
				To(MatchError(ContainSubstring("unexpected EOF")))
		},
	)

	It("Should return an error when the event does not encode", func(ctx SpecContext) {
		Expect(sender.SendEvent(ctx, pd.Event{
			RoutingKey: "rk",
			Action:     "trigger",
			Payload:    &pd.Payload{Details: make(chan int)},
		})).Error().To(MatchError(ContainSubstring("unsupported type: chan int")))
	})

	It("Should return an error when the URL is invalid", func(ctx SpecContext) {
		sender = MustSucceed(pd.NewHTTPSender("://events", client))
		Expect(sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"})).
			Error().To(MatchError(ContainSubstring("missing protocol scheme")))
	})

	It("Should return an error when PagerDuty is unreachable", func(ctx SpecContext) {
		closed := httptest.NewServer(http.NotFoundHandler())
		closed.Close()
		sender = MustSucceed(pd.NewHTTPSender(closed.URL, client))
		Expect(sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"})).
			Error().To(MatchError(func(err error) bool {
			opErr, ok := errors.AsType[*net.OpError](err)
			return ok && opErr.Op == "dial"
		}, "a dial error"))
	})

	Describe("NewHTTPSender", func() {
		It("Should reject an empty URL", func() {
			Expect(pd.NewHTTPSender("", client)).Error().
				To(MatchError(ContainSubstring("url")))
		})

		It("Should reject a nil client", func() {
			Expect(pd.NewHTTPSender(url, nil)).Error().
				To(MatchError(ContainSubstring("client")))
		})
	})
})
