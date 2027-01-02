// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  connection,
  type labjack,
  type opcua,
  rack,
  type resource,
  type Synnax as Client,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newStoredChannel,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Channel as PChannel, Synnax } from "@synnaxlabs/pluto";
import { expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Task } from "@/app/task";
import { Tree as App } from "@/app/tree";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { createHTTPServer } from "@/feature/http/testutil";
import { createKafkaCluster } from "@/feature/kafka/testutil";
import { createController } from "@/feature/logix/testutil";
import { createBroker } from "@/feature/mqtt/testutil";
import { createTypedNIDevice } from "@/feature/ni/task/testutil";
import { createCamera, createRack as createCameraRack } from "@/feature/rtsp/testutil";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { createServer } from "@/feature/tcp/testutil";
import { createSocket } from "@/feature/udp/testutil";
import { createServer as createWebSocketServer } from "@/feature/websocket/testutil";
import { Channel } from "@/platform/channel";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { findTreeRow, openTreeRowContextMenu } from "@/platform/tree/testutil";
import {
  awaitGranted,
  awaitTextEditingElement,
  createConsoleWrapper,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
};

const Target = ({ onDrop }: { onDrop: (items: Haul.Item[]) => void }): ReactElement => {
  const props = Haul.useDrop({
    type: "target",
    canDrop: () => true,
    onDrop: ({ items }) => {
      onDrop(items);
      return items;
    },
  });
  return <div {...props}>Drop here</div>;
};

/**
 * Renders records on their own for a user, as the Devices toolbar shows them, beside a
 * target that accepts any drop. Resize sets the width of the toolbar in pixels.
 */
const renderRecordsFor = async (client: Client, ...records: Tree.Resource[]) => {
  const onDrop = vi.fn<(items: Haul.Item[]) => void>();
  const source: Tree.Source = {
    retrieve: async () => ({ resources: records, more: false }),
    more: async () => {},
    retrieveAll: async () => records,
    getCached: () => ({ resources: records, more: false }),
    onChange: () => () => {},
  };
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <Synnax.TestProvider client={client} status={CONNECTED}>
      <Haul.Provider>
        <Task.Context>
          <App.Context>
            <Channel.Readouts visible>
              <div data-testid="toolbar" style={{ width: 300, height: 600 }}>
                <Tree.Tree root={rack.TYPE_RESOURCE_ID} listRoot={() => [source]} />
              </div>
            </Channel.Readouts>
            <Target onDrop={onDrop} />
          </App.Context>
        </Task.Context>
        <Modals.Stack />
      </Haul.Provider>
    </Synnax.TestProvider>,
    { wrapper },
  );
  const resize = (width: number): void => {
    screen.getByTestId("toolbar").style.width = `${width}px`;
  };
  return { onDrop, resize };
};

const renderRecords = async (...records: Tree.Resource[]) =>
  await renderRecordsFor(client, ...records);

const open = async (name: string): Promise<void> => {
  fireEvent.click(await findTreeRow(name));
};

const lines = (): string[] =>
  screen.getAllByRole("treeitem").map(({ textContent }) => textContent);

/** The lines of a channel, one under each open device that uses it. */
const linesOf = ({ name }: channel.Channel): HTMLElement[] =>
  screen.getAllByRole("treeitem").filter((l) => within(l).queryByText(name) != null);

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

const createLabJack = async (on: rack.Rack): Promise<labjack.device.Device> =>
  await client.labjack.devices.create({
    rack: on.key,
    name: uniqueName("labjack"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
  });

const createOPCUAServer = async (on: rack.Rack): Promise<opcua.server.Server> =>
  await client.opcua.servers.create({
    rack: on.key,
    name: uniqueName("opcua"),
    connection: { endpoint: "opc.tcp://localhost:4840" },
  });

const toResource = ({ key, name }: labjack.device.Device): Tree.Resource =>
  Tree.toResource("labjack_device")({ key, name });

interface Entry {
  port: string;
  channel: channel.Channel;
  disabled?: boolean;
}

const configOf = (device: labjack.device.Device, entries: Entry[]) => ({
  device: device.key,
  channels: entries.map(({ port, channel: ch, disabled = false }, i) => ({
    type: "analog",
    key: `${i}`,
    channel: ch.key,
    port,
    disabled,
  })),
});

/** Creates a task that reads the ports of the device, and returns how to change it. */
const createReadTask = async (
  on: rack.Rack,
  device: labjack.device.Device,
  entries: Entry[],
): Promise<(entries: Entry[]) => Promise<void>> => {
  const { key, name } = await on.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    config: configOf(device, entries),
  });
  return async (next) => {
    await client.tasks.configure({
      key,
      name,
      type: "labjack_read",
      config: configOf(device, next),
    });
  };
};

