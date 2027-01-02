// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"bytes"
	"io"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// errTaskRead is the error of each read of a task in a store with unreadableTasks.
var errTaskRead = errors.New("the store cannot read the task")

// unreadableTasks is a store that fails each read of a task by its key.
type unreadableTasks struct{ kv.DB }

func (u unreadableTasks) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if bytes.Contains(key, []byte("gorp."+types.Name[task.Task]())) {
		return nil, nil, errTaskRead
	}
	return u.DB.Get(key, opts...)
}

var _ = Describe("Task commands", func() {
	var r rack.Rack
	BeforeEach(func(ctx SpecContext) {
		r = rack.Rack{Name: "Commands rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
	})
	createTask := func(ctx SpecContext, taskType string) task.Task {
		GinkgoHelper()
		t := task.Task{
			Type:   taskType,
			Rack:   new(r.Key),
			Name:   uuid.New().String(),
			Config: msgpack.EncodedJSON{},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}
	// operator creates a user that may write any channel and retrieve any record, as
	// the built-in Operator role may, plus the extra grants.
	operator := func(
		ctx SpecContext,
		action access.Action,
		objects ...resource.ID,
	) resource.ID {
		GinkgoHelper()
		u := createUserWith(
			ctx,
			access.AllActions,
			resource.ID{Type: resource.TypeFramer},
		)
		if len(objects) > 0 {
			MustSucceed(rbactestutil.Grant(
				ctx, db, rbacSvc, userSvc, u.Key,
				[]access.Action{action},
				objects...,
			))
		}
		return u.ResourceID()
	}
	// sendTo writes the samples to the task command channel of api as subject, and
	// returns the error that ends the writer.
	sendTo := func(
		ctx SpecContext,
		api *apiframer.Service,
		subject resource.ID,
		samples ...any,
	) error {
		GinkgoHelper()
		key := svc.Task.CommandChannelKey()
		client, server := freightertestutil.NewStreams[
			apiframer.WriterRequest,
			apiframer.WriterResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- api.Write(subjectCtx(ctx, subject), server) }()
		Expect(client.Send(ctx, apiframer.WriterRequest{
			Config: apiframer.WriterConfig{
				Keys:           channel.Keys{key},
				ControlSubject: testWriter,
			},
		})).To(Succeed())
		Expect(client.Receive(ctx)).
			To(HaveField("Command", svcframer.WriterCommandOpen))
		Expect(client.Send(ctx, apiframer.WriterRequest{
			Command: svcframer.WriterCommandWrite,
			Frame:   frame.NewUnary(key, MustSucceed(telem.NewJSONSeries(samples))),
		})).To(Succeed())
		Expect(client.CloseSend()).To(Succeed())
		var err error
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive(&err))
		return err
	}
	send := func(ctx SpecContext, subject resource.ID, samples ...any) error {
		GinkgoHelper()
		return sendTo(ctx, apiSvc, subject, samples...)
	}
	command := func(t task.Task, cmdType string, args msgpack.EncodedJSON) task.Command {
		return task.Command{Task: t.Key, Type: cmdType, Key: "cmd", Args: args}
	}

	It(
		"Should refuse a Kafka connection test from a subject that may not update the task",
		func(ctx SpecContext) {
			t := createTask(ctx, "kafka_scan")
			subject := operator(ctx, access.ActionRetrieve)
			Expect(send(ctx, subject, command(t, "test_connection", nil))).
				To(MatchError(access.ErrDenied))
		},
	)

	It("Should allow a Kafka connection test from a subject that may update the task",
		func(ctx SpecContext) {
			t := createTask(ctx, "kafka_scan")
			subject := operator(ctx, access.ActionUpdate, t.ResourceID())
			Expect(send(ctx, subject, command(t, "test_connection", nil))).
				To(Succeed())
		},
	)

	It("Should allow a Kafka connection test from a subject that may create clusters",
		func(ctx SpecContext) {
			t := createTask(ctx, "kafka_scan")
			subject := operator(
				ctx,
				access.ActionCreate,
				resource.ID{Type: resource.TypeKafkaCluster},
			)
			Expect(send(ctx, subject, command(t, "test_connection", nil))).
				To(Succeed())
		},
	)

	It("Should not allow a subject that may create other records", func(
		ctx SpecContext,
	) {
		t := createTask(ctx, "kafka_scan")
		subject := operator(
			ctx,
			access.ActionCreate,
			resource.ID{Type: resource.TypeOPCUAServer},
		)
		Expect(send(ctx, subject, command(t, "test_connection", nil))).
			To(MatchError(access.ErrDenied))
	})

	It("Should allow a Kafka browse of a stored cluster", func(ctx SpecContext) {
		t := createTask(ctx, "kafka_scan")
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(ctx, subject, command(t, "browse", nil))).To(Succeed())
	})

	It("Should refuse a Modbus connection test", func(ctx SpecContext) {
		t := createTask(ctx, "modbus_scan")
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(ctx, subject, command(t, "test_connection", nil))).
			To(MatchError(access.ErrDenied))
	})

	DescribeTable("Create access on the records that a scan task connects to",
		func(ctx SpecContext, taskType string, target, other resource.Type) {
			t := createTask(ctx, taskType)
			allowed := operator(ctx, access.ActionCreate, resource.ID{Type: target})
			Expect(send(ctx, allowed, command(t, "test_connection", nil))).
				To(Succeed())
			denied := operator(ctx, access.ActionCreate, resource.ID{Type: other})
			Expect(send(ctx, denied, command(t, "test_connection", nil))).
				To(MatchError(access.ErrDenied))
		},
		Entry(
			"Logix",
			"logix_scan",
			resource.TypeLogixController,
			resource.TypeModbusServer,
		),
		Entry(
			"Modbus",
			"modbus_scan",
			resource.TypeModbusServer,
			resource.TypeOPCUAServer,
		),
		Entry(
			"MQTT",
			"mqtt_scan",
			resource.TypeMqttBroker,
			resource.TypeKafkaCluster,
		),
		Entry(
			"RTSP",
			"rtsp_scan",
			resource.TypeRTSPCamera,
			resource.TypeMqttBroker,
		),
		Entry(
			"Sift",
			"sift_scan",
			resource.TypeSiftEnvironment,
			resource.TypeHTTPServer,
		),
		Entry(
			"OPC UA",
			"opc_scan",
			resource.TypeOPCUAServer,
			resource.TypeModbusServer,
		),
		Entry(
			"HTTP",
			"http_scan",
			resource.TypeHTTPServer,
			resource.TypeModbusServer,
		),
		Entry("CAN", "can_scan", resource.TypeCANBus, resource.TypeModbusServer),
		Entry(
			"Serial",
			"serial_scan",
			resource.TypeSerialPort,
			resource.TypeModbusServer,
		),
		Entry("TCP", "tcp_scan", resource.TypeTCPServer, resource.TypeUDPSocket),
		Entry("UDP", "udp_scan", resource.TypeUDPSocket, resource.TypeTCPServer),
		Entry(
			"WebSocket",
			"websocket_scan",
			resource.TypeWebsocketServer,
			resource.TypeHTTPServer,
		),
	)

	DescribeTable("HTTP, WebSocket, and EtherCAT commands",
		func(
			ctx SpecContext,
			taskType, cmdType string,
			target resource.Type,
			args msgpack.EncodedJSON,
		) {
			t := createTask(ctx, taskType)
			cmd := command(t, cmdType, args)
			By("Refusing a subject that may only retrieve records")
			reader := operator(ctx, access.ActionRetrieve)
			Expect(send(ctx, reader, cmd)).To(MatchError(access.ErrDenied))
			By("Allowing a subject that may update the task")
			editor := operator(ctx, access.ActionUpdate, t.ResourceID())
			Expect(send(ctx, editor, cmd)).To(Succeed())
			By("Allowing a subject that may create records of the target type")
			creator := operator(ctx, access.ActionCreate, resource.ID{Type: target})
			Expect(send(ctx, creator, cmd)).To(Succeed())
		},
		Entry("HTTP test_connection", "http_scan", "test_connection",
			resource.TypeHTTPServer, nil),
		Entry("HTTP sample of a stored server", "http_scan", "sample",
			resource.TypeHTTPServer,
			msgpack.EncodedJSON{"server": uuid.New().String()}),
		Entry("HTTP command with a grant", "http_scan", "other",
			resource.TypeHTTPServer,
			msgpack.EncodedJSON{"grant": uuid.New().String()}),
		Entry("WebSocket command with a grant", "websocket_scan", "other",
			resource.TypeWebsocketServer,
			msgpack.EncodedJSON{"grant": uuid.New().String()}),
		Entry("EtherCAT test_interface", "ethercat_scan", "test_interface",
			resource.TypeEtherCATMaster,
			msgpack.EncodedJSON{"interface": "eth0"}),
	)

	DescribeTable("ActsOn",
		func(taskType, cmdType string, args msgpack.EncodedJSON, expected resource.ID) {
			id, ok := MustSucceed2(apiframer.ActsOn(
				task.Task{Type: taskType, Rack: new(rack.Key(7))},
				task.Command{Type: cmdType, Args: args},
			))
			Expect(id).To(Equal(expected))
			Expect(ok).To(Equal(expected != resource.ID{}))
		},
		Entry("EtherCAT set_standalone", "ethercat_scan", "set_standalone",
			msgpack.EncodedJSON{"device": "B1E5E9B0-54D5-4D31-9C1B-7C3A0A3C2F11"},
			resource.ID{
				Type: resource.TypeEtherCATSlave,
				Key:  "b1e5e9b0-54d5-4d31-9c1b-7c3a0a3c2f11",
			}),
		Entry("EtherCAT disable_dewesoft_filter", "ethercat_scan",
			"disable_dewesoft_filter", nil, rack.Key(7).ResourceID()),
		Entry("OPC UA regenerate_certificate", "opc_scan", "regenerate_certificate",
			nil, rack.Key(7).ResourceID()),
		Entry("File browser list", "file_browser", "list", nil,
			rack.Key(7).ResourceID()),
		Entry("another command of the task type", "ethercat_scan", "test_interface",
			nil, resource.ID{}),
		Entry("the command name on another task type", "opc_scan", "list", nil,
			resource.ID{}),
		Entry("a task type with no such commands", "mqtt_scan", "list", nil,
			resource.ID{}),
		Entry("no task type", "", "list", nil, resource.ID{}),
	)

	It("Should need update access on all racks for a task on no rack", func() {
		id, ok := MustSucceed2(apiframer.ActsOn(
			task.Task{Type: "file_browser"},
			task.Command{Type: "list"},
		))
		Expect(ok).To(BeTrue())
		Expect(id).To(Equal(resource.ID{Type: resource.TypeRack}))
	})

	DescribeTable("Commands that act on a record",
		func(
			ctx SpecContext,
			taskType, cmdType string,
			target resource.Type,
			other string,
			onSlave bool,
		) {
			t := createTask(ctx, taskType)
			var args msgpack.EncodedJSON
			record, wrong := r.ResourceID(), slave.ResourceID(uuid.New())
			if onSlave {
				key := uuid.New()
				args = msgpack.EncodedJSON{"device": key.String()}
				record, wrong = slave.ResourceID(key), r.ResourceID()
			}
			cmd := command(t, cmdType, args)
			By("Refusing a subject that may only retrieve records")
			reader := operator(ctx, access.ActionRetrieve)
			Expect(send(ctx, reader, cmd)).To(MatchError(access.ErrDenied))
			By("Refusing a subject that may create records of the target type")
			creator := operator(ctx, access.ActionCreate, resource.ID{Type: target})
			Expect(send(ctx, creator, cmd)).To(MatchError(access.ErrDenied))
			By("Refusing a subject that may update only the task and another record")
			tasks := operator(ctx, access.ActionUpdate, t.ResourceID(), wrong)
			Expect(send(ctx, tasks, cmd)).To(MatchError(access.ErrDenied))
			By("Allowing a subject that may update the record")
			editor := operator(ctx, access.ActionUpdate, record)
			Expect(send(ctx, editor, cmd)).To(Succeed())
			By("Allowing another command of the task from a reader")
			Expect(send(ctx, reader, command(t, other, nil))).To(Succeed())
		},
		Entry("EtherCAT set_standalone", "ethercat_scan", "set_standalone",
			resource.TypeEtherCATMaster, "scan", true),
		Entry("EtherCAT disable_dewesoft_filter", "ethercat_scan",
			"disable_dewesoft_filter", resource.TypeEtherCATMaster, "scan", false),
		Entry("OPC UA regenerate_certificate", "opc_scan", "regenerate_certificate",
			resource.TypeOPCUAServer, "get_certificate", false),
		Entry("File browser list", "file_browser", "list",
			resource.TypeCertificate, "start", false),
	)

	DescribeTable("A set_standalone command that names no device",
		func(ctx SpecContext, args msgpack.EncodedJSON) {
			Expect(apiframer.ActsOn(
				task.Task{Type: "ethercat_scan"},
				task.Command{Type: "set_standalone", Args: args},
			)).Error().To(MatchError(validate.ErrValidation))
			t := createTask(ctx, "ethercat_scan")
			subject := operator(ctx, access.ActionUpdate, t.ResourceID())
			Expect(send(ctx, subject, command(t, "set_standalone", args))).
				To(MatchError(validate.ErrValidation))
		},
		Entry("no arguments", nil),
		Entry("a device that is not a key", msgpack.EncodedJSON{"device": "slave"}),
	)

	It("Should also check the grant of a command that acts on the rack", func(
		ctx SpecContext,
	) {
		t := createTask(ctx, "opc_scan")
		subject := operator(ctx, access.ActionUpdate, r.ResourceID())
		Expect(send(ctx, subject, command(
			t,
			"regenerate_certificate",
			msgpack.EncodedJSON{"grant": uuid.New().String()},
		))).To(MatchError(access.ErrDenied))
	})

	It("Should allow a command of another task type with the same name", func(
		ctx SpecContext,
	) {
		t := createTask(ctx, "mqtt_scan")
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(ctx, subject, command(t, "list", nil))).To(Succeed())
	})

	It("Should refuse a list command for a task that does not exist", func(
		ctx SpecContext,
	) {
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(ctx, subject, task.Command{
			Task: uuid.New(),
			Type: "list",
			Key:  "cmd",
		})).To(MatchError(access.ErrDenied))
	})

	It("Should return the error of a failed task read", func(ctx SpecContext) {
		t := createTask(ctx, "kafka_scan")
		api := openService(svc, db, apiframer.ServiceConfig{
			DB: gorp.Wrap(unreadableTasks{DB: db.DB}),
		})
		subject := operator(ctx, access.ActionUpdate, t.ResourceID())
		Expect(sendTo(ctx, api, subject, command(t, "test_connection", nil))).
			To(MatchError(errTaskRead))
	})

	DescribeTable("Samples that only read a stored record",
		func(ctx SpecContext, taskType string) {
			t := createTask(ctx, taskType)
			subject := operator(ctx, access.ActionRetrieve)
			Expect(send(ctx, subject, command(t, "sample", nil))).To(Succeed())
		},
		Entry("Kafka", "kafka_scan"),
		Entry("MQTT", "mqtt_scan"),
	)

	DescribeTable("Commands of the MQTT, RTSP, and Sift scan tasks",
		func(ctx SpecContext, taskType, stored string, target resource.Type) {
			t := createTask(ctx, taskType)
			reader := operator(ctx, access.ActionRetrieve)
			By("Allowing a command that names a stored record from a reader")
			Expect(send(ctx, reader, command(t, stored, nil))).To(Succeed())
			granted := command(
				t, stored, msgpack.EncodedJSON{"grant": uuid.New().String()},
			)
			By("Refusing a command with a grant from a reader")
			Expect(send(ctx, reader, granted)).To(MatchError(access.ErrDenied))
			By("Allowing it from a subject that may create records of the target type")
			creator := operator(ctx, access.ActionCreate, resource.ID{Type: target})
			Expect(send(ctx, creator, granted)).To(Succeed())
			By("Allowing a connection test from a subject that may update the task")
			editor := operator(ctx, access.ActionUpdate, t.ResourceID())
			Expect(send(ctx, editor, command(t, "test_connection", nil))).
				To(Succeed())
		},
		Entry("MQTT browse", "mqtt_scan", "browse", resource.TypeMqttBroker),
		Entry("MQTT browse_sparkplug", "mqtt_scan", "browse_sparkplug",
			resource.TypeMqttBroker),
		Entry("RTSP start", "rtsp_scan", "start", resource.TypeRTSPCamera),
		Entry("Sift list_assets", "sift_scan", "list_assets",
			resource.TypeSiftEnvironment),
		Entry("Sift list_uploads", "sift_scan", "list_uploads",
			resource.TypeSiftEnvironment),
		Entry("Sift upload", "sift_scan", "upload", resource.TypeSiftEnvironment),
	)

	It("Should allow a connection test on a scan task that the check does not cover",
		func(ctx SpecContext) {
			t := createTask(ctx, "labjack_scan")
			subject := operator(ctx, access.ActionRetrieve)
			Expect(send(ctx, subject, command(t, "test_connection", nil))).
				To(Succeed())
		},
	)

	DescribeTable("OPC UA commands",
		func(
			ctx SpecContext,
			cmdType string,
			args msgpack.EncodedJSON,
			allowed bool,
		) {
			t := createTask(ctx, "opc_scan")
			subject := operator(ctx, access.ActionRetrieve)
			err := send(ctx, subject, command(t, cmdType, args))
			if allowed {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(access.ErrDenied))
			}
		},
		Entry("test_connection", "test_connection", nil, false),
		Entry("get_endpoints", "get_endpoints", nil, false),
		Entry("browse with a connection", "browse", msgpack.EncodedJSON{
			"connection": map[string]any{"endpoint": "opc.tcp://plc:4840"},
		}, false),
		Entry("browse_variables with a connection", "browse_variables", nil, false),
		Entry("read_node with a connection", "read_node", nil, false),
		Entry("browse of a stored server", "browse", msgpack.EncodedJSON{
			"device": "server",
		}, true),
		Entry("browse_variables of a stored server", "browse_variables",
			msgpack.EncodedJSON{"device": "server"}, true),
		Entry("read_node of a stored server", "read_node", msgpack.EncodedJSON{
			"device": "server",
		}, true),
		Entry("browse with a server connection", "browse", msgpack.EncodedJSON{
			"serverConnection": map[string]any{"endpoint": "opc.tcp://plc:4840"},
		}, false),
		Entry("get_certificate", "get_certificate", nil, true),
		Entry("get_certificate with a grant", "get_certificate", msgpack.EncodedJSON{
			"grant": uuid.New().String(),
		}, false),
		Entry("browse of a stored server with a grant", "browse", msgpack.EncodedJSON{
			"device": "server",
			"grant":  uuid.New().String(),
		}, false),
	)

	It("Should allow an operator to start and stop a scan task", func(
		ctx SpecContext,
	) {
		t := createTask(ctx, "opc_scan")
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(
			ctx,
			subject,
			command(t, "start", nil),
			command(t, "stop", nil),
		)).To(Succeed())
	})

	It("Should refuse a connection test for a task that does not exist", func(
		ctx SpecContext,
	) {
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(ctx, subject, task.Command{
			Task: uuid.New(),
			Type: "test_connection",
			Key:  "cmd",
		})).To(MatchError(access.ErrDenied))
	})

	It("Should allow a connection test for a task that does not exist from a subject "+
		"that may update the task",
		func(ctx SpecContext) {
			key := uuid.New()
			subject := operator(ctx, access.ActionUpdate, task.ResourceID(key))
			Expect(send(ctx, subject, task.Command{
				Task: key,
				Type: "test_connection",
				Key:  "cmd",
			})).To(Succeed())
		},
	)

	It("Should refuse a sample that is not a command", func(ctx SpecContext) {
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(ctx, subject, "test_connection")).
			To(MatchError(validate.ErrValidation))
	})

	It("Should check a command after other commands in one frame", func(
		ctx SpecContext,
	) {
		t := createTask(ctx, "kafka_scan")
		subject := operator(ctx, access.ActionRetrieve)
		Expect(send(
			ctx,
			subject,
			command(t, "browse", nil),
			command(t, "test_connection", nil),
		)).To(MatchError(access.ErrDenied))
	})
})
