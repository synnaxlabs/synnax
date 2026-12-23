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
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// jsonField returns a JSON field of an ICD message.
func jsonField(name, pointer string, v icd.JSONFieldVariant) icd.JSONField {
	base := icd.JSONBaseField{Key: uuid.New(), Name: name, Scale: 1, Pointer: pointer}
	f := icd.JSONField{Variant: v}
	f.SetBase(base)
	return f
}

// jsonMessage returns a JSON message of an ICD that holds fields.
func jsonMessage(name string, fields ...icd.JSONField) icd.Message {
	return icd.Message{
		Key:     uuid.New(),
		Name:    name,
		Payload: icd.Payload{Variant: icd.JSONPayload{Fields: fields}},
	}
}

// fieldKey returns the key of field i of m, which must have a JSON payload.
func fieldKey(m icd.Message, i int) icd.FieldKey {
	GinkgoHelper()
	p, ok := m.Payload.Variant.(icd.JSONPayload)
	Expect(ok).To(BeTrue())
	return p.Fields[i].Base().Key
}

// binding returns the binding that writes field i of m to ch.
func binding(m icd.Message, i int, ch channel.Channel) map[string]any {
	return map[string]any{"field": fieldKey(m, i), "channel": ch.Key()}
}

// readMessage returns the config that reads m through bindings.
func readMessage(m icd.Message, bindings ...map[string]any) map[string]any {
	list := make([]any, len(bindings))
	for i, b := range bindings {
		list[i] = b
	}
	return map[string]any{"message": m.Key, "bindings": list}
}

// httpMessage returns a message of an ICD that sends an HTTP request of method to path
// with no body, and names replies as its replies.
func httpMessage(method xhttp.Method, path string, replies ...icd.Message) icd.Message {
	keys := make([]icd.MessageKey, len(replies))
	for i, r := range replies {
		keys[i] = r.Key
	}
	return icd.Message{
		Key:     uuid.New(),
		Name:    string(method) + " " + path,
		Payload: icd.Payload{Variant: icd.TextPayload{Delimiter: ","}},
		Replies: keys,
		HTTP:    &icd.HTTPRequest{Method: method, Path: path},
	}
}

// requestOf returns the first message of ic that sends an HTTP request.
func requestOf(ic icd.ICD) icd.Message {
	GinkgoHelper()
	for _, m := range ic.Messages {
		if m.HTTP != nil {
			return m
		}
	}
	Fail("the ICD has no HTTP request")
	return icd.Message{}
}

// endpointOf returns an endpoint that sends the first HTTP request of ic and reads one
// message of ic through read.
func endpointOf(ic icd.ICD, read map[string]any) map[string]any {
	GinkgoHelper()
	return map[string]any{
		"key":      uuid.New().String(),
		"icd":      ic.Key,
		"request":  map[string]any{"message": requestOf(ic).Key},
		"messages": []any{read},
	}
}

// readConfigOf returns a read config with one endpoint for each read, each reading one
// message of ic.
func readConfigOf(ic icd.ICD, reads ...map[string]any) msgpack.EncodedJSON {
	endpoints := make([]any, len(reads))
	for i, r := range reads {
		endpoints[i] = endpointOf(ic, r)
	}
	return msgpack.EncodedJSON{"endpoints": endpoints}
}

func taskStatus(ctx context.Context, key task.Key) task.Status {
	GinkgoHelper()
	var st task.Status
	Expect(statusSvc.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
		Entry(&st).
		Exec(ctx, db)).To(Succeed())
	return st
}

func setEndpoints(endpoints ...map[string]any) []patch.Cursor {
	GinkgoHelper()
	return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
		Path: []string{"config", "endpoints"}, Value: endpoints,
	})).Next()}
}

func removeMessage(ctx context.Context, ic icd.ICD, key icd.Key) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return icdSvc.NewWriter(tx).Apply(ctx, ic.Key, icd.NewRemoveAction(
			icd.RemovePayload{Path: []string{"messages"}, Key: key.String()},
		))
	})).To(Succeed())
}

