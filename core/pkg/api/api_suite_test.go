// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/batch"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var (
	apiLayer *api.Layer
	svc      *service.Layer
	db       *gorp.DB
	node     testutil.Node
	// faultyFS holds the Core's time-series data and fails the operations a spec sets.
	faultyFS *fstestutil.FaultyFS
	// exec runs a batch through the API layer's batch service and the binder's checks,
	// with no refresh of the text index before it.
	exec freighter.UnaryHandler[batch.ExecRequest, batch.ExecResponse]
	// app serves the API layer over HTTP.
	app http.Handler
	// rootToken is the session token of the root user.
	rootToken string
)

func TestAPI(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	faultyFS = fstestutil.WrapFaultyFS(xfs.NewMem())
	kv := DeferClose(memkv.New())
	clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	store := &storage.Layer{
		KV:   kv,
		Gorp: gorp.Wrap(kv),
		TS: DeferCloseContext(
			MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(faultyFS),
				cesium.WithClockKeys(func(
					ctx context.Context,
					n int,
				) ([]cesium.ChannelKey, error) {
					keys, err := clocks.Take(ctx, n)
					return keys.Uint32(), err
				}),
			)),
		),
	}
	StartRun(store.Run)
	node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
	clocks.Bind(node.Channel)
	db = node.DB
	rootCreds := auth.Credentials{Username: "root", Password: "root"}
	svc = MustOpenContext(layer.Open(
		ctx,
		node,
		service.LayerConfig{RootCredentials: rootCreds},
	))
	errs := api.NewErrorCodec()
	apiLayer = MustSucceed(api.NewLayer(api.LayerConfig{
		Service:      svc,
		Distribution: node.Layer,
		Errors:       errs,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           svc.TaskHolders,
		DB:                db,
		RBAC:              svc.RBAC,
		Held:              apiauth.HeldTables(),
	}))
	exec = bind.Write(binder, apiLayer.Batch.Exec)
	router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errs}))
	thttp.Bind(apiLayer, router)
	StartRun(router.Run)
	app = router
	var login session.CreateResponse
	Expect(post("", "/api/v1/auth/session/create", session.CreateRequest{
		Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: rootCreds}},
	}, &login)).To(Succeed())
	rootToken = login.Token
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// post sends req to path over HTTP with the session token and decodes the response into
// res unless res is nil. It returns the error that the response holds.
func post(token, path string, req, res any) error {
	GinkgoHelper()
	httpReq := httptest.NewRequest(
		http.MethodPost,
		path,
		bytes.NewReader(MustSucceed(json.Codec.Encode(req))),
	)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpRes := send(httpReq)
	defer func() { Expect(httpRes.Body.Close()).To(Succeed()) }()
	body := MustSucceed(io.ReadAll(httpRes.Body))
	if httpRes.StatusCode != http.StatusOK {
		var pld errors.Payload
		Expect(json.Codec.Decode(body, &pld)).To(Succeed(), string(body))
		return api.NewErrorCodec().Decode(pld)
	}
	if res != nil {
		Expect(json.Codec.Decode(body, res)).To(Succeed())
	}
	return nil
}

// send sends req to app. The caller closes the body of the response.
func send(req *http.Request) *http.Response {
	GinkgoHelper()
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec.Result()
}

var testSubject = control.Subject{Name: "test_writer"}

// readFrames reads every sample of key as the root user through the frame read route,
// and returns the status and body of the response.
func readFrames(key channel.Key) (int, []byte) {
	GinkgoHelper()
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/frame/read",
		bytes.NewReader(MustSucceed(json.Codec.Encode(apiframer.ReadRequest{
			Keys:       channel.Keys{key},
			TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
		}))),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.synnax.frame")
	req.Header.Set("Authorization", "Bearer "+rootToken)
	res := send(req)
	body := MustSucceed(io.ReadAll(res.Body))
	Expect(res.Body.Close()).To(Succeed())
	return res.StatusCode, body
}

// decodeError decodes the error that the JSON error payload b holds.
func decodeError(b []byte) error {
	GinkgoHelper()
	var pld errors.Payload
	Expect(json.Codec.Decode(b, &pld)).To(Succeed())
	return api.NewErrorCodec().Decode(pld)
}