type Create = () => Promise<{ key: string; name: string }>;

const WITH_CHANNELS: [resource.Type, Create][] = [
  ["can_bus", async () => await createBus(client, (await createBusRack(client)).key)],
  [
    "ethercat_slave",
    async () =>
      await createSlave(client, await createMaster(client, (await createRack()).key)),
  ],
  ["http_server", async () => await createHTTPServer(client)],
  ["kafka_cluster", async () => await createKafkaCluster(client)],
  ["labjack_device", async () => await createLabJack(await createRack())],
  ["logix_controller", async () => await createController(client)],
  [
    "modbus_server",
    async () =>
      await client.modbus.servers.create({
        rack: (await createRack()).key,
        name: uniqueName("modbus"),
        connection: { transport: "tcp", address: { host: "localhost", port: 502 } },
      }),
  ],
  ["mqtt_broker", async () => await createBroker(client)],
  [
    "ni_device",
    async () =>
      await client.ni.devices.create({
        rack: (await createRack()).key,
        name: uniqueName("ni"),
        resourceName: uniqueName("resource"),
        model: "PXIe-4300",
      }),
  ],
  ["opcua_server", async () => await createOPCUAServer(await createRack())],
  [
    "serial_port",
    async () => await createPort(client, (await createPortRack(client)).key),
  ],
  ["tcp_server", async () => await createServer(client, (await createRack()).key)],
  ["udp_socket", async () => await createSocket(client)],
  [
    "websocket_server",
    async () => await createWebSocketServer(client, (await createRack()).key),
  ],
];