var _ = Describe("Read config", func() {
	var (
		svc   *http.Service
		tasks *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          db,
			Channel:     channelSvc,
			ICD:         icdSvc,
			Enumeration: enumerationSvc,
			Status:      statusSvc,
			Secret:      secretSvc,
			Certificate: certSvc,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statusSvc,
			Stores: svc.Stores(),
		}))
	})

	// format is an ICD with a GET /values request whose reply is a Status message of a
	// timestamp and a float, an Other message that is no reply and that no endpoint
	// reads, and channels on one index to bind them to.
	type format struct {
		ic         icd.ICD
		m, other   icd.Message
		idx, value channel.Channel
	}

	createFormatAt := func(ctx context.Context, path string) format {
		GinkgoHelper()
		m := jsonMessage("Status",
			jsonField("ts", "/ts", icd.TimestampJSONField{
				TimeFormat: payload.TimeFormatUnixSec,
			}),
			jsonField("temp", "/temp", icd.FloatJSONField{}),
		)
		other := jsonMessage("Other", jsonField("v", "/v", icd.FloatJSONField{}))
		ic := icd.ICD{Name: "Plant", Messages: []icd.Message{
			httpMessage(xhttp.MethodGet, path, m), m, other,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
		return format{
			ic:    ic,
			m:     m,
			other: other,
			idx:   idx,
			value: createChannel(ctx, telem.Float64T, idx),
		}
	}
	createFormat := func(ctx context.Context) format {
		GinkgoHelper()
		return createFormatAt(ctx, "/values")
	}

	It("Should save and load an endpoint that names no ICD", func(ctx SpecContext) {
		key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
			"endpoints": []any{map[string]any{"key": "ep"}},
		}))
		data := MustSucceed(svc.Read.Read(ctx, db, key))
		Expect(data["endpoints"]).To(HaveExactElements(SatisfyAll(
			HaveKeyWithValue("key", "ep"),
			Not(HaveKey("icd")),
			HaveKeyWithValue("messages", BeEmpty()),
		)))
	})

	It("Should drop the fields and index of an endpoint from before ICDs",
		func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"endpoints": []any{map[string]any{
					"key":    "ep",
					"path":   "/values",
					"fields": []any{map[string]any{"key": "f", "pointer": "/temp"}},
					"index":  "f",
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["endpoints"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("key", "ep"),
				Not(HaveKey("fields")),
				Not(HaveKey("index")),
				Not(HaveKey("icd")),
				HaveKeyWithValue("messages", BeEmpty()),
			)))
		},
	)

	It("Should save an endpoint that reads its ICD", func(ctx SpecContext) {
		f := createFormat(ctx)
		key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(
			f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
		)))
		data := MustSucceed(svc.Read.Read(ctx, db, key))
		Expect(data["endpoints"]).To(HaveExactElements(
			HaveKeyWithValue("icd", f.ic.Key.String()),
		))
	})

	It("Should name an endpoint with an empty path that reads a message its ICD lacks "+
		"as a new endpoint",
		func(ctx SpecContext) {
			f := createFormatAt(ctx, "")
			lacked := jsonMessage("Lacked", jsonField("v", "/v", icd.FloatJSONField{}))
			ep := endpointOf(f.ic, readMessage(lacked, binding(lacked, 0, f.value)))
			Expect(svc.Read.Prepare(
				ctx,
				db,
				uuid.New(),
				"Pump",
				msgpack.EncodedJSON{"endpoints": []any{ep}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(
					"endpoints.0.messages.0.message: new GET endpoint: the ICD Plant "+
						"does not have the message",
				)),
			))
		},
	)

	DescribeTable("Should reject an endpoint with the path of the problem",
		func(
			ctx SpecContext,
			reads func(f format) []map[string]any,
			path string,
			msg string,
		) {
			f := createFormat(ctx)
			Expect(svc.Read.Prepare(
				ctx, db, uuid.New(), "Pump", readConfigOf(f.ic, reads(f)...),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(path+": ")),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("a message that the ICD lacks", func(f format) []map[string]any {
			lacked := jsonMessage("Lacked", jsonField("v", "/v", icd.FloatJSONField{}))
			return []map[string]any{readMessage(lacked, binding(lacked, 0, f.value))}
		}, "endpoints.0.messages.0.message",
			"endpoint GET /values: the ICD Plant does not have the message"),
		Entry("a field that the message lacks", func(f format) []map[string]any {
			return []map[string]any{readMessage(f.m, map[string]any{
				"field": uuid.New(), "channel": f.value.Key(),
			})}
		},
			"endpoints.0.messages.0.bindings.0.field",
			"does not exist in message Status",
		),
		Entry("a channel that two endpoints write", func(f format) []map[string]any {
			return []map[string]any{
				readMessage(f.m, binding(f.m, 1, f.value)),
				readMessage(f.m, binding(f.m, 1, f.value)),
			}
		}, "endpoints.1.messages.0.bindings.0.channel",
			"is also written by endpoints.0.messages.0.bindings.0.channel"),
	)

	DescribeTable("Should reject an endpoint with a request or replies but no ICD",
		func(ctx SpecContext, absent string) {
			f := createFormat(ctx)
			ep := endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
			delete(ep, "icd")
			delete(ep, absent)
			Expect(svc.Read.Prepare(
				ctx,
				db,
				uuid.New(),
				"Pump",
				msgpack.EncodedJSON{"endpoints": []any{ep}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"endpoints.0.icd: required for an endpoint with a request or replies",
				),
			))
		},
		Entry("a request", "messages"),
		Entry("replies", "request"),
	)

	It("Should import an endpoint whose ICD the Core lacks, without its request and "+
		"replies", func(ctx SpecContext) {
		f := createFormat(ctx)
		missing := f.ic
		missing.Key = uuid.New()
		data := MustSucceed(MustSucceed(svc.Read.Decode(
			ctx,
			svc.Read.Version(),
			readConfigOf(missing, readMessage(f.m, binding(f.m, 1, f.value))),
		)).Normalize(ctx, db))
		key := MustSucceed(tasks.Create(ctx, svc.Read, data))
		var cfg http.ReadConfig
		Expect(MustSucceed(svc.Read.Read(ctx, db, key)).Unmarshal(&cfg)).
			To(Succeed())
		Expect(cfg.Endpoints).To(HaveExactElements(SatisfyAll(
			HaveField("ICD", BeNil()),
			HaveField("Request", BeNil()),
			HaveField("Messages", BeEmpty()),
		)))
	})

	It("Should reject two endpoints that write one index channel", func(
		ctx SpecContext,
	) {
		f := createFormat(ctx)
		level := createChannel(ctx, telem.Float64T, f.idx)
		Expect(svc.Read.Prepare(ctx, db, uuid.New(), "Pump", readConfigOf(
			f.ic,
			readMessage(f.m, binding(f.m, 1, f.value)),
			readMessage(f.m, binding(f.m, 1, level)),
		))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(fmt.Sprintf(
				"endpoints.1.messages.0: channel %d is also written by "+
					"endpoints.0.messages.0",
				f.idx.Key(),
			)),
		))
	})

	DescribeTable(
		"Should save a disabled endpoint without checking its reads",
		func(ctx SpecContext, read func(f format) map[string]any) {
			f := createFormat(ctx)
			disabled := endpointOf(f.ic, read(f))
			disabled["disabled"] = true
			MustSucceed(
				svc.Read.Prepare(ctx, db, uuid.New(), "Pump", msgpack.EncodedJSON{
					"endpoints": []any{
						endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value))),
						disabled,
					},
				}),
			)
		},
		Entry("a message that the ICD lacks", func(f format) map[string]any {
			lacked := jsonMessage("Lacked", jsonField("v", "/v", icd.FloatJSONField{}))
			return readMessage(lacked, binding(lacked, 0, f.value))
		}),
		Entry(
			"a channel that an enabled endpoint writes",
			func(f format) map[string]any {
				return readMessage(f.m, binding(f.m, 1, f.value))
			},
		),
	)

	Describe("Start check", func() {
		It("Should save, then refuse at start, a message that is not a reply of the "+
			"request", func(ctx SpecContext) {
			f := createFormat(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(
				f.ic, readMessage(f.other, binding(f.other, 0, f.value)),
			)))
			Expect(svc.Read.Check(ctx, db, key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("endpoints.0.messages.0.message: message Other is not a "+
					"reply of request GET /values"),
			))
		})

		It("Should save, then refuse at start, an enabled endpoint with no request",
			func(ctx SpecContext) {
				f := createFormat(ctx)
				ep := endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
				delete(ep, "request")
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{ep},
				}))
				Expect(svc.Read.Check(ctx, db, key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("endpoints.0.request: required for an enabled endpoint"),
				))
			},
		)

		It("Should start a disabled endpoint with no request", func(ctx SpecContext) {
			f := createFormat(ctx)
			ep := endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
			delete(ep, "request")
			ep["disabled"] = true
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"endpoints": []any{ep},
			}))
			Expect(svc.Read.Check(ctx, db, key)).To(Succeed())
		})

		It("Should start an endpoint whose request names each message it reads",
			func(ctx SpecContext) {
				f := createFormat(ctx)
				key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(
					f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
				)))
				Expect(svc.Read.Check(ctx, db, key)).To(Succeed())
			},
		)
	})

	unit := uuid.New()
	DescribeTable("Should reject a request with the path of the problem",
		func(
			ctx SpecContext,
			edit func(f format, ep map[string]any) icd.Message,
			path string,
			msg string,
		) {
			f := createFormat(ctx)
			ep := endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
			req := edit(f, ep)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewSetAction(
					icd.SetPayload{
						Path:  []string{"messages", req.Key.String()},
						Value: req,
					},
				))
			})).To(Succeed())
			Expect(svc.Read.Prepare(
				ctx, db, uuid.New(), "Pump",
				msgpack.EncodedJSON{"endpoints": []any{ep}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(path+": ")),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("a message with no HTTP request", func(
			f format, _ map[string]any,
		) icd.Message {
			req := requestOf(f.ic)
			req.HTTP = nil
			return req
		}, "endpoints.0.request.message", "message GET /values has no HTTP request"),
		Entry("a path parameter with no value and no default", func(
			f format, _ map[string]any,
		) icd.Message {
			req := requestOf(f.ic)
			req.HTTP.Path = "/values/{unit}"
			req.HTTP.Parameters = []icd.HTTPParameter{{
				Key:      unit,
				Name:     "unit",
				Location: icd.HTTPParameterLocationPath,
			}}
			return req
		}, "endpoints.0.request.bindings."+unit.String(),
			"message GET /values: path parameter unit needs a value or a default"),
		Entry("a header value with a line break", func(
			f format, ep map[string]any,
		) icd.Message {
			req := requestOf(f.ic)
			p := icd.HTTPParameter{
				Key:      uuid.New(),
				Name:     "X-Unit",
				Location: icd.HTTPParameterLocationHeader,
			}
			req.HTTP.Parameters = []icd.HTTPParameter{p}
			ep["request"] = map[string]any{
				"message": req.Key,
				"bindings": []any{map[string]any{
					"type":  "value",
					"field": p.Key,
					"value": map[string]any{"type": "string", "value": "a\nb"},
				}},
			}
			return req
		}, "endpoints.0.request.bindings.0.value", "header"),
	)

	DescribeTable("Should name each endpoint of one request by the path that its "+
		"path parameter fills",
		func(ctx SpecContext, broken int, msg string) {
			unit := icd.HTTPParameter{
				Key:      uuid.New(),
				Name:     "unit",
				Location: icd.HTTPParameterLocationPath,
			}
			m := jsonMessage("Reading", jsonField("v", "/v", icd.FloatJSONField{}))
			request := httpMessage(xhttp.MethodGet, "/units/{unit}/readings", m)
			request.HTTP.Parameters = []icd.HTTPParameter{unit}
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{request, m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			lacked := jsonMessage("Lacked", jsonField("v", "/v", icd.FloatJSONField{}))
			idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
			endpoints := make([]any, 2)
			for i, value := range []string{"3", "7"} {
				read := m
				if i == broken {
					read = lacked
				}
				ch := createChannel(ctx, telem.Float64T, idx)
				endpoints[i] = map[string]any{
					"key": uuid.New().String(),
					"icd": ic.Key,
					"request": map[string]any{
						"message": request.Key,
						"bindings": []any{map[string]any{
							"type":  "value",
							"field": unit.Key,
							"value": map[string]any{"type": "string", "value": value},
						}},
					},
					"messages": []any{readMessage(read, binding(read, 0, ch))},
				}
			}
			Expect(svc.Read.Prepare(
				ctx,
				db,
				uuid.New(),
				"Pump",
				msgpack.EncodedJSON{"endpoints": endpoints},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(msg)),
			))
		},
		Entry("unit 3", 0, "endpoints.0.messages.0.message: "+
			"endpoint GET /units/3/readings: the ICD Plant does not have the message"),
		Entry("unit 7", 1, "endpoints.1.messages.0.message: "+
			"endpoint GET /units/7/readings: the ICD Plant does not have the message"),
	)

	Describe("Response channels", func() {
		// responseEndpoint returns an endpoint that sends a GET request of a new ICD to
		// path, reads no messages, and writes the status code to status, when not zero,
		// and header X-Mode to each of headers.
		responseEndpoint := func(
			ctx context.Context,
			path string,
			status channel.Channel,
			headers ...channel.Channel,
		) map[string]any {
			GinkgoHelper()
			request := httpMessage(xhttp.MethodGet, path)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{request}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			ep := map[string]any{
				"key":     uuid.New().String(),
				"icd":     ic.Key,
				"request": map[string]any{"message": request.Key},
			}
			if status.Key() != 0 {
				ep["status_channel"] = status.Key()
			}
			list := make([]any, len(headers))
			for i, h := range headers {
				list[i] = map[string]any{"name": "X-Mode", "channel": h.Key()}
			}
			ep["response_headers"] = list
			return ep
		}

		prepare := func(ctx context.Context, endpoints ...any) error {
			_, err := svc.Read.Prepare(
				ctx,
				db,
				uuid.New(),
				"Pump",
				msgpack.EncodedJSON{"endpoints": endpoints},
			)
			return err
		}

		It("Should save the status and header channels of an endpoint on one index",
			func(ctx SpecContext) {
				idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
				status := createChannel(ctx, telem.Uint16T, idx)
				mode := createChannel(ctx, telem.StringT, idx)
				count := createChannel(ctx, telem.Int64T, idx)
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{
						responseEndpoint(ctx, "/health", status, mode, count),
					},
				}))
				data := MustSucceed(svc.Read.Read(ctx, db, key))
				Expect(data["endpoints"]).To(HaveExactElements(SatisfyAll(
					HaveKeyWithValue(
						"status_channel",
						BeNumerically("==", status.Key()),
					),
					HaveKeyWithValue("response_headers", HaveLen(2)),
				)))
			},
		)

		It("Should save and pass the deploy check with response channels that have no "+
			"index channel",
			func(ctx SpecContext) {
				create := func(dt telem.DataType, virtual bool) channel.Channel {
					GinkgoHelper()
					ch := channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    dt,
						Leaseholder: node.Identity.HostKey,
						Virtual:     virtual,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch
				}
				status := create(telem.Uint16T, false)
				other := create(telem.Int32T, false)
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{
						responseEndpoint(
							ctx, "/a",
							status,
							create(telem.StringT, false),
							create(telem.Float64T, true),
						),
						responseEndpoint(ctx, "/b", other),
					},
				}))
				Expect(svc.Read.Check(ctx, db, key)).To(Succeed())
				data := MustSucceed(svc.Read.Read(ctx, db, key))
				Expect(data["endpoints"]).To(HaveExactElements(
					SatisfyAll(
						HaveKeyWithValue(
							"status_channel",
							BeNumerically("==", status.Key()),
						),
						HaveKeyWithValue("response_headers", HaveLen(2)),
					),
					HaveKeyWithValue(
						"status_channel",
						BeNumerically("==", other.Key()),
					),
				))
			},
		)

		DescribeTable(
			"Should reject a response channel with the path of the problem",
			func(
				ctx SpecContext,
				endpoints func(ctx context.Context, idx channel.Channel) []any,
				path string,
				msg string,
			) {
				idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
				Expect(prepare(ctx, endpoints(ctx, idx)...)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(HavePrefix(path+": ")),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"a status channel that holds strings",
				func(ctx context.Context, idx channel.Channel) []any {
					return []any{responseEndpoint(
						ctx, "/a", createChannel(ctx, telem.StringT, idx),
					)}
				},
				"endpoints.0.status_channel",
				"cannot hold a status code",
			),
			Entry(
				"a status channel that holds timestamps",
				func(ctx context.Context, idx channel.Channel) []any {
					return []any{responseEndpoint(
						ctx, "/a", createChannel(ctx, telem.TimestampT, idx),
					)}
				},
				"endpoints.0.status_channel",
				"cannot hold a status code",
			),
			Entry(
				"a status channel that is an index",
				func(ctx context.Context, idx channel.Channel) []any {
					return []any{responseEndpoint(ctx, "/a", idx)}
				},
				"endpoints.0.status_channel",
				"is an index channel",
			),
			Entry(
				"a header channel that holds uuids",
				func(ctx context.Context, idx channel.Channel) []any {
					return []any{responseEndpoint(
						ctx, "/a",
						channel.Channel{},
						createChannel(ctx, telem.UUIDT, idx),
					)}
				},
				"endpoints.0.response_headers.0.channel",
				"cannot hold a header value",
			),
			Entry(
				"a header channel that is an index",
				func(ctx context.Context, idx channel.Channel) []any {
					return []any{responseEndpoint(ctx, "/a", channel.Channel{}, idx)}
				},
				"endpoints.0.response_headers.0.channel",
				"is an index channel",
			),
			Entry("a header channel that two endpoints write", func(
				ctx context.Context,
				idx channel.Channel,
			) []any {
				mode := createChannel(ctx, telem.StringT, idx)
				return []any{
					responseEndpoint(ctx, "/a", channel.Channel{}, mode),
					responseEndpoint(ctx, "/b", channel.Channel{}, mode),
				}
			},
				"endpoints.1.response_headers.0.channel",
				"is also written by endpoints.0.response_headers.0.channel",
			),
			Entry("two endpoints whose status channels share an index", func(
				ctx context.Context,
				idx channel.Channel,
			) []any {
				return []any{
					responseEndpoint(
						ctx, "/a", createChannel(ctx, telem.Int32T, idx),
					),
					responseEndpoint(
						ctx, "/b", createChannel(ctx, telem.Int32T, idx),
					),
				}
			}, "endpoints.1.status_channel", "is also written by endpoints.0"),
		)

		It("Should reject a status channel on the index of the message channels",
			func(ctx SpecContext) {
				f := createFormat(ctx)
				ep := endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
				ep["status_channel"] = createChannel(ctx, telem.Int32T, f.idx).Key()
				Expect(prepare(ctx, ep)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(fmt.Sprintf(
						"endpoints.0.status_channel: channel %d is also written by "+
							"endpoints.0.messages.0",
						f.idx.Key(),
					)),
				))
			},
		)

		DescribeTable(
			"Should refuse deleting a channel of an endpoint and list the task as its "+
				"write use",
			func(
				ctx SpecContext,
				ref string,
				pick func(status, mode channel.Channel) channel.Channel,
			) {
				idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
				status := createChannel(ctx, telem.Int32T, idx)
				mode := createChannel(ctx, telem.StringT, idx)
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{responseEndpoint(ctx, "/a", status, mode)},
				}))
				holder := gorp.NewTarget("http_read_config", key)
				ch := pick(status, mode)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
				})).To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", ch.Key()),
					Holder:    holder,
					Reference: ref,
				}))
				Expect(channelSvc.Uses(ctx, db, []channel.Key{ch.Key()})).To(
					HaveExactElements(HaveExactElements(
						channel.Use{Holder: holder, Direction: channel.DirectionWrite},
					)),
				)
			},
			Entry(
				"the status channel",
				"endpoints.status_channel",
				func(status, _ channel.Channel) channel.Channel { return status },
			),
			Entry(
				"a header channel",
				"endpoints.response_headers.channel",
				func(_, mode channel.Channel) channel.Channel { return mode },
			),
		)

		It("Should pass the start check with an endpoint that reads no messages and "+
			"writes a status code or a header",
			func(ctx SpecContext) {
				status := createChannel(
					ctx,
					telem.Uint16T,
					createChannel(ctx, telem.TimestampT, channel.Channel{}),
				)
				mode := createChannel(
					ctx,
					telem.StringT,
					createChannel(ctx, telem.TimestampT, channel.Channel{}),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{
						responseEndpoint(ctx, "/a", status),
						responseEndpoint(ctx, "/b", channel.Channel{}, mode),
					},
				}))
				Expect(svc.Read.Check(ctx, db, key)).To(Succeed())
			},
		)

		It("Should save, then refuse at start, an endpoint that reads no messages and "+
			"writes no status code or header",
			func(ctx SpecContext) {
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{responseEndpoint(ctx, "/a", channel.Channel{})},
				}))
				Expect(svc.Read.Check(ctx, db, key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("endpoints.0.messages: endpoint GET /a reads no "+
						"messages and writes no status code or header"),
				))
			},
		)

		DescribeTable(
			"Should save, then refuse at start, an endpoint that writes a status code "+
				"and has no request",
			func(ctx SpecContext, absent ...string) {
				idx := createChannel(ctx, telem.TimestampT, channel.Channel{})
				ep := responseEndpoint(
					ctx, "/a", createChannel(ctx, telem.Uint16T, idx),
				)
				for _, field := range absent {
					delete(ep, field)
				}
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{ep},
				}))
				Expect(svc.Read.Check(ctx, db, key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("endpoints.0.request: required for an enabled endpoint"),
				))
			},
			Entry("with an ICD", "request"),
			Entry("with no ICD", "icd", "request"),
		)

		Describe("A header with no channel", func() {
			var key task.Key
			BeforeEach(func(ctx SpecContext) {
				ep := responseEndpoint(ctx, "/a", channel.Channel{})
				ep["response_headers"] = []any{map[string]any{"name": "X-Mode"}}
				key = MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{ep},
				}))
			})

			It("Should save without a channel", func(ctx SpecContext) {
				data := MustSucceed(svc.Read.Read(ctx, db, key))
				Expect(data["endpoints"]).To(HaveExactElements(HaveKeyWithValue(
					"response_headers",
					HaveExactElements(SatisfyAll(
						HaveKeyWithValue("name", "X-Mode"),
						Not(HaveKey("channel")),
					)),
				)))
			})

			It("Should refuse to run with an error that names the header",
				func(ctx SpecContext) {
					Expect(svc.Read.Check(ctx, db, key)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(
							"endpoints.0.response_headers.0.channel: header "+
								`"X-Mode" of endpoint GET /a has no channel`,
						),
					))
					st := taskStatus(ctx, key)
					Expect(st.Variant).To(Equal(status.VariantError))
					Expect(
						st.Description,
					).To(Equal(`Header "X-Mode" of endpoint GET /a ` +
						"has no channel. Change the config, then deploy the task."))
				},
			)
		})
	})

	Describe("A save after an ICD edit removes the message of an endpoint", func() {
		var (
			f      format
			key    task.Key
			stored map[string]any
		)
		BeforeEach(func(ctx SpecContext) {
			f = createFormat(ctx)
			stored = endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
			key = MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"endpoints": []any{stored},
			}))
			removeMessage(ctx, f.ic, f.m.Key)
		})

		It("Should accept the endpoint that the edit broke", func(ctx SpecContext) {
			MustSucceed2(svc.Read.Edit(ctx, db, key, "", setEndpoints(stored)))
		})

		It("Should refuse a new endpoint with the same break", func(ctx SpecContext) {
			added := endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value)))
			Expect(svc.Read.Edit(ctx, db, key, "", setEndpoints(stored, added))).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("endpoints.1.messages.0.message: "+
					"endpoint GET /values: the ICD Plant does not have the message")),
			))
		})
	})

	Describe("Config hash", func() {
		var (
			f   format
			key task.Key
		)
		hash := func(ctx context.Context) string {
			GinkgoHelper()
			var t task.Task
			Expect(tasks.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&t).
				Exec(ctx, db)).To(Succeed())
			return t.ConfigHash
		}
		set := func(ctx context.Context, path []string, value any) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewSetAction(
					icd.SetPayload{Path: path, Value: value},
				))
			})).To(Succeed())
		}
		// pointerPath is the path of the pointer of field i of m.
		pointerPath := func(m icd.Message, i int) []string {
			return []string{
				"messages", m.Key.String(),
				"payload", "fields", fieldKey(m, i).String(),
				"pointer",
			}
		}
		BeforeEach(func(ctx SpecContext) {
			f = createFormat(ctx)
			key = MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(
				f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
			)))
		})

		It("Should change when the format of a message the task reads changes",
			func(ctx SpecContext) {
				before := hash(ctx)
				set(ctx, pointerPath(f.m, 1), "/temperature")
				Expect(hash(ctx)).ToNot(Equal(before))
			},
		)

		It("Should not change when the data type of a channel the task binds changes",
			func(ctx SpecContext) {
				before := hash(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(
						ctx,
						f.value.Key(),
						channel.NewSetAction(channel.SetPayload{
							Path:  []string{"data_type"},
							Value: telem.Float32T,
						}),
					)
					return err
				})).To(Succeed())
				Expect(hash(ctx)).To(Equal(before))
			},
		)

		It("Should clear the time field of a read when an ICD edit removes it",
			func(ctx SpecContext) {
				rm := readMessage(
					f.m, binding(f.m, 0, f.idx), binding(f.m, 1, f.value),
				)
				rm["time"] = fieldKey(f.m, 0)
				key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(f.ic, rm)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdSvc.NewWriter(tx).
						Apply(ctx, f.ic.Key, icd.NewRemoveAction(
							icd.RemovePayload{
								Path: []string{
									"messages", f.m.Key.String(), "payload", "fields",
								},
								Key: fieldKey(f.m, 0).String(),
							},
						))
				})).To(Succeed())
				endpoints := MustSucceed(svc.Read.Read(ctx, db, key))["endpoints"]
				Expect(endpoints).To(HaveExactElements(HaveKeyWithValue(
					"messages",
					HaveExactElements(SatisfyAll(
						Not(HaveKey("time")),
						HaveKeyWithValue("bindings", HaveLen(1)),
					)),
				)))
			},
		)

		DescribeTable(
			"Should keep an endpoint that an ICD edit breaks and report it on "+
				"the task status",
			func(ctx SpecContext, edit func() icd.Action, expected string) {
				act := edit()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdSvc.NewWriter(tx).Apply(ctx, f.ic.Key, act)
				})).To(Succeed())
				Expect(
					MustSucceed(svc.Read.Read(ctx, db, key))["endpoints"],
				).To(HaveLen(1))
				st := taskStatus(ctx, key)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(ContainSubstring(expected))
			},
			Entry("removing the field that it binds", func() icd.Action {
				return icd.NewRemoveAction(icd.RemovePayload{
					Path: []string{"messages", f.m.Key.String(), "payload", "fields"},
					Key:  fieldKey(f.m, 1).String(),
				})
			}, `The task reads no fields of message "Status". Change the config, `+
				"then deploy the task."),
			Entry("removing the message that it reads", func() icd.Action {
				return icd.NewRemoveAction(icd.RemovePayload{
					Path: []string{"messages"}, Key: f.m.Key.String(),
				})
			}, "Endpoint GET /values: the ICD Plant does not have the message. Change "+
				"the config, then deploy the task."),
		)

		It("Should change when the path of the request changes", func(ctx SpecContext) {
			before := hash(ctx)
			set(ctx, []string{
				"messages", requestOf(f.ic).Key.String(), "http", "path",
			}, "/v2/values")
			Expect(hash(ctx)).ToNot(Equal(before))
		})

		It("Should not change when the name of the ICD changes", func(ctx SpecContext) {
			before := hash(ctx)
			set(ctx, []string{"name"}, "Line")
			Expect(hash(ctx)).To(Equal(before))
		})

		It("Should not change when a message the task does not read changes",
			func(ctx SpecContext) {
				before := hash(ctx)
				set(ctx, pointerPath(f.other, 0), "/value")
				Expect(hash(ctx)).To(Equal(before))
			},
		)

		It("Should not change for a message that only a disabled endpoint reads",
			func(ctx SpecContext) {
				disabled := endpointOf(
					f.ic,
					readMessage(f.other, binding(f.other, 0, f.value)),
				)
				disabled["disabled"] = true
				key = MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"endpoints": []any{
						endpointOf(f.ic, readMessage(f.m, binding(f.m, 1, f.value))),
						disabled,
					},
				}))
				before := hash(ctx)
				set(ctx, pointerPath(f.other, 0), "/value")
				Expect(hash(ctx)).To(Equal(before))
			},
		)
	})
})
