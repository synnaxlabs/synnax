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
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	pd "github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("HTTPSender", func() {
	var (
		status   int
		reply    string
		received map[string]any
		sender   pd.HTTPSender
	)
	BeforeEach(func() {
		status, reply, received = http.StatusAccepted, "", nil
		srv := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				Expect(r.Method).To(Equal(http.MethodPost))
				Expect(r.Header.Get("Content-Type")).To(Equal("application/json"))
				body := MustSucceed(io.ReadAll(r.Body))
				Expect(json.Unmarshal(body, &received)).To(Succeed())
				w.WriteHeader(status)
				MustSucceed(w.Write([]byte(reply)))
			},
		))
		DeferCleanup(srv.Close)
		sender = pd.HTTPSender{
			URL: srv.URL,
			Client: &http.Client{
				Transport: &http.Transport{DisableKeepAlives: true},
			},
		}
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
		"Should return the status and body when PagerDuty rejects the event",
		func(ctx SpecContext) {
			status = http.StatusBadRequest
			reply = `{"status":"invalid event","errors":["bad routing key"]}`
			Expect(
				sender.SendEvent(ctx, pd.Event{RoutingKey: "rk", Action: "trigger"}),
			).
				Error().
				To(MatchError(
					`PagerDuty returned status 400: {"status":"invalid event","errors":["bad routing key"]}`,
				))
		},
	)
})