describe("channels of a device", () => {
  it.each(WITH_CHANNELS)("should show a closed caret on a %s", async (type, create) => {
    const record = await create();
    await renderRecords(Tree.toResource(type)(record));
    const line = await findTreeRow(record.name);
    expect(line).toHaveAttribute("aria-expanded", "false");
  });

  it("should not open a camera, whose channels hold video", async () => {
    const camera = await createCamera(client, (await createCameraRack(client)).key);
    await renderRecords(Tree.toResource("rtsp_camera")(camera));
    expect(await findTreeRow(camera.name)).not.toHaveAttribute("aria-expanded");
  });

  it("should show each channel in port order, with its port and newest value", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [tenth, second] = [
      await newStoredChannel(client),
      await newStoredChannel(client),
    ];
    const time = TimeStamp.now().sub(TimeSpan.minutes(5));
    await client.write(time, second.key, 42.25, { time });
    await createReadTask(on, device, [
      { port: "AIN10", channel: tenth },
      { port: "AIN2", channel: second },
    ]);
    await renderRecords(toResource(device));
    await open(device.name);
    await findTreeRow(second.name);
    await waitFor(() =>
      expect(lines().slice(1)).toEqual([
        `AIN2${second.name}42.3`,
        `AIN10${tenth.name}`,
      ]),
    );
  });

  it("should mark a calculated channel right of its name", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const calculated = await createTestCalculatedChannel(client);
    const plain = await newStoredChannel(client);
    await createReadTask(on, device, [
      { port: "AIN0", channel: calculated },
      { port: "AIN1", channel: plain },
    ]);
    await renderRecords(toResource(device));
    await open(device.name);
    const line = await findTreeRow(calculated.name);
    const icon = await within(line).findByLabelText("Calculated");
    const name = within(line).getByText(calculated.name);
    expect(
      name.compareDocumentPosition(icon) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    const other = await findTreeRow(plain.name);
    expect(within(other).queryByLabelText("Calculated")).toBeNull();
  });

  it("should make only the name of a channel stand out, and dim an old value", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [fresh, old] = [
      await newStoredChannel(client),
      await newStoredChannel(client),
    ];
    const before = TimeStamp.now().sub(TimeSpan.minutes(5));
    await client.write(before, old.key, 17.25, { time: before });
    await createReadTask(on, device, [
      { port: "AIN0", channel: fresh },
      { port: "AIN1", channel: old },
    ]);
    await renderRecords(toResource(device));
    await open(device.name);
    const colorOf = (text: string): string =>
      getComputedStyle(screen.getByText(text)).color;
    await screen.findByText("17.3");
    // Each try writes a new sample, so a slow machine never leaves it old.
    await expect
      .poll(async () => {
        const time = TimeStamp.now();
        await client.write(time, fresh.key, 42.25, { time });
        return screen.queryByText("42.3") != null && colorOf("42.3");
      })
      .toBe(colorOf("AIN0"));
    expect(colorOf(fresh.name)).not.toBe(colorOf("AIN0"));
    expect(colorOf("17.3")).not.toBe(colorOf("AIN0"));
  });

  it("should show a channel under each device that uses it", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const ch = await newStoredChannel(client);
    await createReadTask(on, left, [{ port: "AIN0", channel: ch }]);
    await createReadTask(on, right, [{ port: "AIN7", channel: ch }]);
    await renderRecords(toResource(left), toResource(right));
    await open(left.name);
    await open(right.name);
    await waitFor(() => expect(linesOf(ch)).toHaveLength(2));
    const texts = linesOf(ch).map(({ textContent }) => textContent);
    expect(texts.toSorted()).toEqual([`AIN0${ch.name}`, `AIN7${ch.name}`]);
  });

  it("should edit the name on the line that the menu opened from", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const ch = await newStoredChannel(client);
    await createReadTask(on, left, [{ port: "AIN0", channel: ch }]);
    await createReadTask(on, right, [{ port: "AIN7", channel: ch }]);
    await renderRecords(toResource(left), toResource(right));
    await open(left.name);
    await open(right.name);
    await waitFor(() => expect(linesOf(ch)).toHaveLength(2));
    const [, second] = linesOf(ch);
    fireEvent.contextMenu(within(second).getByText(ch.name));
    fireEvent.click(await screen.findByText("Rename"));
    const editing = await awaitTextEditingElement();
    expect(second).toContainElement(editing);
  });

  it("should end the menu of a line whose channel leaves the device", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const ch = await newStoredChannel(client);
    const changes = {
      AIN0: await createReadTask(on, left, [{ port: "AIN0", channel: ch }]),
      AIN7: await createReadTask(on, right, [{ port: "AIN7", channel: ch }]),
    };
    await renderRecords(toResource(left), toResource(right));
    await open(left.name);
    await open(right.name);
    await waitFor(() => expect(linesOf(ch)).toHaveLength(2));
    const [, second] = linesOf(ch);
    fireEvent.contextMenu(within(second).getByText(ch.name));
    expect(await screen.findByText("Rename")).toBeVisible();
    const port = second.textContent.startsWith("AIN0") ? "AIN0" : "AIN7";
    await changes[port]([]);
    await waitFor(() => expect(linesOf(ch)).toHaveLength(1));
    await waitFor(() => expect(screen.queryByText("Rename")).toBeNull());
  });

  it("should drag a channel out of its device, and not into another kind", async () => {
    const on = await createRack();
    const [device, other] = [await createLabJack(on), await createOPCUAServer(on)];
    const ch = await newStoredChannel(client);
    await createReadTask(on, device, [{ port: "AIN0", channel: ch }]);
    const { onDrop } = await renderRecords(
      toResource(device),
      Tree.toResource("opcua_server")(other),
    );
    await open(device.name);
    const dragged = await findTreeRow(ch.name);
    fireEvent.dragStart(dragged, { dataTransfer: new DataTransfer() });
    const row = await findTreeRow(other.name);
    fireEvent.dragOver(row, { dataTransfer: new DataTransfer() });
    expect(row).not.toHaveAttribute("data-drag-over");
    fireEvent.drop(screen.getByText("Drop here"), { dataTransfer: new DataTransfer() });
    expect(onDrop).toHaveBeenCalledWith(
      expect.arrayContaining([PChannel.createHaulItem(ch.key)]),
    );
  });

  it("should offer Change source in the menu of a channel", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await newStoredChannel(client);
    await createReadTask(on, device, [{ port: "AIN0", channel: ch }]);
    await renderRecords(toResource(device));
    await open(device.name);
    await openTreeRowContextMenu(ch.name);
    fireEvent.click(await screen.findByText("Change source"));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(`Change source of ${ch.name}`)).toBeVisible();
  });

  it("should change the sources of the selected channels dropped on a device", async () => {
    const on = await createRack();
    const [device, other] = [await createLabJack(on), await createLabJack(on)];
    const [a, b] = [await newStoredChannel(client), await newStoredChannel(client)];
    await createReadTask(on, device, [
      { port: "AIN0", channel: a },
      { port: "AIN1", channel: b },
    ]);
    await renderRecords(toResource(device), toResource(other));
    await open(device.name);
    fireEvent.click(await findTreeRow(a.name));
    fireEvent.click(await findTreeRow(b.name), { ctrlKey: true });
    const dragged = await findTreeRow(a.name);
    fireEvent.dragStart(dragged, { dataTransfer: new DataTransfer() });
    const row = await findTreeRow(other.name);
    fireEvent.dragOver(row, { dataTransfer: new DataTransfer() });
    expect(row).toHaveAttribute("data-drag-over");
    fireEvent.drop(row, { dataTransfer: new DataTransfer() });
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Change sources of 2 channels")).toBeVisible();
    expect(await within(dialog).findByText(other.name)).toBeVisible();
  });

  it("should change only the source on the device that the drag left", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const other = await createLabJack(on);
    const ch = await newStoredChannel(client);
    await createReadTask(on, left, [{ port: "AIN0", channel: ch }]);
    await createReadTask(on, right, [{ port: "AIN7", channel: ch }]);
    await renderRecords(toResource(left), toResource(right), toResource(other));
    await open(left.name);
    fireEvent.dragStart(await findTreeRow(ch.name), {
      dataTransfer: new DataTransfer(),
    });
    const row = await findTreeRow(other.name);
    fireEvent.dragOver(row, { dataTransfer: new DataTransfer() });
    fireEvent.drop(row, { dataTransfer: new DataTransfer() });
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(`Change source of ${ch.name}`)).toBeVisible();
    const port = within(dialog).getByLabelText(`Port of ${ch.name}`);
    await waitFor(() => expect(port).toHaveTextContent("AIN0"));
  });

  it("should show the addresses of a channel that has several as a count", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await newStoredChannel(client);
    await createReadTask(on, device, [{ port: "AIN12", channel: ch }]);
    await createReadTask(on, device, [{ port: "AIN3", channel: ch }]);
    await renderRecords(toResource(device));
    await open(device.name);
    const count = await screen.findByText("2 addresses");
    fireEvent.pointerOver(count, { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe("AIN3, AIN12");
    expect(linesOf(ch)).toHaveLength(1);
  });

  it("should line up the names beside ports of different widths", async () => {
    const on = await createRack();
    const device = await client.ni.devices.create({
      rack: on.key,
      name: uniqueName("ni"),
      resourceName: uniqueName("resource"),
      model: "PXIe-6509",
    });
    const channels = [
      await newStoredChannel(client),
      await newStoredChannel(client),
      await newStoredChannel(client),
    ];
    const lineOf = [0, 1, 31];
    const analog = await newStoredChannel(client);
    await on.createTask({
      name: uniqueName("read"),
      type: "ni_analog_read",
      config: {
        channels: [
          {
            key: "0",
            type: "ai_voltage",
            device: device.key,
            channel: analog.key,
            port: 0,
          },
        ],
      },
    });
    await on.createTask({
      name: uniqueName("read"),
      type: "ni_digital_read",
      config: {
        channels: channels.map((ch, i) => ({
          key: `${i}`,
          device: device.key,
          channel: ch.key,
          port: 0,
          line: lineOf[i],
        })),
      },
    });
    await renderRecords(Tree.toResource("ni_device")(device));
    await open(device.name);
    await screen.findByText("port0/line31");
    await screen.findByText("ai0");
    const [first, ...others] = [analog, ...channels].map(
      ({ name }) => screen.getByText(name).getBoundingClientRect().left,
    );
    others.forEach((left) => expect(left).toBeCloseTo(first, 1));
  });

  it("should give the room of a value to a name once the Core has none for it", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const live = await newStoredChannel(client);
    const command = await newStoredChannel(client);
    await createReadTask(on, device, [
      { port: "AIN0", channel: live },
      { port: "AIN1", channel: command },
    ]);
    const time = TimeStamp.now().sub(TimeSpan.minutes(5));
    await client.write(time, live.key, 42.25, { time });
    const readLatest = client.readLatest.bind(client);
    const answer = Promise.withResolvers<void>();
    const read = vi.spyOn(client, "readLatest");
    onTestFinished(() => read.mockRestore());
    read.mockImplementationOnce(async (keys, n) => {
      await answer.promise;
      return await readLatest(keys, n);
    });
    await renderRecords(toResource(device));
    await open(device.name);
    await waitFor(() => expect(read).toHaveBeenCalled());
    const width = ({ name }: channel.Channel): number =>
      screen.getByText(name).getBoundingClientRect().width;
    const before = width(live);
    expect(width(command)).toBeCloseTo(before, 1);
    answer.resolve();
    await screen.findByText("42.3");
    expect(width(live)).toBeCloseTo(before, 1);
    expect(width(command)).toBeGreaterThan(before);
  });

  it("should give no tooltip to a port that the line shows in full", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [plain, off] = [
      await newStoredChannel(client),
      await newStoredChannel(client),
    ];
    await createReadTask(on, device, [
      { port: "AIN4", channel: plain },
      { port: "AIN5", channel: off, disabled: true },
    ]);
    await renderRecords(toResource(device));
    await open(device.name);
    fireEvent.pointerOver(await screen.findByText("AIN4"), { pointerType: "mouse" });
    // The disabled port opens its tooltip later, so a plain one would show by then.
    fireEvent.pointerOver(screen.getByText("AIN5"), { pointerType: "mouse" });
    const tooltips = await screen.findAllByRole("tooltip");
    expect(tooltips.map(({ textContent }) => textContent)).toEqual([
      "AIN5, disabled in its task",
    ]);
  });

  it("should say that a port is disabled in its task", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await newStoredChannel(client);
    await createReadTask(on, device, [{ port: "AIN4", channel: ch, disabled: true }]);
    await renderRecords(toResource(device));
    await open(device.name);
    fireEvent.pointerOver(await screen.findByText("AIN4"), { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe(
      "AIN4, disabled in its task",
    );
  });

  it("should follow a channel to its new port and drop one that leaves", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [moved, gone] = [
      await newStoredChannel(client),
      await newStoredChannel(client),
    ];
    const change = await createReadTask(on, device, [
      { port: "AIN0", channel: moved },
      { port: "AIN1", channel: gone },
    ]);
    await renderRecords(toResource(device));
    await open(device.name);
    await findTreeRow(gone.name);
    await change([{ port: "AIN9", channel: moved }]);
    await waitFor(() => expect(lines().slice(1)).toEqual([`AIN9${moved.name}`]));
  });

  it("should keep the name of a channel beside a long address", async () => {
    const on = await createRack();
    const server = await createOPCUAServer(on);
    const ch = await newStoredChannel(client);
    await on.createTask({
      name: uniqueName("read"),
      type: "opc_read",
      config: {
        device: server.key,
        channels: [
          {
            key: "a",
            channel: ch.key,
            nodeId: "ns=4;s=Skid.Application.GVL.CoolingLoop1.ReturnTemperature",
            dataType: "float32",
          },
        ],
      },
    });
    await renderRecords(Tree.toResource("opcua_server")(server));
    await open(server.name);
    const name = await screen.findByText(ch.name);
    const text = document.createRange();
    text.selectNodeContents(name);
    const { width } = text.getBoundingClientRect();
    expect(width).toBeGreaterThan(0);
    expect(name.getBoundingClientRect().width).toBeGreaterThanOrEqual(width - 1);
  });

  it("should give up a long address, then the value, before the name", async () => {
    const on = await createRack();
    const server = await createOPCUAServer(on);
    const ch = await newStoredChannel(client);
    const time = TimeStamp.now().sub(TimeSpan.minutes(5));
    await client.write(time, ch.key, 42.25, { time });
    const nodeId = "ns=4;s=Skid.Application.GVL.CoolingLoop1.ReturnTemperature";
    await on.createTask({
      name: uniqueName("read"),
      type: "opc_read",
      config: {
        device: server.key,
        channels: [{ key: "a", channel: ch.key, nodeId, dataType: "float32" }],
      },
    });
    const { resize } = await renderRecords(Tree.toResource("opcua_server")(server));
    await open(server.name);
    const value = await screen.findByText("42.3");
    const top = (el: HTMLElement) => el.getBoundingClientRect().top;
    const name = screen.getByText(ch.name);
    const address = screen.getByText(nodeId);
    const showsAddress = () => Math.abs(top(address) - top(name)) < 5;
    resize(400);
    await waitFor(() => expect(showsAddress()).toBe(true));
    expect(value).toBeVisible();
    resize(250);
    await waitFor(() => expect(showsAddress()).toBe(false));
    expect(value).toBeVisible();
    resize(200);
    await waitFor(() => expect(value).not.toBeVisible());
    expect(name).toBeVisible();
  });

  it("should read no values while its device is closed", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await newStoredChannel(client);
    await createReadTask(on, device, [{ port: "AIN0", channel: ch }]);
    const read = vi.spyOn(client, "readLatest");
    onTestFinished(() => read.mockRestore());
    await renderRecords(toResource(device));
    await open(device.name);
    await waitFor(() => expect(read).toHaveBeenCalledWith([ch.key], 1));
    await open(device.name);
    await waitFor(() => expect(linesOf(ch)).toHaveLength(0));
    read.mockClear();
    await expectAlways(
      () => expect(read).not.toHaveBeenCalled(),
      TimeSpan.milliseconds(1500),
    );
  });

  describe("ports", () => {
    const COUNT = /^\d+ of \d+ ports used$/;

    const findCount = async (used: number, total: number): Promise<HTMLElement> =>
      await screen.findByRole("button", { name: `${used} of ${total} ports used` });

    it("should count the ports that every task on an open device uses", async () => {
      const on = await createRack();
      const device = await createLabJack(on);
      const [first, second] = [
        await newStoredChannel(client),
        await newStoredChannel(client),
      ];
      await createReadTask(on, device, [{ port: "AIN0", channel: first }]);
      await createReadTask(on, device, [
        { port: "AIN2", channel: second, disabled: true },
      ]);
      await renderRecords(toResource(device));
      await findTreeRow(device.name);
      expect(screen.queryByRole("button", { name: COUNT })).toBeNull();
      await open(device.name);
      expect(await findCount(2, 39)).toHaveTextContent("2/39");
      await open(device.name);
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: COUNT })).toBeNull(),
      );
    });

    it("should follow a change to a task", async () => {
      const on = await createRack();
      const device = await createLabJack(on);
      const ch = await newStoredChannel(client);
      const configure = await createReadTask(on, device, [
        { port: "AIN0", channel: ch },
      ]);
      await renderRecords(toResource(device));
      await open(device.name);
      await findCount(1, 39);
      await configure([
        { port: "AIN0", channel: ch },
        { port: "AIN1", channel: await newStoredChannel(client) },
      ]);
      await findCount(2, 39);
    });

    it("should list the free ports without closing the device", async () => {
      const on = await createRack();
      const device = await createLabJack(on);
      const ch = await newStoredChannel(client);
      await createReadTask(on, device, [{ port: "AIN3", channel: ch }]);
      await renderRecords(toResource(device));
      await open(device.name);
      await findTreeRow(ch.name);
      fireEvent.click(await findCount(1, 39));
      const dialog = await screen.findByRole("dialog", { name: "Free ports" });
      expect(within(dialog).getByText("Free ports")).toBeVisible();
      expect(within(dialog).getByRole("button", { name: "Use AIN4" })).toBeVisible();
      expect(within(dialog).queryByRole("button", { name: "Use AIN3" })).toBeNull();
      expect(within(dialog).getByRole("button", { name: "Use FIO7" })).toBeVisible();
      expect(linesOf(ch)).toHaveLength(1);
    });

    it("should keep the name of the device whole beside its count", async () => {
      const on = await createRack();
      const serial = Math.floor(Math.random() * 0xfffffffe) + 1;
      const device = await client.labjack.devices.create({
        rack: on.key,
        name: `LJ ${serial.toString(36)}`,
        serial,
        connection: "LJM_ctUSB",
        model: "t7",
      });
      await renderRecords(toResource(device));
      await open(device.name);
      await findCount(0, 39);
      const name = screen.getByText(device.name);
      const text = document.createRange();
      text.selectNodeContents(name);
      const { width } = text.getBoundingClientRect();
      expect(width).toBeGreaterThan(0);
      expect(name.getBoundingClientRect().width).toBeGreaterThanOrEqual(width - 1);
    });

    it("should keep the location in place when the device opens", async () => {
      const on = await createRack();
      const serial = Math.floor(Math.random() * 0xfffffffe) + 1;
      const device = await client.labjack.devices.create({
        rack: on.key,
        name: `LJ ${serial.toString(36)}`,
        serial,
        connection: "LJM_ctUSB",
        model: "t7",
      });
      await renderRecords(toResource(device));
      const line = await findTreeRow(device.name);
      const rectOf = (): DOMRect =>
        within(line).getByText("LJM_ctUSB").getBoundingClientRect();
      await within(line).findByText("LJM_ctUSB");
      const { right } = rectOf();
      await open(device.name);
      const count = await findCount(0, 39);
      // A loading icon takes room at the end of the line until the channels load.
      await waitFor(() => expect(rectOf().right).toBeCloseTo(right, 1));
      expect(count.getBoundingClientRect().right).toBeLessThanOrEqual(rectOf().left);
    });

    it("should show the alias of an NI device as its location", async () => {
      const on = await createRack();
      const device = await createTypedNIDevice(client, on.key, { alias: "Dev7" });
      await renderRecords(Tree.toResource("ni_device")(device));
      const line = await findTreeRow(device.name);
      expect(await within(line).findByText("Dev7")).toBeVisible();
    });

    it("should count the ports of an NI device", async () => {
      const on = await createRack();
      const device = await createTypedNIDevice(client, on.key);
      const ch = await newStoredChannel(client);
      await on.createTask({
        name: uniqueName("read"),
        type: "ni_analog_read",
        config: {
          channels: [
            {
              type: "ai_voltage",
              key: "a",
              device: device.key,
              channel: ch.key,
              port: 1,
              terminalConfig: "Diff",
            },
          ],
        },
      });
      await renderRecords(Tree.toResource("ni_device")(device));
      await open(device.name);
      fireEvent.click(await findCount(2, 38));
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByRole("button", { name: "Use ai0" })).toBeVisible();
      expect(within(dialog).queryByRole("button", { name: "Use ai1" })).toBeNull();
      expect(within(dialog).queryByRole("button", { name: "Use ai9" })).toBeNull();
      fireEvent.click(within(dialog).getByRole("button", { name: "Use port1/line7" }));
      expect(
        await screen.findByText(`Use port1/line7 on ${device.name}`),
      ).toBeVisible();
    });

    it("should list the free ports as text for a user who cannot change a task", async () => {
      const on = await createRack();
      const device = await createLabJack(on);
      await renderRecordsFor(await roles.get("Viewer"), toResource(device));
      await open(device.name);
      fireEvent.click(await findCount(0, 39));
      const dialog = await screen.findByRole("dialog", { name: "Free ports" });
      expect(within(dialog).getByText("AIN")).toBeVisible();
      expect(within(dialog).queryByRole("button")).toBeNull();
    });

    describe("for a user who cannot see the tasks", () => {
      const renderLimited = async (device: labjack.device.Device): Promise<void> => {
        const limited = await createTestClientWithPolicy(client, {
          name: uniqueName("policy"),
          objects: [
            { type: "channel", key: "" },
            { type: "labjack_device", key: "" },
          ],
          actions: ["retrieve"],
        });
        await awaitGranted(limited, { type: "channel", key: "" }, "retrieve");
        await renderRecordsFor(limited, toResource(device));
        await open(device.name);
      };

      const expectNoCount = async (): Promise<void> =>
        await expectAlways(
          () => expect(screen.queryByRole("button", { name: COUNT })).toBeNull(),
          TimeSpan.milliseconds(1000),
        );

      it("should show no count beside the channels of a task", async () => {
        const on = await createRack();
        const device = await createLabJack(on);
        const ch = await newStoredChannel(client);
        await createReadTask(on, device, [{ port: "AIN0", channel: ch }]);
        await renderLimited(device);
        await waitFor(() => expect(linesOf(ch)).toHaveLength(1));
        await expectNoCount();
      });

      it("should show no count for a task with no channel yet", async () => {
        const on = await createRack();
        const device = await createLabJack(on);
        await on.createTask({
          name: uniqueName("read"),
          type: "labjack_read",
          config: {
            device: device.key,
            channels: [{ type: "analog", key: "0", port: "AIN0" }],
          },
        });
        await renderLimited(device);
        await expectNoCount();
      });
    });
  });
});
