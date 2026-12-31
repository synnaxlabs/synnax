// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/api/installation"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// recordedCall is a call that must work between two minor releases, as the first
// release with links sends and answers it. A later release can add a field. Never
// change the record.
type recordedCall struct {
	Path    string           `json:"path"`
	Request jsontext.Value   `json:"request"`
	Answers []jsontext.Value `json:"answers"`
}

// lost returns the path of each value of recorded that now does not hold.
func lost(recorded, now any, path string) []string {
	switch r := recorded.(type) {
	case map[string]any:
		n, ok := now.(map[string]any)
		if !ok {
			return []string{path}
		}
		var all []string
		for name, value := range r {
			held, ok := n[name]
			if !ok {
				all = append(all, path+"."+name)
				continue
			}
			all = append(all, lost(value, held, path+"."+name)...)
		}
		return all
	case []any:
		n, ok := now.([]any)
		if !ok || len(n) != len(r) {
			return []string{path}
		}
		var all []string
		for i := range r {
			all = append(all, lost(r[i], n[i], path+"[]")...)
		}
		return all
	default:
		if recorded != now {
			return []string{path}
		}
		return nil
	}
}

// losses reads recorded as this release does, writes it again, and returns what is
// lost.
func losses[T any](recorded jsontext.Value) []string {
	GinkgoHelper()
	var typed T
	Expect(jsonv2.Unmarshal(recorded, &typed)).To(Succeed(), string(recorded))
	if v, ok := any(typed).(installation.RetrieveResponse); ok &&
		v.Installation != nil {
		Expect(v.Installation.Validate()).To(Succeed(), string(recorded))
	}
	var before, after any
	Expect(jsonv2.Unmarshal(recorded, &before)).To(Succeed())
	Expect(jsonv2.Unmarshal(MustSucceed(jsonv2.Marshal(typed)), &after)).To(Succeed())
	return lost(before, after, "")
}

// checks returns what checks a call with a request of type RQ and an answer of type RS.
func checks[RQ, RS any]() func(recordedCall) {
	return func(c recordedCall) {
		GinkgoHelper()
		Expect(losses[RQ](c.Request)).To(BeEmpty())
		for _, answer := range c.Answers {
			Expect(losses[RS](answer)).To(BeEmpty(), string(answer))
		}
	}
}

var _ = Describe("The calls between two minor releases", func() {
	var file struct {
		Calls []recordedCall `json:"calls"`
	}
	Expect(jsonv2.Unmarshal(
		MustSucceed(os.ReadFile("../../../testdata/link_update/vectors.json")), &file,
	)).To(Succeed())
	record := func(path string) recordedCall {
		GinkgoHelper()
		return MustBeOK(lo.Find(file.Calls, func(c recordedCall) bool {
			return c.Path == path
		}))
	}

	DescribeTable("Should keep each recorded field, its type, and its route",
		func(path string, check func(recordedCall)) {
			check(record(path))
			router := MustSucceed(fhttp.NewRouter(
				fhttp.RouterConfig{Errors: api.NewErrorCodec()},
			))
			thttp.Bind(apiLayer, router)
			res := httptestutil.Serve(router, httptest.NewRequest(
				http.MethodPost, path, http.NoBody,
			))
			Expect(res.StatusCode).ToNot(Equal(http.StatusNotFound))
		},
		Entry("check", "/api/v1/connectivity/check",
			checks[connectivity.CheckRequest, connectivity.CheckResponse]()),
		Entry("log in", "/api/v1/auth/session/create",
			checks[session.CreateRequest, session.CreateResponse]()),
		Entry("renew", "/api/v1/auth/session/renew",
			checks[struct{}, session.RenewResponse]()),
		Entry("log out", "/api/v1/auth/session/delete",
			checks[session.DeleteRequest, struct{}]()),
		Entry("read the state", "/api/v1/installation/retrieve",
			checks[installation.RetrieveRequest, installation.RetrieveResponse]()),
		Entry("update", "/api/v1/installation/update",
			checks[installation.UpdateRequest, struct{}]()),
		Entry("install now", "/api/v1/installation/update/resume",
			checks[installation.ResumeUpdateRequest, struct{}]()),
		Entry("cancel", "/api/v1/installation/update/cancel",
			checks[installation.CancelUpdateRequest, struct{}]()),
	)

	DescribeTable("Should keep the type of each refusal that a link reads",
		func(name string, refusal error) {
			codec := api.NewErrorCodec()
			Expect(codec.Encode(refusal, false).Type).To(Equal(name))
			Expect(codec.Decode(errors.Payload{Type: name, Data: "why"})).
				To(MatchError(refusal))
		},
		Entry("of a key", "sy.auth.invalid-credentials", auth.ErrInvalidCredentials),
		Entry("of a token", "sy.auth.invalid_token", auth.ErrInvalidToken),
		Entry("of an old token", "sy.auth.expired_token", auth.ErrExpiredToken),
	)

	DescribeTable("Should find a change that breaks another release",
		func(now string, want ...string) {
			var before, after any
			Expect(jsonv2.Unmarshal(
				[]byte(`{"a":{"b":1,"c":["x"]}}`), &before,
			)).To(Succeed())
			Expect(jsonv2.Unmarshal([]byte(now), &after)).To(Succeed())
			Expect(lost(before, after, "")).To(ConsistOf(want))
		},
		Entry("not for a new field", `{"a":{"b":1,"c":["x"],"d":2},"e":3}`),
		Entry("a new name", `{"a":{"bee":1,"c":["x"]}}`, ".a.b"),
		Entry("a removed field", `{"a":{"b":1}}`, ".a.c"),
		Entry("another type", `{"a":{"b":"1","c":["x"]}}`, ".a.b"),
		Entry("another type in a list", `{"a":{"b":1,"c":[1]}}`, ".a.c[]"),
	)

	It("Should log in to a Core that answers as recorded", func(ctx SpecContext) {
		coreB := openLinkedCore(ctx, "Core B")
		logins, tokens := make(chan map[string]any, 10), make(chan string, 10)
		coreA := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				if r.URL.Path == "/api/v1/link/connect" {
					tokens <- r.Header.Get("Authorization")
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				var answer map[string]any
				Expect(jsonv2.Unmarshal(record(r.URL.Path).Answers[0], &answer)).
					To(Succeed())
				if r.URL.Path == "/api/v1/auth/session/create" {
					var req map[string]any
					Expect(jsonv2.UnmarshalRead(r.Body, &req)).To(Succeed())
					// A Core gives a session the scope that the login asks for.
					opened, ok := answer["session"].(map[string]any)
					Expect(ok).To(BeTrue())
					opened["scope"] = req["scope"]
					logins <- req
				}
				w.Header().Set("Content-Type", "application/json")
				Expect(jsonv2.MarshalWrite(w, answer)).To(Succeed())
			},
		))
		DeferCleanup(coreA.Close)
		coreB.storeLink(ctx, "Core A", "the API key", dialRoute(coreA.URL))
		Eventually(logins).WithTimeout(10 * time.Second).Should(Receive(Equal(
			map[string]any{
				"proof": map[string]any{"method": "api_key", "key": "the API key"},
				"scope": map[string]any{"name": "Core B", "permissions": []any{}},
			},
		)))
		Eventually(tokens).Should(Receive(Equal("Bearer the token")))
	}, SpecTimeout(time.Minute))
})
