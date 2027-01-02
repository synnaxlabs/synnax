// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	fhttp "github.com/synnaxlabs/freighter/http"
	fhttptestutil "github.com/synnaxlabs/freighter/http/testutil"
	"github.com/synnaxlabs/synnax/pkg/api"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	apiapikey "github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	apioidc "github.com/synnaxlabs/synnax/pkg/api/auth/oidc"
	apipassword "github.com/synnaxlabs/synnax/pkg/api/auth/password"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/api/connectivity"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	apilicense "github.com/synnaxlabs/synnax/pkg/api/license"
	apirack "github.com/synnaxlabs/synnax/pkg/api/rack"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func openLicensed(
	ctx SpecContext,
	creds auth.Credentials,
	cfgs ...distribution.LayerConfig,
) (*api.Layer, *service.Layer) {
	GinkgoHelper()
	return openLicensedOn(ctx, testutil.NewNode(ctx, cfgs...), creds)
}

func openLicensedOn(
	ctx SpecContext,
	node testutil.Node,
	creds auth.Credentials,
) (*api.Layer, *service.Layer) {
	GinkgoHelper()
	signer := svctestutil.NewSigner()
	lic := svctestutil.NewLicense()
	key := append([]byte("license/"), lic.Jti.String()...)
	Expect(node.Layer.DB.KV().Set(ctx, key, []byte(signer.Sign(lic)))).To(Succeed())
	sec := MustSucceed(security.NewProvider(security.ProviderConfig{
		Insecure: new(true),
	}))
	svc := MustOpenContext(service.OpenLayer(ctx, service.LayerConfig{
		Distribution:       node.Layer,
		Security:           sec,
		Storage:            node.Storage,
		RootCredentials:    creds,
		License:            license.ServiceConfig{Anchors: signer.Anchors},
		SecretsKey:         secret.NewEncryptionKey(),
		WeakPasswordHashes: new(true),
	}))
	return MustSucceed(api.NewLayer(api.LayerConfig{
		Service:      svc,
		Distribution: node.Layer,
		Errors:       api.NewErrorCodec(),
	})), svc
}

func bindRouter(layer *api.Layer, cfgs ...fhttp.RouterConfig) *fhttp.Router {
	GinkgoHelper()
	router := MustSucceed(fhttp.NewRouter(
		append([]fhttp.RouterConfig{{Errors: layer.Errors()}}, cfgs...)...,
	))
	thttp.Bind(layer, router)
	return router
}

