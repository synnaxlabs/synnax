// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	logix "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	tcpserver "github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	udpsocket "github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	websocketserver "github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// newDevice is what the specs choose for a device that they create.
type newDevice struct {
	name string
	// project is nil for a global device.
	project *project.Key
	// renameIfTaken gives the device a free name when another one holds its name.
	renameIfTaken bool
}

// typedDevice makes the calls of one device type that the specs of its project and its
// name need.
type typedDevice interface {
	// create stores a device.
	create(ctx context.Context, tx gorp.Tx, d newDevice) (resource.ID, error)
	// set sets a field of the device last created.
	set(ctx context.Context, tx gorp.Tx, field string, value any) error
	// inProject returns the devices that the projects filter matches.
	inProject(ctx context.Context, snap gorp.Snapshot, p project.Key) (
		[]resource.ID, error,
	)
	// stored returns the records of the devices that the projects filter matches.
	stored(ctx context.Context, snap gorp.Snapshot, p project.Key) (any, error)
}

// deviceRecord is a stored device D with the key K.
type deviceRecord[K gorp.Key] interface {
	GorpKey() K
	ResourceID() resource.ID
}

// deviceRetrieve is a retrieve query of the devices D.
type deviceRetrieve[D, Q any] interface {
	Entries(devices *[]D) Q
	Exec(ctx context.Context, snap gorp.Snapshot) error
}

// deviceWriter is a writer of the devices D.
type deviceWriter[D, W any] interface {
	WithRenameIfTaken(rename bool) W
	Create(ctx context.Context, device *D) error
}

// deviceCalls implements typedDevice for the devices D with the key K, the writer W,
// and the query Q.
type deviceCalls[
	K gorp.Key,
	D deviceRecord[K],
	W deviceWriter[D, W],
	Q deviceRetrieve[D, Q],
] struct {
	key    K
	record func(name string, p *project.Key) D
	writer func(gorp.Tx) W
	apply  func(context.Context, W, K, patch.Set) error
	query  func(project.Key) Q
}

func (d *deviceCalls[K, D, W, Q]) create(
	ctx context.Context,
	tx gorp.Tx,
	n newDevice,
) (resource.ID, error) {
	r := d.record(n.name, n.project)
	if err := d.writer(tx).
		WithRenameIfTaken(n.renameIfTaken).
		Create(ctx, &r); err != nil {
		return resource.ID{}, err
	}
	d.key = r.GorpKey()
	return r.ResourceID(), nil
}

func (d *deviceCalls[K, D, W, Q]) set(
	ctx context.Context,
	tx gorp.Tx,
	field string,
	value any,
) error {
	return d.apply(
		ctx, d.writer(tx), d.key, patch.Set{Path: []string{field}, Value: value},
	)
}

func (d *deviceCalls[K, D, W, Q]) stored(
	ctx context.Context,
	snap gorp.Snapshot,
	p project.Key,
) (any, error) {
	return d.records(ctx, snap, p)
}

func (d *deviceCalls[K, D, W, Q]) records(
	ctx context.Context,
	snap gorp.Snapshot,
	p project.Key,
) (records []D, err error) {
	return records, d.query(p).Entries(&records).Exec(ctx, snap)
}

func (d *deviceCalls[K, D, W, Q]) inProject(
	ctx context.Context,
	snap gorp.Snapshot,
	p project.Key,
) ([]resource.ID, error) {
	records, err := d.records(ctx, snap, p)
	if err != nil {
		return nil, err
	}
	ids := make([]resource.ID, len(records))
	for i, r := range records {
		ids[i] = r.ResourceID()
	}
	return ids, nil
}