func postJSON(
	app http.Handler,
	path string,
	headers map[string]string,
	body any,
) httptestutil.Response {
	GinkgoHelper()
	req := httptest.NewRequest(
		http.MethodPost,
		path,
		bytes.NewReader(MustSucceed(json.Marshal(body))),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if host, ok := headers["Host"]; ok {
		req.Host = host
	}
	return httptestutil.Serve(app, req)
}

// A browser sends back the name and value only, for every Core on the host.
func withCookie(host string, cs ...*http.Cookie) map[string]string {
	pairs := lo.Map(cs, func(c *http.Cookie, _ int) string {
		return c.Name + "=" + c.Value
	})
	return map[string]string{
		"Host":   host,
		"Cookie": strings.Join(pairs, "; "),
	}
}

var _ = Describe("HTTP", func() {
	Describe("Bind", func() {
		var app *fhttp.Router
		BeforeEach(func() {
			errs := api.NewErrorCodec()
			app = MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errs}))
			thttp.Bind(apiLayer, app)
		})

		DescribeTable("Should register a route for each API endpoint",
			func(method, path string) {
				res := httptestutil.Serve(app, httptest.NewRequest(method, path, nil))
				Expect(res.StatusCode).ToNot(Equal(http.StatusNotFound))
			},
			Entry(
				"unary auth session create",
				http.MethodPost,
				"/api/v1/auth/session/create",
			),
			Entry(
				"unary invite create",
				http.MethodPost,
				"/api/v1/auth/oidc/invite/create",
			),
			Entry(
				"unary invite retrieve",
				http.MethodPost,
				"/api/v1/auth/oidc/invite/retrieve",
			),
			Entry(
				"unary invite delete",
				http.MethodPost,
				"/api/v1/auth/oidc/invite/delete",
			),
			Entry(
				"unary invite redeem",
				http.MethodPost,
				"/api/v1/auth/oidc/invite/redeem",
			),
			Entry(
				"unary invite redeem with password",
				http.MethodPost,
				"/api/v1/auth/oidc/invite/redeem-password",
			),
			Entry("unary channel create", http.MethodPost, "/api/v1/channel/create"),
			Entry(
				"unary installation log retrieve",
				http.MethodPost,
				"/api/v1/installation/log/retrieve",
			),
			Entry(
				"unary installation support file",
				http.MethodPost,
				"/api/v1/installation/support-file",
			),
			Entry(
				"unary installation restart",
				http.MethodPost,
				"/api/v1/installation/restart",
			),
			Entry(
				"unary channel count limited",
				http.MethodPost,
				"/api/v1/channel/count-limited",
			),
			Entry("unary frame delete", http.MethodPost, "/api/v1/frame/delete"),
			Entry(
				"unary frame delete outside ranges",
				http.MethodPost,
				"/api/v1/frame/delete/outside-ranges",
			),
			Entry("unary frame read", http.MethodPost, "/api/v1/frame/read"),
			Entry(
				"unary frame time ranges",
				http.MethodPost,
				"/api/v1/frame/times-with-data",
			),
			Entry("stream frame writer", http.MethodGet, "/api/v1/frame/write"),
			Entry("unary task dispatch", http.MethodPost, "/api/v1/task/dispatch"),
			Entry("unary task provision", http.MethodPost, "/api/v1/task/provision"),
			Entry("unary rack dispatch", http.MethodPost, "/api/v1/rack/dispatch"),
			Entry(
				"unary rack log retrieve",
				http.MethodPost,
				"/api/v1/rack/log/retrieve",
			),
			Entry(
				"unary rack update request",
				http.MethodPost,
				"/api/v1/rack/update/request",
			),
			Entry(
				"unary rack update retrieve",
				http.MethodPost,
				"/api/v1/rack/update/retrieve",
			),
			Entry(
				"unary NI device create",
				http.MethodPost,
				"/api/v1/ni/device/create",
			),
			Entry(
				"unary NI device retrieve",
				http.MethodPost,
				"/api/v1/ni/device/retrieve",
			),
			Entry(
				"unary NI device dispatch",
				http.MethodPost,
				"/api/v1/ni/device/dispatch",
			),
			Entry(
				"unary NI device delete",
				http.MethodPost,
				"/api/v1/ni/device/delete",
			),
			Entry(
				"unary NI chassis create",
				http.MethodPost,
				"/api/v1/ni/chassis/create",
			),
			Entry(
				"unary NI chassis retrieve",
				http.MethodPost,
				"/api/v1/ni/chassis/retrieve",
			),
			Entry(
				"unary NI chassis dispatch",
				http.MethodPost,
				"/api/v1/ni/chassis/dispatch",
			),
			Entry(
				"unary NI chassis delete",
				http.MethodPost,
				"/api/v1/ni/chassis/delete",
			),
			Entry(
				"unary OPC UA server retrieve",
				http.MethodPost,
				"/api/v1/opcua/server/retrieve",
			),
			Entry(
				"unary MQTT broker create",
				http.MethodPost,
				"/api/v1/mqtt/broker/create",
			),
			Entry(
				"unary MQTT broker retrieve",
				http.MethodPost,
				"/api/v1/mqtt/broker/retrieve",
			),
			Entry(
				"unary Logix controller create",
				http.MethodPost,
				"/api/v1/logix/controller/create",
			),
			Entry(
				"unary Logix controller retrieve",
				http.MethodPost,
				"/api/v1/logix/controller/retrieve",
			),
			Entry(
				"unary Modbus server create",
				http.MethodPost,
				"/api/v1/modbus/server/create",
			),
			Entry(
				"unary Modbus server retrieve",
				http.MethodPost,
				"/api/v1/modbus/server/retrieve",
			),
			Entry(
				"unary OPC UA server create",
				http.MethodPost,
				"/api/v1/opcua/server/create",
			),
			Entry(
				"unary OPC UA server dispatch",
				http.MethodPost,
				"/api/v1/opcua/server/dispatch",
			),
			Entry(
				"unary OPC UA server delete",
				http.MethodPost,
				"/api/v1/opcua/server/delete",
			),
			Entry(
				"unary HTTP server create",
				http.MethodPost,
				"/api/v1/http/server/create",
			),
			Entry(
				"unary HTTP server retrieve",
				http.MethodPost,
				"/api/v1/http/server/retrieve",
			),
			Entry(
				"unary LabJack device create",
				http.MethodPost,
				"/api/v1/labjack/device/create",
			),
			Entry(
				"unary LabJack device retrieve",
				http.MethodPost,
				"/api/v1/labjack/device/retrieve",
			),
			Entry(
				"unary LabJack device dispatch",
				http.MethodPost,
				"/api/v1/labjack/device/dispatch",
			),
			Entry(
				"unary LabJack device delete",
				http.MethodPost,
				"/api/v1/labjack/device/delete",
			),
			Entry(
				"unary TCP server create",
				http.MethodPost,
				"/api/v1/tcp/server/create",
			),
			Entry(
				"unary TCP server retrieve",
				http.MethodPost,
				"/api/v1/tcp/server/retrieve",
			),
			Entry(
				"unary TCP server dispatch",
				http.MethodPost,
				"/api/v1/tcp/server/dispatch",
			),
			Entry(
				"unary TCP server delete",
				http.MethodPost,
				"/api/v1/tcp/server/delete",
			),
			Entry(
				"unary UDP socket create",
				http.MethodPost,
				"/api/v1/udp/socket/create",
			),
			Entry(
				"unary UDP socket retrieve",
				http.MethodPost,
				"/api/v1/udp/socket/retrieve",
			),
			Entry(
				"unary UDP socket dispatch",
				http.MethodPost,
				"/api/v1/udp/socket/dispatch",
			),
			Entry(
				"unary UDP socket delete",
				http.MethodPost,
				"/api/v1/udp/socket/delete",
			),
			Entry(
				"unary serial port create",
				http.MethodPost,
				"/api/v1/serial/port/create",
			),
			Entry(
				"unary serial port retrieve",
				http.MethodPost,
				"/api/v1/serial/port/retrieve",
			),
			Entry(
				"unary serial port dispatch",
				http.MethodPost,
				"/api/v1/serial/port/dispatch",
			),
			Entry(
				"unary serial port delete",
				http.MethodPost,
				"/api/v1/serial/port/delete",
			),
			Entry("unary CAN bus create", http.MethodPost, "/api/v1/can/bus/create"),
			Entry(
				"unary CAN bus retrieve",
				http.MethodPost,
				"/api/v1/can/bus/retrieve",
			),
			Entry(
				"unary CAN bus dispatch",
				http.MethodPost,
				"/api/v1/can/bus/dispatch",
			),
			Entry("unary CAN bus delete", http.MethodPost, "/api/v1/can/bus/delete"),
			Entry(
				"unary WebSocket server create",
				http.MethodPost,
				"/api/v1/websocket/server/create",
			),
			Entry(
				"unary WebSocket server retrieve",
				http.MethodPost,
				"/api/v1/websocket/server/retrieve",
			),
			Entry(
				"unary WebSocket server dispatch",
				http.MethodPost,
				"/api/v1/websocket/server/dispatch",
			),
			Entry(
				"unary WebSocket server delete",
				http.MethodPost,
				"/api/v1/websocket/server/delete",
			),
			Entry(
				"unary RTSP camera create",
				http.MethodPost,
				"/api/v1/rtsp/camera/create",
			),
			Entry(
				"unary RTSP camera retrieve",
				http.MethodPost,
				"/api/v1/rtsp/camera/retrieve",
			),
			Entry(
				"unary RTSP camera dispatch",
				http.MethodPost,
				"/api/v1/rtsp/camera/dispatch",
			),
			Entry(
				"unary RTSP camera delete",
				http.MethodPost,
				"/api/v1/rtsp/camera/delete",
			),
			Entry(
				"unary MQTT broker dispatch",
				http.MethodPost,
				"/api/v1/mqtt/broker/dispatch",
			),
			Entry(
				"unary MQTT broker delete",
				http.MethodPost,
				"/api/v1/mqtt/broker/delete",
			),
			Entry(
				"unary HTTP server dispatch",
				http.MethodPost,
				"/api/v1/http/server/dispatch",
			),
			Entry(
				"unary HTTP server delete",
				http.MethodPost,
				"/api/v1/http/server/delete",
			),
			Entry(
				"unary EtherCAT master create",
				http.MethodPost,
				"/api/v1/ethercat/master/create",
			),
			Entry(
				"unary EtherCAT master retrieve",
				http.MethodPost,
				"/api/v1/ethercat/master/retrieve",
			),
			Entry(
				"unary EtherCAT master dispatch",
				http.MethodPost,
				"/api/v1/ethercat/master/dispatch",
			),
			Entry(
				"unary EtherCAT master delete",
				http.MethodPost,
				"/api/v1/ethercat/master/delete",
			),
			Entry(
				"unary EtherCAT slave create",
				http.MethodPost,
				"/api/v1/ethercat/slave/create",
			),
			Entry(
				"unary EtherCAT slave retrieve",
				http.MethodPost,
				"/api/v1/ethercat/slave/retrieve",
			),
			Entry(
				"unary EtherCAT slave dispatch",
				http.MethodPost,
				"/api/v1/ethercat/slave/dispatch",
			),
			Entry(
				"unary EtherCAT slave delete",
				http.MethodPost,
				"/api/v1/ethercat/slave/delete",
			),
			Entry(
				"unary Git remote create",
				http.MethodPost,
				"/api/v1/git/remote/create",
			),
			Entry(
				"unary Git remote retrieve",
				http.MethodPost,
				"/api/v1/git/remote/retrieve",
			),
			Entry(
				"unary Git remote dispatch",
				http.MethodPost,
				"/api/v1/git/remote/dispatch",
			),
			Entry(
				"unary Git remote delete",
				http.MethodPost,
				"/api/v1/git/remote/delete",
			),
			Entry(
				"unary Git unit retrieve",
				http.MethodPost,
				"/api/v1/git/unit/retrieve",
			),
			Entry(
				"unary Git push",
				http.MethodPost,
				"/api/v1/git/push",
			),
			Entry(
				"unary Sift environment create",
				http.MethodPost,
				"/api/v1/sift/environment/create",
			),
			Entry(
				"unary Sift environment retrieve",
				http.MethodPost,
				"/api/v1/sift/environment/retrieve",
			),
			Entry(
				"unary Sift environment dispatch",
				http.MethodPost,
				"/api/v1/sift/environment/dispatch",
			),
			Entry(
				"unary Sift environment delete",
				http.MethodPost,
				"/api/v1/sift/environment/delete",
			),
			Entry(
				"unary Kafka cluster create",
				http.MethodPost,
				"/api/v1/kafka/cluster/create",
			),
			Entry(
				"unary Kafka cluster retrieve",
				http.MethodPost,
				"/api/v1/kafka/cluster/retrieve",
			),
			Entry(
				"unary Kafka cluster dispatch",
				http.MethodPost,
				"/api/v1/kafka/cluster/dispatch",
			),
			Entry(
				"unary Kafka cluster delete",
				http.MethodPost,
				"/api/v1/kafka/cluster/delete",
			),
			Entry(
				"unary Logix controller dispatch",
				http.MethodPost,
				"/api/v1/logix/controller/dispatch",
			),
			Entry(
				"unary Logix controller delete",
				http.MethodPost,
				"/api/v1/logix/controller/delete",
			),
			Entry(
				"unary Modbus server dispatch",
				http.MethodPost,
				"/api/v1/modbus/server/dispatch",
			),
			Entry(
				"unary Modbus server delete",
				http.MethodPost,
				"/api/v1/modbus/server/delete",
			),
			Entry("unary status dispatch", http.MethodPost, "/api/v1/status/dispatch"),
			Entry(
				"unary range metadata create",
				http.MethodPost,
				"/api/v1/range/metadata/create",
			),
			Entry(
				"unary range metadata retrieve",
				http.MethodPost,
				"/api/v1/range/metadata/retrieve",
			),
			Entry("unary view dispatch", http.MethodPost, "/api/v1/view/dispatch"),
			Entry(
				"unary secret grant create",
				http.MethodPost,
				"/api/v1/secret/grant/create",
			),
			Entry("unary secret create", http.MethodPost, "/api/v1/secret/create"),
			Entry(
				"unary certificate create",
				http.MethodPost,
				"/api/v1/certificate/create",
			),
			Entry(
				"unary retention rule create",
				http.MethodPost,
				"/api/v1/retention/rule/create",
			),
			Entry(
				"unary retention rule preview",
				http.MethodPost,
				"/api/v1/retention/rule/preview",
			),
			Entry(
				"unary retention rule applied",
				http.MethodPost,
				"/api/v1/retention/rule/applied",
			),
			Entry(
				"unary replication policy create",
				http.MethodPost,
				"/api/v1/link/replication/policy/create",
			),
			Entry(
				"unary replication policy dispatch",
				http.MethodPost,
				"/api/v1/link/replication/policy/dispatch",
			),
			Entry(
				"unary replication take",
				http.MethodPost,
				"/api/v1/link/replication/take",
			),
			Entry(
				"unary replication rule preview",
				http.MethodPost,
				"/api/v1/link/replication/rule/preview",
			),
			Entry(
				"unary replication destination set",
				http.MethodPost,
				"/api/v1/link/replication/destination/set",
			),
			Entry(
				"unary replication copy again",
				http.MethodPost,
				"/api/v1/link/replication/copy_again",
			),
		)

		DescribeTable("Should not register a route for a deleted endpoint",
			func(path string) {
				res := httptestutil.Serve(
					app,
					httptest.NewRequest(http.MethodPost, "/api/v1"+path, nil),
				)
				Expect(res.StatusCode).To(Equal(http.StatusNotFound))
			},
			Entry("user rename", "/user/rename"),
			Entry("secret set", "/secret/set"),
			Entry("replication rule create", "/link/replication/rule/create"),
			Entry("replication rule dispatch", "/link/replication/rule/dispatch"),
			Entry("certificate set", "/certificate/set"),
			Entry("user change username", "/user/change-username"),
			Entry("user set role", "/user/set-role"),
			Entry("channel rename", "/channel/rename"),
			Entry("channel set group", "/channel/set-group"),
			Entry("range rename", "/range/rename"),
			Entry("range set end", "/range/set-end"),
			Entry("group rename", "/group/rename"),
			Entry("group set parent", "/group/set-parent"),
			Entry("group retrieve ancestors", "/group/retrieve-ancestors"),
			Entry("project rename", "/project/rename"),
			Entry("project set group", "/project/set-group"),
			Entry("schematic symbol rename", "/schematic/symbol/rename"),
			Entry("schematic symbol set group", "/schematic/symbol/set-group"),
			Entry("rack rename", "/rack/rename"),
			Entry("rack set group", "/rack/set-group"),
			Entry("device create", "/device/create"),
			Entry("device retrieve", "/device/retrieve"),
			Entry("device delete", "/device/delete"),
			Entry("device dispatch", "/device/dispatch"),
			Entry("device rename", "/device/rename"),
			Entry("device set group", "/device/set-group"),
			Entry("task rename", "/task/rename"),
			Entry("view rename", "/view/rename"),
			Entry("arc directory create", "/arc/directory/create"),
			Entry("arc directory retrieve", "/arc/directory/retrieve"),
			Entry("arc directory dispatch", "/arc/directory/dispatch"),
			Entry("arc directory delete", "/arc/directory/delete"),
			Entry("arc directory rename", "/arc/directory/rename"),
			Entry("arc move", "/arc/move"),
			Entry("range KV get", "/range/kv/get"),
			Entry("range KV set", "/range/kv/set"),
			Entry("range KV create", "/range/kv/create"),
			Entry("range KV retrieve", "/range/kv/retrieve"),
			Entry("range KV delete", "/range/kv/delete"),
			Entry("range KV dispatch", "/range/kv/dispatch"),
			Entry("status rename", "/status/rename"),
			Entry("label set", "/label/set"),
			Entry("label remove", "/label/remove"),
			Entry("auth change password", "/auth/change-password"),
			Entry("status set by key or name", "/status/set-by-key-or-name"),
			Entry("secret resolve", "/secret/resolve"),
			Entry("certificate refresh", "/certificate/refresh"),
			Entry("NI device update", "/ni/device/update"),
			Entry("NI chassis update", "/ni/chassis/update"),
			Entry("EtherCAT master update", "/ethercat/master/update"),
			Entry("EtherCAT slave update", "/ethercat/slave/update"),
		)

		It("Should not register a route for an unknown path", func() {
			res := httptestutil.Serve(
				app,
				httptest.NewRequest(http.MethodPost, "/api/v1/does-not-exist", nil),
			)
			Expect(res.StatusCode).To(Equal(http.StatusNotFound))
		})

		DescribeTable("Should not register a route that only a rack calls",
			func(path string) {
				res := httptestutil.Serve(
					app,
					httptest.NewRequest(http.MethodPost, path, nil),
				)
				Expect(res.StatusCode).To(Equal(http.StatusNotFound))
			},
			Entry("to write its log", "/api/v1/rack/log/write"),
			Entry("to check for its update", "/api/v1/rack/update/check"),
		)
	})

	Describe("License gate", func() {
		var (
			app    *fhttp.Router
			signer svctestutil.Signer
		)
		creds := auth.Credentials{Username: "root", Password: "synnax-password"}
		BeforeEach(func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			signer = svctestutil.NewSigner()
			sec := MustSucceed(security.NewProvider(security.ProviderConfig{
				Insecure: new(true),
			}))
			svc := MustOpenContext(service.OpenLayer(ctx, service.LayerConfig{
				Distribution:       node.Layer,
				Security:           sec,
				Storage:            node.Storage,
				RootCredentials:    creds,
				License:            license.ServiceConfig{Anchors: signer.Anchors},
				SecretsKey:         secret.NewEncryptionKey(),
				WeakPasswordHashes: new(true),
			}))
			errs := api.NewErrorCodec()
			layer := MustSucceed(api.NewLayer(api.LayerConfig{
				Service:      svc,
				Distribution: node.Layer,
				Errors:       errs,
			}))
			app = MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errs}))
			thttp.Bind(layer, app)
		})
		post := func(path, token string, body any) (int, []byte) {
			GinkgoHelper()
			req := httptest.NewRequest(
				http.MethodPost,
				path,
				bytes.NewReader(MustSucceed(json.Marshal(body))),
			)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			res := httptestutil.Serve(app, req)
			return res.StatusCode, res.Body
		}
		logIn := func() string {
			GinkgoHelper()
			status, body := post(
				"/api/v1/auth/session/create",
				"",
				session.CreateRequest{
					Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
				},
			)
			Expect(status).To(Equal(http.StatusOK), string(body))
			var res session.CreateResponse
			Expect(json.Unmarshal(body, &res)).To(Succeed())
			return res.Token
		}

		DescribeTable(
			"Should put each route but these behind",
			func(token func() string, code string, open ...string) {
				StartRun(app.Run)
				srv := httptest.NewServer(app)
				DeferCleanup(srv.Close)
				headers := http.Header{}
				headers.Set("Content-Type", "application/json")
				if tk := token(); tk != "" {
					headers.Set("Authorization", "Bearer "+tk)
				}
				// refusal returns the type of the error of a request that no handler
				// can decode, so only a middleware can refuse it for another reason.
				refusal := func(method, path string) string {
					GinkgoHelper()
					if method == http.MethodGet {
						conn, res, err := fhttptestutil.Dial(
							context.Background(),
							websocket.DefaultDialer,
							"ws"+strings.TrimPrefix(srv.URL, "http")+path,
							headers,
						)
						if errors.Is(err, websocket.ErrBadHandshake) {
							// A raw route answers like a unary one.
							Expect(
								res.StatusCode,
							).To(Equal(http.StatusBadRequest), path)
							var pld errors.Payload
							Expect(json.Unmarshal(res.Body, &pld)).To(Succeed(), path)
							return pld.Type
						}
						_, data := MustSucceed2(MustSucceed(conn, err).ReadMessage())
						Expect(conn.Close()).To(Succeed())
						var msg fhttp.WSMessage[struct{}]
						Expect(json.Unmarshal(data, &msg)).To(Succeed())
						return msg.Err.Type
					}
					send := func(contentType string) httptestutil.Response {
						req := httptest.NewRequest(method, path, strings.NewReader("!"))
						req.Header = headers.Clone()
						req.Header.Set("Content-Type", contentType)
						return httptestutil.Serve(app, req)
					}
					res := send("application/json")
					if res.StatusCode == http.StatusUnsupportedMediaType {
						res = send(zip.Codec.ContentType())
					}
					Expect(res.StatusCode).To(Equal(http.StatusBadRequest), path)
					var pld errors.Payload
					Expect(json.Unmarshal(res.Body, &pld)).To(Succeed(), path)
					return pld.Type
				}
				patterns, ok := app.Report()["routes"].([]string)
				Expect(ok).To(BeTrue())
				Expect(patterns).ToNot(BeEmpty())
				Expect(lo.Reject(patterns, func(pattern string, _ int) bool {
					method, path, ok := strings.Cut(pattern, " ")
					if !ok {
						// The route takes every method.
						method, path = http.MethodPost, pattern
					}
					return refusal(method, path) == code
				})).To(ConsistOf(open))
			},
			Entry(
				"the login",
				func() string { return "" },
				"sy.auth.missing_credentials",
				"POST /api/v1/auth/methods",
				"POST /api/v1/auth/session/create",
				"POST /api/v1/auth/oidc/invite/redeem",
				"POST /api/v1/auth/oidc/invite/redeem-password",
				"POST /api/v1/connectivity/check",
			),
			Entry(
				"the license",
				func() string { return logIn() },
				"sy.license.missing",
				"POST /api/v1/auth/methods",
				"POST /api/v1/auth/session/create",
				"POST /api/v1/auth/oidc/invite/redeem",
				"POST /api/v1/auth/oidc/invite/redeem-password",
				"POST /api/v1/connectivity/check",
				"POST /api/v1/auth/session/renew",
				"POST /api/v1/auth/session/retrieve",
				"POST /api/v1/auth/session/delete",
				"POST /api/v1/auth/api-key/rotate",
				"POST /api/v1/auth/password/set",
				"POST /api/v1/license/retrieve",
				"POST /api/v1/license/activate",
				"POST /api/v1/license/deactivate",
				"POST /api/v1/installation/retrieve",
				"POST /api/v1/installation/log/retrieve",
				"POST /api/v1/installation/support-file",
				"POST /api/v1/installation/restart",
				"POST /api/v1/installation/update",
				"POST /api/v1/installation/update/resume",
				"POST /api/v1/installation/update/cancel",
			),
		)

		DescribeTable(
			"Should reject a MessagePack request",
			func(path string) {
				req := httptest.NewRequest(
					http.MethodPost,
					path,
					bytes.NewReader(
						MustSucceed(msgpack.Codec.Encode(map[string]any{})),
					),
				)
				req.Header.Set("Content-Type", msgpack.Codec.ContentType())
				res := httptestutil.Serve(app, req)
				Expect(res.StatusCode).To(Equal(http.StatusUnsupportedMediaType))
			},
			Entry("session create", "/api/v1/auth/session/create"),
			Entry("schematic create", "/api/v1/schematic/create"),
			Entry("frame read", "/api/v1/frame/read"),
		)

		It("Should reach the invite redeem route without a session", func() {
			status, body := post(
				"/api/v1/auth/oidc/invite/redeem",
				"",
				apioidc.RedeemInviteRequest{},
			)
			Expect(status).To(Equal(http.StatusBadRequest), string(body))
			Expect(string(body)).To(ContainSubstring("method oidc is not accepted"))
		})
		It("Should reach the invite password route without a session", func() {
			_, body := post(
				"/api/v1/auth/oidc/invite/redeem-password",
				"",
				apioidc.RedeemInviteWithPasswordRequest{
					Token: "syi_wrong",
					Credentials: auth.Credentials{
						Username: "u",
						Password: "synnax-password",
					},
				},
			)
			Expect(string(body)).To(ContainSubstring("invalid credentials"))
		})
		It("Should require a session to create an invite", func() {
			_, body := post(
				"/api/v1/auth/oidc/invite/create",
				"",
				apioidc.CreateInviteRequest{},
			)
			Expect(
				string(body),
			).To(ContainSubstring("no authentication token provided"))
		})
		It("Should list the accepted methods without a session", func() {
			status, body := post("/api/v1/auth/methods", "", struct{}{})
			Expect(status).To(Equal(http.StatusOK), string(body))
			var res apiauth.MethodsResponse
			Expect(json.Unmarshal(body, &res)).To(Succeed())
			Expect(res.Methods).To(Equal([]auth.Method{
				auth.MethodAPIKey,
				auth.MethodPassword,
			}))
		})

		DescribeTable(
			"Should reach an ungated endpoint while no license is active",
			func(path string, body func() any) {
				status, res := post(path, logIn(), body())
				Expect(status).To(Equal(http.StatusOK), string(res))
			},
			Entry(
				"connectivity check",
				"/api/v1/connectivity/check",
				func() any { return struct{}{} },
			),
			Entry(
				"session create",
				"/api/v1/auth/session/create",
				func() any {
					return session.CreateRequest{
						Proof: auth.Proof{
							Variant: auth.PasswordProof{Credentials: creds},
						},
					}
				},
			),
			Entry(
				"password set",
				"/api/v1/auth/password/set",
				func() any {
					return apipassword.SetRequest{
						Password:        "another-password",
						CurrentPassword: creds.Password,
					}
				},
			),
			Entry(
				"license retrieve",
				"/api/v1/license/retrieve",
				func() any { return apilicense.RetrieveRequest{} },
			),
			Entry(
				"installation retrieve",
				"/api/v1/installation/retrieve",
				func() any { return struct{}{} },
			),
			Entry(
				"license activate",
				"/api/v1/license/activate",
				func() any {
					return apilicense.ActivateRequest{
						Key: signer.Sign(svctestutil.NewLicense()),
					}
				},
			),
		)

		It("Should not set a password without a session", func() {
			_, body := post(
				"/api/v1/auth/password/set",
				"",
				apipassword.SetRequest{
					Password:        "another-password",
					CurrentPassword: creds.Password,
				},
			)
			Expect(
				string(body),
			).To(ContainSubstring("no authentication token provided"))
		})

		It("Should refuse a gated endpoint while no license is active", func() {
			status, body := post(
				"/api/v1/channel/retrieve",
				logIn(),
				channel.RetrieveRequest{},
			)
			Expect(status).To(Equal(http.StatusBadRequest))
			var pld errors.Payload
			Expect(json.Unmarshal(body, &pld)).To(Succeed())
			Expect(api.NewErrorCodec().Decode(pld)).To(MatchError(license.ErrMissing))
		})

		It("Should keep a cookie's token out of a refused response", func() {
			req := httptest.NewRequest(
				http.MethodPost,
				"/api/v1/auth/session/create",
				bytes.NewReader(MustSucceed(json.Marshal(session.CreateRequest{
					Proof:  auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
					Cookie: true,
				}))),
			)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			created := httptestutil.Serve(app, req)
			Expect(created.StatusCode).To(Equal(http.StatusOK))
			cookies := created.Cookies()
			Expect(cookies).To(HaveLen(1))
			req = httptest.NewRequest(
				http.MethodPost,
				"/api/v1/channel/retrieve",
				bytes.NewReader(MustSucceed(json.Marshal(channel.RetrieveRequest{}))),
			)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Cookie", cookies[0].Name+"="+cookies[0].Value)
			res := httptestutil.Serve(app, req)
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(res.Header.Get("Authorization")).To(BeEmpty())
		})
	})
	Describe("Session cookie", func() {
		var app *fhttp.Router
		creds := auth.Credentials{Username: "root", Password: "synnax-password"}
		BeforeEach(func(ctx SpecContext) {
			layer, svc := openLicensed(ctx, creds)
			app = MustSucceed(
				fhttp.NewRouter(fhttp.RouterConfig{Errors: layer.Errors()}),
			)
			raw := app.NewRawServer("/api/v1/raw")
			raw.BindHandler(func(_ http.ResponseWriter, r *http.Request) error {
				apiauth.GetSession(r.Context())
				return nil
			})
			thttp.Bind(layer, app)
			raw.Use(apiauth.Middleware(svc.Auth))
		})
		post := func(path string, headers map[string]string, body any) httptestutil.Response {
			GinkgoHelper()
			return postJSON(app, path, headers, body)
		}
		loginWithCookie := func(host string) *http.Cookie {
			GinkgoHelper()
			res := post(
				"/api/v1/auth/session/create",
				map[string]string{"Host": host},
				session.CreateRequest{
					Proof:  auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
					Cookie: true,
				},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
			var parsed session.CreateResponse
			Expect(json.Unmarshal(res.Body, &parsed)).To(Succeed())
			Expect(parsed.Token).To(BeEmpty())
			cookies := res.Cookies()
			Expect(cookies).To(HaveLen(1))
			_, port, err := net.SplitHostPort(host)
			if err != nil {
				port = "80"
			}
			Expect(cookies[0].Name).To(Equal("synnax-session-" + port))
			Expect(cookies[0].HttpOnly).To(BeTrue())
			Expect(cookies[0].Value).To(HavePrefix("sys_"))
			Expect(
				cookies[0].MaxAge,
			).To(Equal(int(auth.DefaultIdleTimeout / time.Second)))
			return cookies[0]
		}
		It("Should authenticate a request that carries only the cookie", func() {
			cookie := loginWithCookie("localhost:9090")
			res := post(
				"/api/v1/auth/session/renew",
				withCookie("localhost:9090", cookie),
				struct{}{},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
			var parsed session.RenewResponse
			Expect(json.Unmarshal(res.Body, &parsed)).To(Succeed())
			Expect(parsed.User).ToNot(BeNil())
			Expect(parsed.User.Name).To(Equal(creds.Username))
		})
		DescribeTable(
			"Should authenticate a cookie sent from the Core's own origin",
			func(host, origin string) {
				cookie := loginWithCookie(host)
				headers := withCookie(host, cookie)
				headers["Origin"] = origin
				res := post("/api/v1/auth/session/renew", headers, struct{}{})
				Expect(res.StatusCode).To(Equal(http.StatusOK))
			},
			Entry("another case", "localhost:9090", "https://LOCALHOST:9090"),
			Entry(
				"a default port in the Host header only",
				"core.example.com:443",
				"https://core.example.com",
			),
			Entry(
				"a default port in the origin only",
				"core.example.com",
				"http://core.example.com:80",
			),
			Entry("an IPv6 host", "[::1]:9090", "http://[::1]:9090"),
		)
		DescribeTable(
			"Should refuse a cookie sent from another origin",
			func(path, origin string) {
				cookie := loginWithCookie("localhost:9090")
				headers := withCookie("localhost:9090", cookie)
				headers["Origin"] = origin
				res := post(path, headers, struct{}{})
				Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
				body := string(res.Body)
				Expect(body).To(ContainSubstring("sy.auth.access_denied"))
				Expect(body).To(ContainSubstring("must forward the Host header"))
				Expect(res.Cookies()).To(BeEmpty())
			},
			Entry(
				"an origin with the default port",
				"/api/v1/auth/session/renew",
				"http://localhost",
			),
			Entry(
				"a scheme other than HTTP",
				"/api/v1/auth/session/renew",
				"tauri://localhost:9090",
			),
			Entry(
				"another port",
				"/api/v1/auth/session/renew",
				"http://localhost:9091",
			),
			Entry(
				"another host",
				"/api/v1/auth/session/renew",
				"http://other.localhost:9090",
			),
			Entry("an opaque origin", "/api/v1/auth/session/renew", "null"),
			Entry(
				"a query param that names the Core's own origin",
				"/api/v1/auth/session/renew?freighterctxOrigin=http://localhost:9090",
				"http://localhost:9091",
			),
		)
		It("Should refuse a cookie that a page on another port sent with no origin",
			func() {
				headers := withCookie(
					"localhost:9090",
					loginWithCookie("localhost:9090"),
				)
				headers["Sec-Fetch-Site"] = "same-site"
				res := post("/api/v1/auth/session/renew", headers, struct{}{})
				Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(string(res.Body)).To(ContainSubstring("sy.auth.access_denied"))
			},
		)
		Describe("Raw route", func() {
			BeforeEach(func() { StartRun(app.Run) })
			send := func(
				method, query string,
				headers map[string]string,
			) httptestutil.Response {
				req := httptest.NewRequest(method, "/api/v1/raw"+query, nil)
				for k, v := range headers {
					req.Header.Set(k, v)
				}
				req.Host = "localhost:9090"
				return httptestutil.Serve(app, req)
			}
			DescribeTable(
				"Should take a cookie only from a page of the Core",
				func(method, query, origin, site string, allowed bool) {
					headers := withCookie(
						"localhost:9090",
						loginWithCookie("localhost:9090"),
					)
					if origin != "" {
						headers["Origin"] = origin
					}
					if site != "" {
						headers["Sec-Fetch-Site"] = site
					}
					res := send(method, query, headers)
					if allowed {
						Expect(
							res.StatusCode,
						).To(Equal(http.StatusOK), string(res.Body))
						return
					}
					Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
					Expect(string(res.Body)).
						To(ContainSubstring("sy.auth.access_denied"))
				},
				Entry("a POST of the Core's page", http.MethodPost, "",
					"http://localhost:9090", "", true),
				Entry("a POST of a page on another port", http.MethodPost, "",
					"http://localhost:9091", "", false),
				Entry("a GET of the Core's page", http.MethodGet, "", "",
					"same-origin", true),
				Entry("an address that a person opens", http.MethodGet, "", "",
					"none", true),
				Entry("a GET of a page on another port", http.MethodGet, "", "",
					"same-site", false),
				Entry("a GET of a page on another host", http.MethodGet, "", "",
					"cross-site", false),
				Entry("a GET that names no page", http.MethodGet, "", "", "", false),
				Entry("a GET that names the Core's origin in its query",
					http.MethodGet, "?freighterctxOrigin=http://localhost:9090",
					"", "", false),
				Entry("a GET that names its site in its query", http.MethodGet,
					"?freighterctxSec-Fetch-Site=same-origin", "", "", false),
			)
			It("Should refuse a request without a login", func() {
				res := send(http.MethodGet, "", nil)
				Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(string(res.Body)).
					To(ContainSubstring("sy.auth.missing_credentials"))
			})
			It("Should take a token in a header on a GET that names no page", func() {
				token := loginWithCookie("localhost:9090").Value
				res := send(http.MethodGet, "", map[string]string{
					"Authorization": "Bearer " + token,
				})
				Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
			})
		})
		It("Should authenticate a header client from any origin", func() {
			cookie := loginWithCookie("localhost:9090")
			res := post(
				"/api/v1/auth/session/renew",
				map[string]string{
					"Host":          "localhost:9090",
					"Origin":        "tauri://localhost",
					"Authorization": "Bearer " + cookie.Value,
				},
				struct{}{},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK))
		})
		Describe("Stream", func() {
			var host string
			BeforeEach(func() {
				StartRun(app.Run)
				srv := httptest.NewServer(app)
				DeferCleanup(srv.Close)
				host = srv.Listener.Addr().String()
			})
			open := func(ctx context.Context, origin string) fhttp.WSMessage[struct{}] {
				GinkgoHelper()
				cookie := loginWithCookie(host)
				headers := http.Header{}
				headers.Set("Content-Type", "application/json")
				headers.Set("Cookie", cookie.Name+"="+cookie.Value)
				headers.Set("Origin", origin)
				conn, _ := MustSucceed2(fhttptestutil.Dial(
					ctx,
					websocket.DefaultDialer,
					"ws://"+host+"/api/v1/frame/stream",
					headers,
				))
				DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
				_, data := MustSucceed2(conn.ReadMessage())
				var msg fhttp.WSMessage[struct{}]
				Expect(json.Unmarshal(data, &msg)).To(Succeed())
				return msg
			}
			It("Should open a stream for a cookie from the Core's own origin",
				func(ctx SpecContext) {
					msg := open(ctx, "http://"+host)
					Expect(msg.Type).To(Equal(fhttp.WSMessageTypeOpen))
				},
			)
			It("Should close a stream for a cookie from another origin",
				func(ctx SpecContext) {
					_, port := MustSucceed2(net.SplitHostPort(host))
					msg := open(ctx, "http://localhost:"+port)
					Expect(msg.Type).To(Equal(fhttp.WSMessageTypeClose))
					Expect(msg.Err.Type).To(Equal("sy.auth.access_denied"))
				},
			)
		})
		It("Should give the cookie a fresh lifetime on any request", func() {
			cookie := loginWithCookie("localhost:9090")
			res := post(
				"/api/v1/auth/session/retrieve",
				withCookie("localhost:9090", cookie),
				session.RetrieveRequest{},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			refreshed := res.Cookies()
			Expect(refreshed).To(HaveLen(1))
			Expect(refreshed[0].Value).To(Equal(cookie.Value))
			Expect(refreshed[0].MaxAge).
				To(Equal(int(auth.DefaultIdleTimeout / time.Second)))
		})
		It("Should set no cookie when a request fails", func() {
			cookie := loginWithCookie("localhost:9090")
			res := post(
				"/api/v1/channel/retrieve",
				withCookie("localhost:9090", cookie),
				map[string]int{"unknown": 1},
			)
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(res.Cookies()).To(BeEmpty())
		})
		It("Should not set a cookie when a header client renews", func() {
			cookie := loginWithCookie("localhost:9090")
			res := post(
				"/api/v1/auth/session/renew",
				map[string]string{
					"Host":          "localhost:9090",
					"Authorization": "Bearer " + cookie.Value,
				},
				struct{}{},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.Cookies()).To(BeEmpty())
		})
		DescribeTable(
			"Should read the cookie beside a cookie that another service on the host set",
			func(other string) {
				cookie := loginWithCookie("localhost:9090")
				headers := withCookie("localhost:9090", cookie)
				headers["Cookie"] = other + "; " + headers["Cookie"]
				res := post("/api/v1/auth/session/renew", headers, struct{}{})
				Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
			},
			Entry("a JSON value", `prefs={"theme":"dark"}`),
			Entry("a value with a backslash", `path=C:\\data`),
			Entry("a non-ASCII value", "lang=français"),
			Entry("no name", "consent"),
		)
		It("Should keep the sessions of Cores on different ports apart", func() {
			first := loginWithCookie("localhost:9090")
			second := loginWithCookie("localhost:9091")
			Expect(first.Name).ToNot(Equal(second.Name))
			renew := func(host string) session.RenewResponse {
				GinkgoHelper()
				res := post(
					"/api/v1/auth/session/renew",
					withCookie(host, first, second),
					struct{}{},
				)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				var parsed session.RenewResponse
				Expect(json.Unmarshal(res.Body, &parsed)).To(Succeed())
				return parsed
			}
			Expect(renew("localhost:9090").Session.Key).
				ToNot(Equal(renew("localhost:9091").Session.Key))
		})
		It("Should authenticate a frame read that carries only the cookie", func() {
			cookie := loginWithCookie("localhost:9090")
			headers := withCookie("localhost:9090", cookie)
			headers["Accept"] = "text/csv"
			res := post("/api/v1/frame/read", headers, apiframer.ReadRequest{
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			})
			Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
		})
		DescribeTable(
			"Should ignore a client-set session cookie param on a public route",
			func(path string, headers map[string]string) {
				res := post(path, headers, struct{}{})
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Cookies()).To(BeEmpty())
			},
			Entry(
				"header",
				"/api/v1/connectivity/check",
				map[string]string{apiauth.SessionCookieParam: "x"},
			),
			Entry(
				"query parameter",
				"/api/v1/connectivity/check?freighterctx"+apiauth.SessionCookieParam+"=x",
				nil,
			),
		)
		It("Should refuse a request with neither header nor cookie", func() {
			res := post("/api/v1/auth/session/renew", nil, struct{}{})
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(res.Body).To(
				ContainSubstring("sy.auth.missing_credentials"),
			)
		})
		It("Should refuse a session token in the URL", func() {
			token := url.QueryEscape(
				"Bearer " + loginWithCookie("localhost:9090").Value,
			)
			res := post(
				"/api/v1/auth/session/renew?freighterctxAuthorization="+token,
				nil,
				struct{}{},
			)
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(res.Body).To(ContainSubstring("sy.auth.missing_credentials"))
		})
		It("Should read the cookie on every unary route", func() {
			const unauthenticated = "no authentication token"
			bare := post("/api/v1/auth/session/renew", nil, struct{}{})
			Expect(bare.Body).To(
				ContainSubstring(unauthenticated),
			)
			// An unknown session stops each request at the auth check.
			headers := withCookie(
				"localhost:9090",
				&http.Cookie{Name: "synnax-session-9090", Value: "sys_unknown"},
			)
			patterns, ok := app.Report()["routes"].([]string)
			Expect(ok).To(BeTrue())
			routes := lo.FilterMap(patterns, func(p string, _ int) (string, bool) {
				return strings.CutPrefix(p, http.MethodPost+" ")
			})
			Expect(routes).ToNot(BeEmpty())
			unread := lo.FilterMap(routes, func(path string, _ int) (string, bool) {
				body := post(path, headers, struct{}{}).Body
				return path, strings.Contains(string(body), unauthenticated)
			})
			Expect(unread).To(BeEmpty())
		})
		It("Should clear the cookie when the session logs out", func() {
			cookie := loginWithCookie("localhost:9090")
			renew := post(
				"/api/v1/auth/session/renew",
				withCookie("localhost:9090", cookie),
				struct{}{},
			)
			var parsed session.RenewResponse
			Expect(json.Unmarshal(renew.Body, &parsed)).To(Succeed())
			res := post(
				"/api/v1/auth/session/delete",
				withCookie("localhost:9090", cookie),
				session.DeleteRequest{
					Keys: []auth.SessionKey{parsed.Session.Key},
				},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			cleared := res.Cookies()
			Expect(cleared).To(HaveLen(1))
			Expect(cleared[0].Value).To(BeEmpty())
			Expect(cleared[0].MaxAge).To(BeNumerically("<", 0))
			again := post(
				"/api/v1/auth/session/renew",
				withCookie("localhost:9090", cookie),
				struct{}{},
			)
			Expect(again.StatusCode).To(Equal(http.StatusBadRequest))
		})
		Describe("Port 80 cookie on a secure Core on the default port", func() {
			postTLS := func(path string, cookie *http.Cookie, body any) httptestutil.Response {
				GinkgoHelper()
				req := httptest.NewRequest(
					http.MethodPost,
					"https://localhost"+path,
					bytes.NewReader(MustSucceed(json.Marshal(body))),
				)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json")
				req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
				return httptestutil.Serve(app, req)
			}
			byName := func(res httptestutil.Response) map[string]*http.Cookie {
				return lo.SliceToMap(
					res.Cookies(),
					func(c *http.Cookie) (string, *http.Cookie) { return c.Name, c },
				)
			}
			It("Should accept the cookie and move it to the port 443 name", func() {
				old := loginWithCookie("localhost")
				res := postTLS(
					"/api/v1/auth/session/retrieve",
					old,
					session.RetrieveRequest{},
				)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				cookies := byName(res)
				Expect(cookies).To(HaveLen(2))
				moved := cookies["synnax-session-443"]
				Expect(moved).ToNot(BeNil())
				Expect(moved.Value).To(Equal(old.Value))
				Expect(moved.Secure).To(BeTrue())
				Expect(moved.MaxAge).
					To(Equal(int(auth.DefaultIdleTimeout / time.Second)))
				cleared := cookies["synnax-session-80"]
				Expect(cleared).ToNot(BeNil())
				Expect(cleared.Value).To(BeEmpty())
				Expect(cleared.MaxAge).To(BeNumerically("<", 0))
			})
			It("Should clear both cookies when the session logs out", func() {
				old := loginWithCookie("localhost")
				renew := postTLS("/api/v1/auth/session/renew", old, struct{}{})
				Expect(renew.StatusCode).To(Equal(http.StatusOK))
				var parsed session.RenewResponse
				Expect(json.Unmarshal(renew.Body, &parsed)).To(Succeed())
				res := postTLS(
					"/api/v1/auth/session/delete",
					old,
					session.DeleteRequest{Keys: []auth.SessionKey{parsed.Session.Key}},
				)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				cookies := byName(res)
				Expect(cookies).To(HaveLen(2))
				for _, c := range cookies {
					Expect(c.Value).To(BeEmpty())
					Expect(c.MaxAge).To(BeNumerically("<", 0))
				}
			})
		})
	})
	Describe("Credentials", func() {
		var app *fhttp.Router
		creds := auth.Credentials{Username: "root", Password: "synnax-password"}
		BeforeEach(func(ctx SpecContext) {
			layer, _ := openLicensed(ctx, creds)
			app = bindRouter(layer)
		})
		call := func(path, token string, body, res any) int {
			GinkgoHelper()
			r := postJSON(
				app,
				path,
				map[string]string{"Authorization": "Bearer " + token},
				body,
			)
			if r.StatusCode == http.StatusOK && res != nil {
				Expect(json.Unmarshal(r.Body, res)).To(Succeed(), string(r.Body))
			}
			return r.StatusCode
		}
		logIn := func(proof auth.Proof) string {
			GinkgoHelper()
			var res session.CreateResponse
			Expect(call(
				"/api/v1/auth/session/create",
				"",
				session.CreateRequest{Proof: proof},
				&res,
			)).To(Equal(http.StatusOK))
			return res.Token
		}
		It("Should list the routes that a client can safely send again", func() {
			var res connectivity.CheckResponse
			Expect(call("/api/v1/connectivity/check", "", struct{}{}, &res)).
				To(Equal(http.StatusOK))
			Expect(res.ReplayableRoutes).To(ContainElements(
				bind.Route{Path: "/label/create", Keyed: true},
				bind.Route{Path: "/label/retrieve"},
				bind.Route{Path: "/channel/retrieve"},
				bind.Route{Path: "/can/bus/retrieve"},
				bind.Route{Path: "/calculation/retrieve"},
				bind.Route{Path: "/rack/create", Keyed: true},
				bind.Route{Path: "/impact/plan"},
			))
			paths := lo.Map(res.ReplayableRoutes, func(r bind.Route, _ int) string {
				return r.Path
			})
			Expect(paths).ToNot(ContainElement("/label/delete"))
			Expect(paths).ToNot(ContainElement("/channel/dispatch"))
			Expect(paths).ToNot(ContainElement("/connectivity/check"))
			Expect(paths).ToNot(ContainElement("/calculation/create"))
			Expect(paths).ToNot(ContainElement("/impact/apply"))
		})

		It("Should list the document dispatches as the large routes", func() {
			var res connectivity.CheckResponse
			Expect(call("/api/v1/connectivity/check", "", struct{}{}, &res)).
				To(Equal(http.StatusOK))
			paths := lo.Map(res.LargeRoutes, func(r bind.LargeRoute, _ int) string {
				Expect(r.SizeLimit).To(Equal(int64(32 << 20)))
				return r.Path
			})
			Expect(paths).To(ConsistOf(
				"/arc/dispatch",
				"/lineplot/dispatch",
				"/log/dispatch",
				"/panel/dispatch",
				"/schematic/dispatch",
				"/table/dispatch",
				"/video/dispatch",
			))
		})

		DescribeTable("Should limit the body of a request",
			func(path string, size, status int) {
				token := logIn(
					auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
				)
				req := httptest.NewRequest(
					http.MethodPost,
					path,
					strings.NewReader(strings.Repeat(" ", size)),
				)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+token)
				Expect(httptestutil.Serve(app, req).StatusCode).To(Equal(status))
			},
			Entry(
				"past the limit of a document",
				"/api/v1/table/dispatch",
				32<<20+1,
				http.StatusRequestEntityTooLarge,
			),
			Entry(
				"at the limit of a document, which holds no JSON",
				"/api/v1/table/dispatch",
				32<<20,
				http.StatusBadRequest,
			),
			Entry(
				"past the limit of another route",
				"/api/v1/channel/dispatch",
				4<<20+1,
				http.StatusRequestEntityTooLarge,
			),
			Entry(
				"past the limit of a batch",
				"/api/v1/batch",
				4<<20+1,
				http.StatusRequestEntityTooLarge,
			),
		)

		It("Should not decode a large request with no login", func() {
			// The body holds no JSON, so a decode would answer with another error.
			req := httptest.NewRequest(
				http.MethodPost,
				"/api/v1/table/dispatch",
				strings.NewReader(strings.Repeat(" ", 5<<20)),
			)
			req.Header.Set("Content-Type", "application/json")
			res := httptestutil.Serve(app, req)
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(string(res.Body)).To(ContainSubstring("sy.auth.missing_credentials"))
		})

		It("Should leave out the routes for a client that holds their hash", func() {
			var first, res connectivity.CheckResponse
			Expect(call("/api/v1/connectivity/check", "", struct{}{}, &first)).
				To(Equal(http.StatusOK))
			req := connectivity.CheckRequest{ReplayableHash: first.ReplayableHash}
			Expect(call("/api/v1/connectivity/check", "", req, &res)).
				To(Equal(http.StatusOK))
			Expect(res.ReplayableRoutes).To(BeNil())
			Expect(res.ReplayableHash).To(Equal(first.ReplayableHash))
		})

		It("Should create, list, log in with, and delete a key", func() {
			rootToken := logIn(
				auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
			)
			var created apiapikey.CreateResponse
			Expect(call(
				"/api/v1/auth/api-key/create",
				rootToken,
				apiapikey.CreateRequest{Name: "ci"},
				&created,
			)).To(Equal(http.StatusOK))
			Expect(created.Token).To(HavePrefix("syk_"))
			var listed apiapikey.RetrieveResponse
			Expect(call(
				"/api/v1/auth/api-key/retrieve",
				rootToken,
				apiapikey.RetrieveRequest{},
				&listed,
			)).To(Equal(http.StatusOK))
			Expect(listed.Keys).To(ConsistOf(created.Key))
			keyToken := logIn(auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: created.Token},
			}})
			Expect(call("/api/v1/auth/session/renew", keyToken, struct{}{}, nil)).
				To(Equal(http.StatusOK))
			Expect(call(
				"/api/v1/auth/api-key/delete",
				rootToken,
				apiapikey.DeleteRequest{Keys: []apikey.Key{created.Key.Key}},
				nil,
			)).To(Equal(http.StatusOK))
			Expect(call("/api/v1/auth/session/renew", keyToken, struct{}{}, nil)).
				To(Equal(http.StatusBadRequest))
		})
		It("Should list the caller's password and dispatch a rename", func() {
			token := logIn(auth.Proof{Variant: auth.PasswordProof{Credentials: creds}})
			var res apipassword.RetrieveResponse
			Expect(call(
				"/api/v1/auth/password/retrieve",
				token,
				apipassword.RetrieveRequest{},
				&res,
			)).To(Equal(http.StatusOK))
			var dispatched apipassword.DispatchResponse
			Expect(res.Passwords).To(ConsistOf(HaveField("Username", creds.Username)))
			Expect(call(
				"/api/v1/auth/password/dispatch",
				token,
				apipassword.DispatchRequest{
					Key: res.Passwords[0].Key,
					Actions: []password.Action{password.NewSetUsernameAction(
						password.SetUsernamePayload{Username: "renamed"},
					)},
				},
				&dispatched,
			)).To(Equal(http.StatusOK))
			Expect(dispatched.Actions).To(Equal([]password.Action{}))
			logIn(auth.Proof{Variant: auth.PasswordProof{Credentials: auth.Credentials{
				Username: "renamed",
				Password: creds.Password,
			}}})
		})
		It("Should refuse a first password for a caller that has one", func() {
			token := logIn(auth.Proof{Variant: auth.PasswordProof{Credentials: creds}})
			Expect(call(
				"/api/v1/auth/password/create",
				token,
				apipassword.CreateRequest{
					Username: "other",
					Password: "the-new-password",
				},
				nil,
			)).To(Equal(http.StatusBadRequest))
		})
		It("Should set the caller's own password", func() {
			token := logIn(auth.Proof{Variant: auth.PasswordProof{Credentials: creds}})
			Expect(call(
				"/api/v1/auth/password/set",
				token,
				apipassword.SetRequest{
					Password:        "the-new-password",
					CurrentPassword: "wrong",
				},
				nil,
			)).To(Equal(http.StatusBadRequest))
			var set apipassword.SetResponse
			Expect(call(
				"/api/v1/auth/password/set",
				token,
				apipassword.SetRequest{
					Password:        "the-new-password",
					CurrentPassword: creds.Password,
				},
				&set,
			)).To(Equal(http.StatusOK))
			Expect(call("/api/v1/auth/session/renew", token, struct{}{}, nil)).
				To(Equal(http.StatusBadRequest))
			Expect(call("/api/v1/auth/session/renew", set.Token, struct{}{}, nil)).
				To(Equal(http.StatusOK))
			logIn(auth.Proof{Variant: auth.PasswordProof{Credentials: auth.Credentials{
				Username: creds.Username,
				Password: "the-new-password",
			}}})
		})
		It("Should delete a rack's keys and end their sessions with the rack", func() {
			rootToken := logIn(
				auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
			)
			var racks apirack.CreateResponse
			Expect(call(
				"/api/v1/rack/create",
				rootToken,
				apirack.CreateRequest{
					Racks: []rack.Rack{{Name: "gone"}, {Name: "kept"}},
				},
				&racks,
			)).To(Equal(http.StatusOK))
			keyFor := func(r rack.Rack) string {
				GinkgoHelper()
				var created apiapikey.CreateResponse
				Expect(call(
					"/api/v1/auth/api-key/create",
					rootToken,
					apiapikey.CreateRequest{
						Subject: r.Key.ResourceID(),
						Name:    "rack",
					},
					&created,
				)).To(Equal(http.StatusOK))
				return created.Token
			}
			keyProof := func(key string) auth.Proof {
				return auth.Proof{Variant: auth.APIKeyProof{
					APIKeyCredentials: auth.APIKeyCredentials{Key: key},
				}}
			}
			goneKey, keptKey := keyFor(racks.Racks[0]), keyFor(racks.Racks[1])
			goneSession := logIn(keyProof(goneKey))
			keptSession := logIn(keyProof(keptKey))
			Expect(call(
				"/api/v1/rack/delete",
				rootToken,
				apirack.DeleteRequest{Keys: []rack.Key{racks.Racks[0].Key}},
				nil,
			)).To(Equal(http.StatusOK))
			Expect(call("/api/v1/auth/session/renew", goneSession, struct{}{}, nil)).
				To(Equal(http.StatusBadRequest))
			Expect(call(
				"/api/v1/auth/session/create",
				"",
				session.CreateRequest{Proof: keyProof(goneKey)},
				nil,
			)).To(Equal(http.StatusBadRequest))
			Expect(call("/api/v1/auth/session/renew", keptSession, struct{}{}, nil)).
				To(Equal(http.StatusOK))
			logIn(keyProof(keptKey))
		})
	})
})