var _ = Describe("Devices in a project", Ordered, ContinueOnFailure, func() {
	var (
		layer  *service.Layer
		db     *gorp.DB
		rk     rack.Key
		ecat   master.Master
		apiKey secret.Secret
		stand3 project.Key
		stand4 project.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = svclayer.Start(ctx, node)
		// These types refuse a rack that does not run their integration.
		r := rack.Rack{Name: "Fridge", Integrations: []rack.Integration{
			rack.IntegrationKafka,
			rack.IntegrationLogix,
			rack.IntegrationMqtt,
			rack.IntegrationRTSP,
			rack.IntegrationSift,
		}}
		ecat = master.Master{Name: "Fridge bus", Interface: "eth0"}
		apiKey.Variant = secret.StoredSecret{
			Name: "Fridge API key",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			rk, ecat.Rack = r.Key, r.Key
			if err := layer.Secret.NewWriter(tx).
				Create(ctx, &apiKey, []byte("key")); err != nil {
				return err
			}
			return layer.EtherCAT.Masters.NewWriter(tx).Create(ctx, &ecat)
		})).To(Succeed())
	})
	BeforeEach(func(ctx SpecContext) {
		create := func() project.Key {
			GinkgoHelper()
			p := project.Project{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Project.NewWriter(tx).Create(ctx, &p)
			})).To(Succeed())
			return p.Key
		}
		stand3, stand4 = create(), create()
	})

	var (
		tlsTransport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}}}
		address = net.Address{Host: "fridge.example.com"}
	)
	everyType := []TableEntry{
		Entry("CAN bus", &deviceCalls[
			canbus.Key, canbus.Bus, canbus.Writer, canbus.Retrieve,
		]{
			record: func(name string, p *project.Key) canbus.Bus {
				return defaults.Fill(canbus.Bus{
					Rack:    rk,
					Name:    name,
					Project: p,
					Adapter: canbus.Adapter{
						Variant: canbus.SocketcanAdapter{Interface: "can0"},
					},
					Fd: new(defaults.Fill(canbus.FD{})),
				})
			},
			writer: func(tx gorp.Tx) canbus.Writer {
				return layer.CAN.Buses.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w canbus.Writer, key canbus.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, canbus.NewSetAction(canbus.SetPayload(s)))
			},
			query: func(p project.Key) canbus.Retrieve {
				return layer.CAN.Buses.NewRetrieve().Where(canbus.MatchProjects(p))
			},
		}),
		Entry("EtherCAT master", &deviceCalls[
			master.Key, master.Master, master.Writer, master.Retrieve,
		]{
			record: func(name string, p *project.Key) master.Master {
				return defaults.Fill(master.Master{
					Rack:      rk,
					Name:      name,
					Project:   p,
					Interface: "eth" + uuid.New().String()[:8],
				})
			},
			writer: func(tx gorp.Tx) master.Writer {
				return layer.EtherCAT.Masters.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w master.Writer, key master.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, master.NewSetAction(master.SetPayload(s)))
			},
			query: func(p project.Key) master.Retrieve {
				return layer.EtherCAT.Masters.NewRetrieve().
					Where(master.MatchProjects(p))
			},
		}),
		Entry("EtherCAT slave", &deviceCalls[
			slave.Key, slave.Slave, slave.Writer, slave.Retrieve,
		]{
			record: func(name string, p *project.Key) slave.Slave {
				return defaults.Fill(slave.Slave{
					Rack:        rk,
					Name:        name,
					Project:     p,
					Serial:      uint64(rand.Uint32()),
					VendorID:    2,
					ProductCode: 0x0C1E3052,
					Master:      ecat.Key,
					SwitchedAt:  new(telem.Now()),
					Settings:    new(slave.Settings{}),
					OpMode:      new(slave.OpModeChoice{}),
				})
			},
			writer: func(tx gorp.Tx) slave.Writer {
				return layer.EtherCAT.Slaves.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w slave.Writer, key slave.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, slave.NewSetAction(slave.SetPayload(s)))
			},
			query: func(p project.Key) slave.Retrieve {
				return layer.EtherCAT.Slaves.NewRetrieve().Where(slave.MatchProjects(p))
			},
		}),
		Entry("HTTP server", &deviceCalls[
			httpserver.Key, httpserver.Server, httpserver.Writer, httpserver.Retrieve,
		]{
			record: func(name string, p *project.Key) httpserver.Server {
				return defaults.Fill(httpserver.Server{
					Rack:      rk,
					Name:      name,
					Project:   p,
					Address:   address,
					Transport: tlsTransport,
					Auth:      auth.Auth{Variant: auth.NoneAuth{}},
				})
			},
			writer: func(tx gorp.Tx) httpserver.Writer {
				return layer.HTTP.Servers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w httpserver.Writer, key httpserver.Key, s patch.Set,
			) error {
				return w.Apply(
					ctx,
					key,
					httpserver.NewSetAction(httpserver.SetPayload(s)),
				)
			},
			query: func(p project.Key) httpserver.Retrieve {
				return layer.HTTP.Servers.NewRetrieve().
					Where(httpserver.MatchProjects(p))
			},
		}),
		Entry("Kafka cluster", &deviceCalls[
			cluster.Key, cluster.Cluster, cluster.Writer, cluster.Retrieve,
		]{
			record: func(name string, p *project.Key) cluster.Cluster {
				return defaults.Fill(cluster.Cluster{
					Rack:      rk,
					Name:      name,
					Project:   p,
					Brokers:   []net.Address{address},
					Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
					Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
				})
			},
			writer: func(tx gorp.Tx) cluster.Writer {
				return layer.Kafka.Clusters.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w cluster.Writer, key cluster.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, cluster.NewSetAction(cluster.SetPayload(s)))
			},
			query: func(p project.Key) cluster.Retrieve {
				return layer.Kafka.Clusters.NewRetrieve().
					Where(cluster.MatchProjects(p))
			},
		}),
		Entry("LabJack device", &deviceCalls[
			labjack.Key, labjack.Device, labjack.Writer, labjack.Retrieve,
		]{
			record: func(name string, p *project.Key) labjack.Device {
				return defaults.Fill(labjack.Device{
					Rack:       rk,
					Name:       name,
					Project:    p,
					Serial:     rand.Uint32(),
					Connection: labjack.ConnectionUSB,
					Model:      labjack.ModelT7,
				})
			},
			writer: func(tx gorp.Tx) labjack.Writer {
				return layer.LabJack.Devices.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w labjack.Writer, key labjack.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, labjack.NewSetAction(labjack.SetPayload(s)))
			},
			query: func(p project.Key) labjack.Retrieve {
				return layer.LabJack.Devices.NewRetrieve().
					Where(labjack.MatchProjects(p))
			},
		}),
		Entry("Logix controller", &deviceCalls[
			logix.Key, logix.Controller, logix.Writer, logix.Retrieve,
		]{
			record: func(name string, p *project.Key) logix.Controller {
				return defaults.Fill(logix.Controller{
					Rack:    rk,
					Name:    name,
					Project: p,
					Address: address,
				})
			},
			writer: func(tx gorp.Tx) logix.Writer {
				return layer.Logix.Controllers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w logix.Writer, key logix.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, logix.NewSetAction(logix.SetPayload(s)))
			},
			query: func(p project.Key) logix.Retrieve {
				return layer.Logix.Controllers.NewRetrieve().
					Where(logix.MatchProjects(p))
			},
		}),
		Entry("Modbus server", &deviceCalls[
			modbus.Key, modbus.Server, modbus.Writer, modbus.Retrieve,
		]{
			record: func(name string, p *project.Key) modbus.Server {
				s := modbustestutil.NewServer(rk)
				s.Name, s.Project = name, p
				return s
			},
			writer: func(tx gorp.Tx) modbus.Writer {
				return layer.Modbus.Servers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w modbus.Writer, key modbus.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, modbus.NewSetAction(modbus.SetPayload(s)))
			},
			query: func(p project.Key) modbus.Retrieve {
				return layer.Modbus.Servers.NewRetrieve().Where(modbus.MatchProjects(p))
			},
		}),
		Entry("MQTT broker", &deviceCalls[
			broker.Key, broker.Broker, broker.Writer, broker.Retrieve,
		]{
			record: func(name string, p *project.Key) broker.Broker {
				return defaults.Fill(broker.Broker{
					Rack:      rk,
					Name:      name,
					Project:   p,
					Address:   address,
					Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
					Auth:      broker.Auth{Variant: broker.NoneAuth{}},
					ClientID:  new("fridge"),
				})
			},
			writer: func(tx gorp.Tx) broker.Writer {
				return layer.MQTT.Brokers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w broker.Writer, key broker.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, broker.NewSetAction(broker.SetPayload(s)))
			},
			query: func(p project.Key) broker.Retrieve {
				return layer.MQTT.Brokers.NewRetrieve().Where(broker.MatchProjects(p))
			},
		}),
		Entry("NI chassis", &deviceCalls[
			chassis.Key, chassis.Chassis, chassis.Writer, chassis.Retrieve,
		]{
			record: func(name string, p *project.Key) chassis.Chassis {
				return defaults.Fill(chassis.Chassis{
					Rack:         rk,
					Name:         name,
					Project:      p,
					Serial:       uuid.New().String(),
					ResourceName: uuid.New().String(),
					Model:        "PXIe-1071",
				})
			},
			writer: func(tx gorp.Tx) chassis.Writer {
				return layer.NI.Chassis.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w chassis.Writer, key chassis.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, chassis.NewSetAction(chassis.SetPayload(s)))
			},
			query: func(p project.Key) chassis.Retrieve {
				return layer.NI.Chassis.NewRetrieve().Where(chassis.MatchProjects(p))
			},
		}),
		Entry("NI device", &deviceCalls[
			ni.Key, ni.Device, ni.Writer, ni.Retrieve,
		]{
			record: func(name string, p *project.Key) ni.Device {
				return defaults.Fill(ni.Device{
					Rack:         rk,
					Name:         name,
					Project:      p,
					Serial:       new(uuid.New().String()),
					ResourceName: uuid.New().String(),
					Model:        "PXI-6255",
					Hardware:     new(ni.Hardware{}),
					Identifier:   new("D" + uuid.New().String()[:8]),
				})
			},
			writer: func(tx gorp.Tx) ni.Writer {
				return layer.NI.Devices.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w ni.Writer, key ni.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, ni.NewSetAction(ni.SetPayload(s)))
			},
			query: func(p project.Key) ni.Retrieve {
				return layer.NI.Devices.NewRetrieve().Where(ni.MatchProjects(p))
			},
		}),
		Entry("OPC UA server", &deviceCalls[
			opcua.Key, opcua.Server, opcua.Writer, opcua.Retrieve,
		]{
			record: func(name string, p *project.Key) opcua.Server {
				return defaults.Fill(opcua.Server{
					Rack:       rk,
					Name:       name,
					Project:    p,
					Connection: opcua.Connection{Endpoint: "opc.tcp://fridge:4840"},
				})
			},
			writer: func(tx gorp.Tx) opcua.Writer {
				return layer.OPCUA.Servers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w opcua.Writer, key opcua.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, opcua.NewSetAction(opcua.SetPayload(s)))
			},
			query: func(p project.Key) opcua.Retrieve {
				return layer.OPCUA.Servers.NewRetrieve().Where(opcua.MatchProjects(p))
			},
		}),
		Entry("RTSP camera", &deviceCalls[
			camera.Key, camera.Camera, camera.Writer, camera.Retrieve,
		]{
			record: func(name string, p *project.Key) camera.Camera {
				return defaults.Fill(camera.Camera{
					Rack:    rk,
					Name:    name,
					Project: p,
					Address: address,
				})
			},
			writer: func(tx gorp.Tx) camera.Writer {
				return layer.RTSP.Cameras.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w camera.Writer, key camera.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, camera.NewSetAction(camera.SetPayload(s)))
			},
			query: func(p project.Key) camera.Retrieve {
				return layer.RTSP.Cameras.NewRetrieve().Where(camera.MatchProjects(p))
			},
		}),
		Entry("serial port", &deviceCalls[
			port.Key, port.Port, port.Writer, port.Retrieve,
		]{
			record: func(name string, p *project.Key) port.Port {
				return defaults.Fill(port.Port{
					Rack:    rk,
					Name:    name,
					Project: p,
					Path:    "/dev/ttyUSB0",
				})
			},
			writer: func(tx gorp.Tx) port.Writer {
				return layer.Serial.Ports.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w port.Writer, key port.Key, s patch.Set,
			) error {
				return w.Apply(ctx, key, port.NewSetAction(port.SetPayload(s)))
			},
			query: func(p project.Key) port.Retrieve {
				return layer.Serial.Ports.NewRetrieve().Where(port.MatchProjects(p))
			},
		}),
		Entry("Sift environment", &deviceCalls[
			environment.Key, environment.Environment, environment.Writer, environment.Retrieve,
		]{
			record: func(name string, p *project.Key) environment.Environment {
				return defaults.Fill(environment.Environment{
					Rack:    rk,
					Name:    name,
					Project: p,
					Address: address,
					Transport: environment.Transport{
						Variant: environment.PlaintextTransport{},
					},
					APIKey: new(apiKey.Base().Key),
				})
			},
			writer: func(tx gorp.Tx) environment.Writer {
				return layer.Sift.Environments.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w environment.Writer, key environment.Key, s patch.Set,
			) error {
				return w.Apply(
					ctx,
					key,
					environment.NewSetAction(environment.SetPayload(s)),
				)
			},
			query: func(p project.Key) environment.Retrieve {
				return layer.Sift.Environments.NewRetrieve().
					Where(environment.MatchProjects(p))
			},
		}),
		Entry("TCP server", &deviceCalls[
			tcpserver.Key, tcpserver.Server, tcpserver.Writer, tcpserver.Retrieve,
		]{
			record: func(name string, p *project.Key) tcpserver.Server {
				return defaults.Fill(tcpserver.Server{
					Rack:    rk,
					Name:    name,
					Project: p,
					Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
				})
			},
			writer: func(tx gorp.Tx) tcpserver.Writer {
				return layer.TCP.Servers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w tcpserver.Writer, key tcpserver.Key, s patch.Set,
			) error {
				return w.Apply(
					ctx,
					key,
					tcpserver.NewSetAction(tcpserver.SetPayload(s)),
				)
			},
			query: func(p project.Key) tcpserver.Retrieve {
				return layer.TCP.Servers.NewRetrieve().Where(tcpserver.MatchProjects(p))
			},
		}),
		Entry("UDP socket", &deviceCalls[
			udpsocket.Key, udpsocket.Socket, udpsocket.Writer, udpsocket.Retrieve,
		]{
			record: func(name string, p *project.Key) udpsocket.Socket {
				return defaults.Fill(udpsocket.Socket{
					Rack:    rk,
					Name:    name,
					Project: p,
					Local:   net.BindAddress{Port: new(uint16(5020))},
					Remote:  &net.Endpoint{Host: "10.0.0.5", Port: 5021},
				})
			},
			writer: func(tx gorp.Tx) udpsocket.Writer {
				return layer.UDP.Sockets.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w udpsocket.Writer, key udpsocket.Key, s patch.Set,
			) error {
				return w.Apply(
					ctx,
					key,
					udpsocket.NewSetAction(udpsocket.SetPayload(s)),
				)
			},
			query: func(p project.Key) udpsocket.Retrieve {
				return layer.UDP.Sockets.NewRetrieve().Where(udpsocket.MatchProjects(p))
			},
		}),
		Entry("WebSocket server", &deviceCalls[
			websocketserver.Key, websocketserver.Server, websocketserver.Writer, websocketserver.Retrieve,
		]{
			record: func(name string, p *project.Key) websocketserver.Server {
				return defaults.Fill(websocketserver.Server{
					Rack:      rk,
					Name:      name,
					Project:   p,
					Address:   address,
					Transport: tlsTransport,
					Auth:      auth.Auth{Variant: auth.NoneAuth{}},
				})
			},
			writer: func(tx gorp.Tx) websocketserver.Writer {
				return layer.WebSocket.Servers.NewWriter(tx)
			},
			apply: func(
				ctx context.Context, w websocketserver.Writer, key websocketserver.Key, s patch.Set,
			) error {
				return w.Apply(
					ctx,
					key,
					websocketserver.NewSetAction(websocketserver.SetPayload(s)),
				)
			},
			query: func(p project.Key) websocketserver.Retrieve {
				return layer.WebSocket.Servers.NewRetrieve().
					Where(websocketserver.MatchProjects(p))
			},
		}),
	}

	// create stores a device with a name that no other one holds.
	create := func(ctx SpecContext, d typedDevice, p *project.Key) resource.ID {
		GinkgoHelper()
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = d.create(ctx, tx, newDevice{
				name: "Fridge " + uuid.New().String(), project: p,
			})
			return err
		})).To(Succeed())
		return id
	}
	inProject := func(ctx SpecContext, d typedDevice, p project.Key) []resource.ID {
		GinkgoHelper()
		return MustSucceed(d.inProject(ctx, db, p))
	}
	exists := func(ctx SpecContext, id resource.ID) bool {
		GinkgoHelper()
		return len(MustSucceed(layer.Resource.Retrieve(
			ctx, db, func(resource.ID) bool { return true }, id,
		))) == 1
	}

	DescribeTable("Should move a device into a project",
		func(ctx SpecContext, d typedDevice) {
			id := create(ctx, d, nil)
			Expect(inProject(ctx, d, stand3)).To(BeEmpty())
			for _, p := range []project.Key{stand3, stand4} {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return d.set(ctx, tx, "project", p)
				})).To(Succeed())
				Expect(inProject(ctx, d, p)).To(Equal([]resource.ID{id}))
			}
			Expect(inProject(ctx, d, stand3)).To(BeEmpty())
		},
		everyType,
	)

	It("Should take the modules of a chassis along to another project", func(
		ctx SpecContext,
	) {
		tx := DeferClose(db.OpenTx())
		c := chassis.Chassis{
			Rack:         rk,
			Name:         "Fridge",
			Serial:       uuid.New().String(),
			ResourceName: uuid.New().String(),
			Model:        "PXIe-1071",
			Project:      &stand4,
		}
		Expect(layer.NI.Chassis.NewWriter(tx).Create(ctx, &c)).To(Succeed())
		d := ni.Device{
			Rack:         rk,
			Name:         "Fridge module",
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
			Chassis:      &c.Key,
		}
		Expect(layer.NI.Devices.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		Expect(layer.NI.Chassis.NewWriter(tx).Apply(ctx, c.Key, chassis.NewSetAction(
			chassis.SetPayload{Path: []string{"project"}, Value: stand3},
		))).To(Succeed())
		var devices []ni.Device
		Expect(layer.NI.Devices.NewRetrieve().
			Where(ni.MatchProjects(stand3)).
			Entries(&devices).
			Exec(ctx, tx)).To(Succeed())
		Expect(devices).To(HaveExactElements(HaveField("Key", d.Key)))

		By("leaving them there when the chassis becomes global")
		Expect(layer.NI.Chassis.NewWriter(tx).Apply(
			ctx,
			c.Key,
			chassis.NewRemoveAction(chassis.RemovePayload{Key: "project"}),
		)).To(Succeed())
		Expect(layer.NI.Devices.NewRetrieve().
			Where(ni.MatchKeys(d.Key)).
			Entry(&d).
			Exec(ctx, tx)).To(Succeed())
		Expect(d.Project).To(Equal(&stand3))
	})

	It("Should take the slaves of a master along to another project", func(
		ctx SpecContext,
	) {
		tx := DeferClose(db.OpenTx())
		move := func(to project.Key) {
			GinkgoHelper()
			Expect(layer.EtherCAT.Masters.NewWriter(tx).Apply(
				ctx,
				ecat.Key,
				master.NewSetAction(
					master.SetPayload{Path: []string{"project"}, Value: to},
				),
			)).To(Succeed())
		}
		move(stand4)
		s := slave.Slave{Rack: rk, Name: "Fridge", Serial: 1001, Master: ecat.Key}
		Expect(layer.EtherCAT.Slaves.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		move(stand3)
		var slaves []slave.Slave
		Expect(layer.EtherCAT.Slaves.NewRetrieve().
			Where(slave.MatchProjects(stand3)).
			Entries(&slaves).
			Exec(ctx, tx)).To(Succeed())
		Expect(slaves).To(ContainElement(HaveField("Key", s.Key)))
	})

	nameOf := func(ctx SpecContext, snap gorp.Snapshot, id resource.ID) string {
		GinkgoHelper()
		return MustSucceed(layer.Resource.Names(ctx, snap, []resource.ID{id}))[0]
	}

	Describe("Files", func() {
		// foundTypes are the types that only a scan makes.
		foundTypes := set.New(
			resource.TypeEtherCATMaster,
			resource.TypeEtherCATSlave,
			resource.TypeLabjackDevice,
			resource.TypeNIChassis,
			resource.TypeNIDevice,
		)
		// settings are the fields in the file of each type, beside its version, type,
		// and name. The rest of a device stays in the Core.
		settings := map[resource.Type][]string{
			resource.TypeCANBus:         {"adapter", "bitrate", "listen_only", "fd"},
			resource.TypeEtherCATMaster: {},
			resource.TypeEtherCATSlave: {
				"identifier", "disabled", "op_mode", "startup_parameters",
			},
			resource.TypeHTTPServer: {
				"transport", "address", "base_path", "timeout",
				"max_concurrent_requests", "auth", "health_check",
			},
			resource.TypeKafkaCluster:    {"brokers", "transport", "auth"},
			resource.TypeLabjackDevice:   {"identifier"},
			resource.TypeLogixController: {"address", "path"},
			resource.TypeModbusServer:    {"connection", "request_policy"},
			resource.TypeMqttBroker: {
				"address", "transport", "auth", "client_id", "keep_alive", "sparkplug",
			},
			resource.TypeNIChassis:       {},
			resource.TypeNIDevice:        {"identifier"},
			resource.TypeOPCUAServer:     {"connection"},
			resource.TypeRTSPCamera:      {"address", "transport", "auth"},
			resource.TypeSerialPort:      {"path", "line"},
			resource.TypeSiftEnvironment: {"address", "transport", "api_key"},
			resource.TypeTCPServer:       {"address"},
			resource.TypeUDPSocket:       {"local", "remote"},
			resource.TypeWebsocketServer: {
				"transport", "address", "path", "query", "auth", "headers",
				"max_message_size",
			},
		}
		// file returns the path and the text of the one file of the type t in p.
		file := func(
			ctx SpecContext, t resource.Type, p project.Key,
		) (string, string) {
			GinkgoHelper()
			tree := session.NewTree(
				ctx, layer.ImEx, layer.Channel, layer.Resource, db, nil,
				project.ResourceID(p),
			)
			files := MustSucceed(tree.Files(t))
			Expect(files).To(HaveLen(1))
			return files[0].Path, string(MustSucceed(json.Marshal(files[0].Envelope)))
		}
		apply := func(ctx SpecContext, text string, p project.Key) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := session.ApplyImport(
					ctx,
					layer.ImEx,
					layer.Channel,
					layer.Resource,
					tx,
					session.File{Text: text, Tree: true, Options: imex.ImportOptions{
						Parent: project.ResourceID(p), Rack: rk.ResourceID(),
					}},
					impact.ApplyOptions{},
				)
				return err
			})
		}

		DescribeTable("Should change nothing when the file of a device goes back",
			func(ctx SpecContext, d typedDevice) {
				// JSON writes a list that is nil as an empty one, as every client reads
				// it.
				stored := func() string {
					GinkgoHelper()
					devices := MustSucceed(d.stored(ctx, db, stand3))
					return string(MustSucceed(json.Marshal(devices)))
				}
				id := create(ctx, d, &stand3)
				before := stored()
				Expect(before).To(ContainSubstring(id.Key))
				at, text := file(ctx, id.Type, stand3)
				Expect(at).
					To(MatchRegexp(`^projects/[^/]+/devices/fridge [^/]+\.json$`))
				Expect(apply(ctx, text, stand3)).To(Succeed())
				Expect(stored()).To(MatchJSON(before))
			},
			everyType,
		)

		DescribeTable("Should write only the settings of a device",
			func(ctx SpecContext, d typedDevice) {
				id := create(ctx, d, &stand3)
				_, text := file(ctx, id.Type, stand3)
				var fields map[string]jsontext.Value
				Expect(json.Unmarshal([]byte(text), &fields)).To(Succeed())
				Expect(slices.Collect(maps.Keys(fields))).To(ConsistOf(
					append([]string{"version", "type", "name"}, settings[id.Type]...),
				))
			},
			everyType,
		)

		DescribeTable("Should plan the delete of a device whose file is gone",
			func(ctx SpecContext, d typedDevice) {
				id := create(ctx, d, &stand3)
				files, _ := MustSucceed2(layer.Applier.Export(ctx, db, session.Units{
					Projects: []project.Key{stand3},
				}, nil))
				at, _ := file(ctx, id.Type, stand3)
				texts := make(map[string]string)
				for path, text := range Contents(files) {
					texts[path] = string(text)
				}
				folder, rest, _ := strings.Cut(at, "/devices/")
				hash := strings.Repeat("a", 40)
				unit := session.Unit{
					Path: folder, Project: &stand3, Files: texts, Commit: hash,
				}
				delete(unit.Files, imex.FormatFilename)
				first := MustSucceed(layer.Applier.Read(ctx, unit))
				unit.Base, unit.BaseFiles = &hash, unit.Files
				unit.Files, unit.Commit = maps.Clone(
					unit.Files,
				), strings.Repeat(
					"b",
					40,
				)
				delete(unit.Files, at)
				second := MustSucceed(layer.Applier.Read(ctx, unit))
				tx := DeferClose(db.OpenTx())
				Expect(MustSucceed(
					layer.Applier.Apply(ctx, tx, first, session.UnitOptions{}),
				).Lines).To(BeEmpty())
				Expect(MustSucceed(
					layer.Applier.Apply(ctx, tx, second, session.UnitOptions{}),
				).Lines).To(ConsistOf(SatisfyAll(
					HaveField("Path", "devices/"+rest),
					HaveField("Change", impact.UnitChangeDelete),
				)))
				Expect(d.inProject(ctx, tx, stand3)).To(BeEmpty())
			},
			everyType,
		)

		DescribeTable("Should add no file to a copy of the project",
			func(ctx SpecContext, d typedDevice) {
				create(ctx, d, &stand3)
				files := Contents(MustSucceed(layer.Bundle.Export(
					ctx,
					db,
					stand3,
					func(resource.ID) bool { return true },
				)))
				Expect(slices.Collect(maps.Keys(files))).To(ConsistOf(
					imex.FormatFilename, MatchRegexp(`^projects/[^/]+/project\.json$`),
				))
			},
			everyType,
		)

		DescribeTable("Should send the stored device to each client after an apply",
			func(ctx SpecContext, d typedDevice) {
				id := create(ctx, d, &stand3)
				_, text := file(ctx, id.Type, stand3)
				var ch channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchHandles("sy_"+string(id.Type)+"_action_set")).
					Entry(&ch).
					Exec(ctx, db)).To(Succeed())
				streamer := svctestutil.OpenStreamer(ctx, layer.Framer, ch.Key())
				Expect(apply(ctx, text, stand3)).To(Succeed())
				batch := svctestutil.ReceiveJSON[struct {
					Key     uuid.UUID        `json:"key"`
					Actions []jsontext.Value `json:"actions"`
				}](streamer)
				Expect(batch.Key.String()).To(Equal(id.Key))
				Expect(batch.Actions).To(HaveLen(1))
				Expect(string(batch.Actions[0])).To(SatisfyAll(
					ContainSubstring(`"type":"create"`),
					ContainSubstring(`"name":"`+nameOf(ctx, db, id)+`"`),
				))
			},
			everyType,
		)

		DescribeTable("Should make a new device only for a type that a person sets up",
			func(ctx SpecContext, d typedDevice) {
				id := create(ctx, d, &stand3)
				_, text := file(ctx, id.Type, stand3)
				if foundTypes.Contains(id.Type) {
					Expect(apply(ctx, text, stand4)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"the device must then be in the project with this name",
						)),
					))
					Expect(inProject(ctx, d, stand4)).To(BeEmpty())
					return
				}
				key := uuid.New().String()
				keyed := strings.Replace(text, "{", `{"key":"`+key+`",`, 1)
				Expect(apply(ctx, keyed, stand4)).To(Succeed())
				Expect(inProject(ctx, d, stand4)).To(ConsistOf(SatisfyAll(
					HaveField("Type", id.Type),
					HaveField("Key", Not(BeElementOf(id.Key, key))),
				)))
				_, copied := file(ctx, id.Type, stand4)
				Expect(copied).To(Equal(text))
			},
			everyType,
		)
	})

	Describe("Unique names", func() {
		var (
			tx   gorp.Tx
			name string
		)
		BeforeEach(func() {
			tx = DeferClose(db.OpenTx())
			name = "Fridge " + uuid.New().String()
		})
		// taken matches the refusal of name, which a device holds at the place where.
		taken := func(name, where string) OmegaMatcher {
			return SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(MatchRegexp(
					`name: an? .+ named %s already exists%s$`, name, where,
				)),
			)
		}

		DescribeTable("Should refuse a create with a taken name",
			func(ctx SpecContext, d typedDevice) {
				MustSucceed(d.create(ctx, tx, newDevice{name: name, project: &stand3}))
				Expect(d.create(ctx, tx, newDevice{name: name, project: &stand3})).
					Error().To(taken(name, ""))
				Expect(d.create(ctx, tx, newDevice{name: name})).
					Error().To(taken(name, " in a project"))
				MustSucceed(d.create(ctx, tx, newDevice{name: name, project: &stand4}))
				MustSucceed(d.create(ctx, tx, newDevice{name: name + " B"}))
				Expect(d.create(ctx, tx, newDevice{
					name: name + " B", project: &stand3,
				})).Error().To(taken(name+" B", " in Global"))
			},
			everyType,
		)

		DescribeTable("Should number a taken name for a writer that can rename",
			func(ctx SpecContext, d typedDevice) {
				MustSucceed(d.create(ctx, tx, newDevice{name: name, project: &stand3}))
				for _, n := range []struct {
					device newDevice
					stored string
				}{
					{newDevice{name: name, project: &stand3}, name + " (1)"},
					{newDevice{name: name}, name + " (2)"},
					{newDevice{name: name, project: &stand4}, name},
				} {
					n.device.renameIfTaken = true
					id := MustSucceed(d.create(ctx, tx, n.device))
					Expect(nameOf(ctx, tx, id)).To(Equal(n.stored))
				}
			},
			everyType,
		)

		DescribeTable("Should refuse a rename and a move onto a taken name",
			func(ctx SpecContext, d typedDevice) {
				MustSucceed(d.create(ctx, tx, newDevice{name: name, project: &stand3}))
				Expect(d.set(ctx, tx, "handle", "fridge_a")).To(Succeed())
				MustSucceed(d.create(ctx, tx, newDevice{name: name, project: &stand4}))
				Expect(d.set(ctx, tx, "handle", "fridge_a")).To(Succeed())
				Expect(d.set(ctx, tx, "project", stand3)).To(taken(name, ""))
				Expect(d.set(ctx, tx, "name", name+" B")).To(Succeed())
				Expect(d.set(ctx, tx, "project", stand3)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(MatchRegexp(
						`handle: an? .+ with the handle \S+ already exists$`,
					)),
				))
				Expect(d.set(ctx, tx, "handle", "fridge_b")).To(Succeed())
				Expect(d.set(ctx, tx, "project", stand3)).To(Succeed())
				Expect(d.set(ctx, tx, "name", name)).To(taken(name, ""))
			},
			everyType,
		)

		It("Should refuse the name of a device of another type", func(
			ctx SpecContext,
		) {
			held := modbustestutil.NewServer(rk)
			held.Name = name
			Expect(layer.Modbus.Servers.NewWriter(tx).Create(ctx, &held)).To(Succeed())
			s := defaults.Fill(opcua.Server{
				Rack:       rk,
				Name:       name,
				Connection: opcua.Connection{Endpoint: "opc.tcp://fridge:4840"},
			})
			Expect(
				layer.OPCUA.Servers.NewWriter(tx).Create(ctx, &s),
			).To(MatchError(ContainSubstring(
				"name: a Modbus server named %s already exists", name,
			)))
		})

		newChassis := func(ctx SpecContext, tx gorp.Tx, p *project.Key) chassis.Key {
			GinkgoHelper()
			c := chassis.Chassis{
				Rack:         rk,
				Name:         name + " chassis",
				Serial:       uuid.New().String(),
				ResourceName: uuid.New().String(),
				Model:        "PXIe-1071",
				Project:      p,
			}
			Expect(layer.NI.Chassis.NewWriter(tx).Create(ctx, &c)).To(Succeed())
			return c.Key
		}
		newModule := func(c *chassis.Key, p *project.Key) ni.Device {
			return ni.Device{
				Rack:         rk,
				Name:         name,
				Serial:       new(uuid.New().String()),
				ResourceName: uuid.New().String(),
				Model:        "NI 9205",
				Chassis:      c,
				Project:      p,
			}
		}

		It("Should move no part of a chassis when a module has a taken name", func(
			ctx SpecContext,
		) {
			held, first := newModule(nil, &stand3), newModule(nil, &stand4)
			second := newModule(nil, &stand4)
			second.Name = name + " B"
			c := newChassis(ctx, tx, nil)
			first.Chassis, second.Chassis = &c, &c
			w := layer.NI.Devices.NewWriter(tx)
			for _, d := range []*ni.Device{&held, &first, &second} {
				Expect(w.Create(ctx, d)).To(Succeed())
			}
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.NI.Chassis.NewWriter(tx).Apply(
					ctx, c, chassis.NewSetAction(chassis.SetPayload{
						Path: []string{"project"}, Value: stand3,
					}),
				)
			})).To(taken(name, ""))
			var stored chassis.Chassis
			Expect(layer.NI.Chassis.NewRetrieve().
				Where(chassis.MatchKeys(c)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Project).To(BeNil())
			var modules []ni.Device
			Expect(layer.NI.Devices.NewRetrieve().
				Where(ni.MatchKeys(first.Key, second.Key)).
				Entries(&modules).
				Exec(ctx, db)).To(Succeed())
			Expect(modules).To(HaveLen(2))
			Expect(modules).To(HaveEach(HaveField("Project", &stand4)))
		})

		It(
			"Should number a new module by the names of the project of its chassis",
			func(
				ctx SpecContext,
			) {
				held, other := newModule(nil, &stand3), newModule(nil, &stand4)
				other.Name = name + " B"
				w := layer.NI.Devices.NewWriter(tx)
				Expect(w.Create(ctx, &held)).To(Succeed())
				Expect(w.Create(ctx, &other)).To(Succeed())
				c := newChassis(ctx, tx, &stand3)
				first, second := newModule(&c, nil), newModule(&c, nil)
				second.Name = other.Name
				w = w.WithRenameIfTaken(true)
				Expect(w.Create(ctx, &first)).To(Succeed())
				Expect(w.Create(ctx, &second)).To(Succeed())
				Expect(first.Name).To(Equal(name + " (1)"))
				Expect(second.Name).To(Equal(other.Name))
			},
		)
	})

	DescribeTable("Should plan and delete a device with its project",
		func(ctx SpecContext, d typedDevice) {
			other := create(ctx, d, &stand4)
			id := create(ctx, d, &stand3)
			records := []resource.ID{project.ResourceID(stand3)}
			plan := MustSucceed(layer.Impact.Plan(
				ctx, db, records, impact.PlanOptions{},
			))
			Expect(plan.Entries).To(SatisfyAll(
				ContainElement(SatisfyAll(
					HaveField("Record", id),
					HaveField("Effect", impact.EffectCascade),
				)),
				Not(ContainElement(HaveField("Record", other))),
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Impact.Apply(
					ctx, tx, records, impact.ApplyOptions{Token: plan.Token},
				)
				return err
			})).To(Succeed())
			Expect(exists(ctx, id)).To(BeFalse())
			Expect(exists(ctx, other)).To(BeTrue())
		},
		everyType,
	)
})
