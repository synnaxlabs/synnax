// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { scheduler, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { createOPCServer, createScannedDevice } from "@/feature/opcua/testutil";
import {
  answerCommand,
  answerNextCommand,
  awaitCommand,
} from "@/platform/task/testutil";
import {
  CaptureStatuses,
  createConsoleWrapper,
  getIconButton,
  getIconButtons,
  HaulProvider,
} from "@/testutil";

describe("Browser", () => {
  it("should surface a scan task retrieval failure as an error status", async () => {
    const client = createTestClient();
    const dev = await createOPCServer(client);
    const { wrapper } = await createConsoleWrapper({ client });
    let statuses: Status.NotificationSpec[] = [];
    const { container } = render(
      <>
        <OPCUA.Device.Browser
          target={await OPCUA.Device.retrieveTarget(client, dev.key)}
        />
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </>,
      { wrapper },
    );
    await screen.findByText("Browser");
    const missing = new RegExp(
      `Found no task where rack = ${dev.rack} and type = "opc_scan"`,
    );
    await screen.findByText(missing);
    expect(statuses).toHaveLength(0);
    const refresh = getIconButton(container, "refresh");
    expect(refresh.disabled).toBe(false);
    fireEvent.click(refresh);
    await screen.findByText(missing);
    expect(statuses).toHaveLength(0);
  });
});

const MOTOR: OPCUA.Device.ScannedNode = {
  key: "ns=1;s=TestMotor",
  nodeId: "ns=1;s=TestMotor",
  name: "TestMotor",
  nodeClass: "Variable",
  dataType: "",
  isArray: false,
  field: "",
};

const member = (field: string, name: string, dataType: string) => ({
  ...MOTOR,
  key: `${MOTOR.nodeId}/${field}`,
  name,
  dataType,
  field,
});

describe("Browser structures", () => {
  it("should browse members by field and name them after their structure", async () => {
    const client = createTestClient();
    const { scan, device: dev } = await createScannedDevice(client);
    const browse = async (channels: OPCUA.Device.ScannedNode[]) =>
      await answerNextCommand(client, scan, {
        type: OPCUA.Device.BROWSE_COMMAND_TYPE,
        data: { channels },
      });
    const { wrapper } = await createConsoleWrapper({ client });
    const root = await browse([MOTOR]);
    render(
      <OPCUA.Device.Browser
        target={await OPCUA.Device.retrieveTarget(client, dev.key)}
      />,
      { wrapper },
    );
    // The command stream decodes the args, so node_id reads as nodeId here.
    const rootArgs = (await root.answered).args;
    expect(rootArgs).toEqual({ device: dev.key, nodeId: "", field: "" });
    const members = await browse([
      member("Speed", "Speed", "float64"),
      member("Position", "Position", ""),
    ]);
    fireEvent.click(await screen.findByText("TestMotor"));
    expect((await members.answered).args).toMatchObject({
      nodeId: MOTOR.nodeId,
      field: "",
    });
    await screen.findByText("TestMotor.Speed");
    const nested = await browse([member("Position.X", "X", "float32")]);
    fireEvent.click(await screen.findByText("TestMotor.Position"));
    expect((await nested.answered).args).toMatchObject({
      nodeId: MOTOR.nodeId,
      field: "Position",
    });
    await screen.findByText("TestMotor.Position.X");
  });

  it("should show a node once when the root lists it twice", async () => {
    const client = createTestClient();
    const { scan, device: dev } = await createScannedDevice(client);
    const { wrapper } = await createConsoleWrapper({ client });
    // A server lists a node once for each hierarchical reference to it.
    const root = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [MOTOR, MOTOR] },
    });
    render(
      <OPCUA.Device.Browser
        target={await OPCUA.Device.retrieveTarget(client, dev.key)}
      />,
      { wrapper },
    );
    await root.answered;
    expect(await screen.findAllByText("TestMotor")).toHaveLength(1);
  });
});

const variable = (name: string): OPCUA.Device.ScannedNode => ({
  key: `ns=2;s=${name}`,
  nodeId: `ns=2;s=${name}`,
  name,
  nodeClass: "Variable",
  dataType: "float64",
  isArray: false,
  field: "",
});

const TANK = variable("TankPressure");

const PUMP = variable("PumpSpeed");

const SOURCE_TIME = "2026-11-27T12:00:00Z";

const DETAILS = {
  node: TANK,
  nodeClass: "Variable",
  browseName: "TankPressure",
  typeName: "Double",
  valueRank: -1,
  readable: true,
  writable: false,
  historyReadable: true,
  status: "Good",
  value: "2.5",
};

const renderBrowser = async () => {
  const client = createTestClient();
  const { scan, device: dev } = await createScannedDevice(client);
  const root = await answerNextCommand(client, scan, {
    type: OPCUA.Device.BROWSE_COMMAND_TYPE,
    data: { channels: [TANK, PUMP] },
  });
  const { wrapper } = await createConsoleWrapper({ client });
  const { container } = render(
    <HaulProvider>
      <OPCUA.Device.Browser
        target={await OPCUA.Device.retrieveTarget(client, dev.key)}
      />
    </HaulProvider>,
    { wrapper },
  );
  await root.answered;
  await screen.findByText("TankPressure");
  return { client, scan, container, dev };
};

describe("Browser search", () => {
  it("should show only the loaded nodes whose name or node ID matches", async () => {
    await renderBrowser();
    fireEvent.change(screen.getByPlaceholderText("Filter, or enter a node ID"), {
      target: { value: "pump" },
    });
    await screen.findByText("PumpSpeed");
    expect(screen.queryByText("TankPressure")).toBeNull();
  });

  it("should load the children of a match that the filter shows in a closed folder", async () => {
    const { client, scan } = await renderBrowser();
    const valve = variable("Valve");
    const opened = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [valve] },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await opened.answered;
    await screen.findByText("Valve");
    fireEvent.click(screen.getByRole("treeitem", { name: /TankPressure/ }));
    await waitFor(() => expect(screen.queryByText("Valve")).toBeNull());
    fireEvent.change(screen.getByPlaceholderText("Filter, or enter a node ID"), {
      target: { value: "valve" },
    });
    const children = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [variable("Position")] },
    });
    fireEvent.click(await screen.findByText("Valve"));
    expect((await children.answered).args).toMatchObject({ nodeId: valve.nodeId });
    await screen.findByText("Position");
  });

  it("should explain why no loaded node matches", async () => {
    await renderBrowser();
    fireEvent.change(screen.getByPlaceholderText("Filter, or enter a node ID"), {
      target: { value: "valve" },
    });
    await screen.findByText(/No loaded node matches/);
    expect(screen.queryByText("TankPressure")).toBeNull();
  });

  it("should read the node of a node ID that the user enters", async () => {
    const { client, scan, dev } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: DETAILS,
    });
    const input = screen.getByPlaceholderText("Filter, or enter a node ID");
    fireEvent.change(input, { target: { value: "ns=2;s=TankPressure" } });
    fireEvent.keyDown(input, { key: "Enter" });
    const { args } = await read.answered;
    expect(args).toEqual({ device: dev.key, nodeId: "ns=2;s=TankPressure", field: "" });
    await screen.findByText("Read, History");
  });

  it("should keep the spaces at the end of an entered node ID", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: DETAILS,
    });
    const input = screen.getByPlaceholderText("Filter, or enter a node ID");
    fireEvent.change(input, { target: { value: " ns=2;s=Tank " } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect((await read.answered).args).toMatchObject({ nodeId: "ns=2;s=Tank " });
  });

  it("should show the node that the user selects after entering a node ID", async () => {
    const { client, scan } = await renderBrowser();
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    const answerRead = async (): Promise<task.Command> => {
      const cmd = await awaitCommand(
        streamer,
        scan.key,
        OPCUA.Device.READ_NODE_COMMAND_TYPE,
      );
      await answerCommand(client, scan, cmd, { data: DETAILS });
      return cmd;
    };
    try {
      const input = screen.getByPlaceholderText("Filter, or enter a node ID");
      fireEvent.click(screen.getByText("TankPressure"));
      await answerRead();
      fireEvent.change(input, { target: { value: "ns=2;s=Other" } });
      fireEvent.keyDown(input, { key: "Enter" });
      expect((await answerRead()).args).toMatchObject({ nodeId: "ns=2;s=Other" });
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.click(screen.getByText("PumpSpeed"));
      await answerRead();
      fireEvent.click(screen.getByText("TankPressure"));
      expect((await answerRead()).args).toMatchObject({ nodeId: TANK.nodeId });
    } finally {
      streamer.close();
    }
  });
});

const layer = (): Element | null => document.querySelector(".lyra-haul__layer");

describe("Browser drag preview", () => {
  it("should picture a dragged node with its data type and node ID", async () => {
    await renderBrowser();
    fireEvent.dragStart(screen.getByRole("treeitem", { name: /TankPressure/ }), {
      dataTransfer: new DataTransfer(),
    });
    expect(layer()?.querySelector(".lyra-icon--variable")).toBeInstanceOf(Element);
    expect(layer()?.textContent).toBe("TankPressurefloat64·ns=2;s=TankPressure");
  });

  it("should count every selected node that the drag carries", async () => {
    await renderBrowser();
    fireEvent.click(screen.getByText("TankPressure"));
    fireEvent.click(screen.getByText("PumpSpeed"), { ctrlKey: true });
    fireEvent.dragStart(screen.getByRole("treeitem", { name: /PumpSpeed/ }), {
      dataTransfer: new DataTransfer(),
    });
    expect(layer()?.querySelector(".lyra-haul-preview__count")?.textContent).toBe("2");
  });

  it("should picture the node dragged from its details", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: DETAILS,
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await read.answered;
    await screen.findByText("Double");
    const title = document.querySelector('[aria-expanded][draggable="true"]');
    if (title == null) throw new Error("expected a draggable details title");
    fireEvent.dragStart(title, { dataTransfer: new DataTransfer() });
    expect(layer()?.textContent).toBe("TankPressurefloat64·ns=2;s=TankPressure");
  });
});

describe("Browser details", () => {
  it("should show the attributes and value of a selected node", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: {
        ...DETAILS,
        node: { ...TANK, field: "Level" },
        sourceTimestamp: SOURCE_TIME,
      },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    expect((await read.answered).args).toMatchObject({ nodeId: TANK.nodeId });
    await screen.findByText("Double");
    expect(treatment(screen.getByText("2.5"))).toBe("numeric");
    const time = new TimeStamp(SOURCE_TIME).toString("dateTime", "local");
    expect(treatment(screen.getByText(time))).toBe("numeric");
    expect(treatment(screen.getByText(TANK.nodeId))).toBe("prose");
    expect(treatment(screen.getByText("Level"))).toBe("prose");
    expect(screen.getByText("Good")).toBeTruthy();
  });

  it("should list the fields of a structure value by path", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, value: '{"Speed":2.5,"Position":{"X":-1.5,"Y":4}}' },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await read.answered;
    await screen.findByText("Position.X");
    expect(screen.getByText("-1.5")).toBeTruthy();
    expect(screen.getByText("Speed")).toBeTruthy();
    expect(screen.queryByText(/\{/)).toBeNull();
  });

  it("should show only the start of a long array value", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, value: "[0, 1, 2, 3, 4, 5, 6, 7, 8, 9]" },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await read.answered;
    await screen.findByText("Showing 8 of 10 values");
    expect(screen.getByText("[0, 1, 2, 3, 4, 5, 6, 7, …]")).toBeTruthy();
  });

  it("should hide the value when the server sent none", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, value: "null", status: "BadSensorFailure" },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await read.answered;
    await screen.findByText("BadSensorFailure");
    expect(screen.queryByText("null")).toBeNull();
  });

  it("should read the node again when Read again is clicked", async () => {
    const { client, scan, container } = await renderBrowser();
    const first = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: DETAILS,
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await first.answered;
    await screen.findByText("2.5");
    const second = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, value: "3.5" },
    });
    const [, readAgain] = getIconButtons(container, "refresh");
    fireEvent.click(readAgain);
    await second.answered;
    await screen.findByText("3.5");
    expect(screen.queryByText("2.5")).toBeNull();
  });

  it("should keep the last reading in view while it reads again", async () => {
    const { client, scan, container } = await renderBrowser();
    const first = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: DETAILS,
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await first.answered;
    await screen.findByText("2.5");
    const second = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, value: "3.5" },
    });
    const [, readAgain] = getIconButtons(container, "refresh");
    fireEvent.click(readAgain);
    expect(screen.getByText("2.5")).toBeTruthy();
    await second.answered;
    await screen.findByText("3.5");
  });

  it("should read nothing while collapsed and the selection when expanded", async () => {
    const { client, scan } = await renderBrowser();
    const first = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: DETAILS,
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await first.answered;
    await screen.findByText("2.5");
    // A read sent while collapsed would take this answer first.
    const next = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, node: PUMP, browseName: PUMP.name, value: "3.5" },
    });
    fireEvent.click(screen.getByRole("button", { name: /TankPressure/ }));
    expect(screen.queryByText("2.5")).toBeNull();
    await act(async () => await scheduler.nextTask());
    fireEvent.click(screen.getByText("PumpSpeed"));
    fireEvent.click(screen.getByRole("button", { name: /PumpSpeed/ }));
    expect((await next.answered).args).toMatchObject({ nodeId: PUMP.nodeId });
    await screen.findByText("3.5");
  });

  it("should round a fractional value for display", async () => {
    const { client, scan } = await renderBrowser();
    const read = await answerNextCommand(client, scan, {
      type: OPCUA.Device.READ_NODE_COMMAND_TYPE,
      data: { ...DETAILS, value: "-0.9925542249712099" },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await read.answered;
    await screen.findByText("-0.99255");
  });

  it("should read only the latest node selected while a read is open", async () => {
    const { client, scan } = await renderBrowser();
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      fireEvent.click(screen.getByText("TankPressure"));
      const open = await awaitCommand(
        streamer,
        scan.key,
        OPCUA.Device.READ_NODE_COMMAND_TYPE,
      );
      fireEvent.click(screen.getByText("PumpSpeed"));
      // Lets the effect for PumpSpeed start before the next selection aborts it.
      await act(async () => await scheduler.nextTask());
      fireEvent.click(screen.getByText("TankPressure"));
      await answerCommand(client, scan, open, { data: DETAILS });
      const next = await awaitCommand(
        streamer,
        scan.key,
        OPCUA.Device.READ_NODE_COMMAND_TYPE,
      );
      expect(next.args).toMatchObject({ nodeId: TANK.nodeId });
      await answerCommand(client, scan, next, { data: { ...DETAILS, value: "3.5" } });
      await screen.findByText("3.5");
    } finally {
      streamer.close();
    }
  });

  it("should mark a node whose browse fails and keep the rest of the tree", async () => {
    const { client, scan } = await renderBrowser();
    const browse = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      variant: "error",
      message: "Failed to browse nodes",
      description: "The server returned BadUserAccessDenied.",
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await browse.answered;
    await screen.findByLabelText(/BadUserAccessDenied/);
    expect(screen.getByText("PumpSpeed")).toBeTruthy();
  });

  it("should show the children of a node whose members do not list, and mark it", async () => {
    const { client, scan } = await renderBrowser();
    const browse = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      variant: "warning",
      message: "Failed to list structure members",
      description:
        "cannot decode Broken: the server did not define the type of a member",
      data: { channels: [variable("TankLevel")] },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await browse.answered;
    await screen.findByText("TankLevel");
    expect(screen.getByLabelText(/cannot decode Broken/)).toBeTruthy();
  });
});

describe("Browser limits", () => {
  it("should warn when the server lists a root node that has no usable ID", async () => {
    const client = createTestClient();
    const { scan, device: dev } = await createScannedDevice(client);
    const description =
      "Nodes left out because their identifiers are not valid UTF-8: 1.";
    const root = await answerNextCommand(client, scan, {
      type: "browse",
      variant: "warning",
      message: "Failed to list all nodes",
      description,
      data: { channels: [TANK] },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    let statuses: Status.NotificationSpec[] = [];
    render(
      <>
        <OPCUA.Device.Browser
          target={await OPCUA.Device.retrieveTarget(client, dev.key)}
        />
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </>,
      { wrapper },
    );
    await root.answered;
    await screen.findByText("TankPressure");
    await waitFor(() =>
      expect(statuses).toEqual([
        expect.objectContaining({
          variant: "warning",
          name: dev.name,
          message: "Some nodes are missing",
          description,
        }),
      ]),
    );
  });

  it("should warn only when the server lists more nodes than the Driver loads", async () => {
    const client = createTestClient();
    const { scan, device: dev } = await createScannedDevice(client);
    const root = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [TANK, PUMP], truncated: true },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    let statuses: Status.NotificationSpec[] = [];
    render(
      <>
        <OPCUA.Device.Browser
          target={await OPCUA.Device.retrieveTarget(client, dev.key)}
        />
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </>,
      { wrapper },
    );
    await root.answered;
    await waitFor(() =>
      expect(statuses).toEqual([
        expect.objectContaining({
          variant: "warning",
          name: dev.name,
          message: "Showing the first 2 nodes",
          description:
            "The Driver stopped at a limit before it loaded every node. Enter a node ID in the search to open a node that is not shown.",
        }),
      ]),
    );
    const child = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [variable("TankLevel")], truncated: false },
    });
    fireEvent.click(screen.getByText("TankPressure"));
    await child.answered;
    await screen.findByText("TankLevel");
    expect(statuses).toHaveLength(1);
  });

  it("should count each node once in the warning", async () => {
    const client = createTestClient();
    const { scan, device: dev } = await createScannedDevice(client);
    const root = await answerNextCommand(client, scan, {
      type: OPCUA.Device.BROWSE_COMMAND_TYPE,
      data: { channels: [TANK, TANK, PUMP], truncated: true },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    let statuses: Status.NotificationSpec[] = [];
    render(
      <>
        <OPCUA.Device.Browser
          target={await OPCUA.Device.retrieveTarget(client, dev.key)}
        />
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </>,
      { wrapper },
    );
    await root.answered;
    await waitFor(() =>
      expect(statuses).toEqual([
        expect.objectContaining({ message: "Showing the first 2 nodes" }),
      ]),
    );
  });
});

describe("Browser shared nodes", () => {
  it("should open the children of a shared node under the parent that opens it", async () => {
    const { client, scan, container } = await renderBrowser();
    const expand = async (name: string, index: number, channels: string[]) => {
      const browse = await answerNextCommand(client, scan, {
        type: OPCUA.Device.BROWSE_COMMAND_TYPE,
        data: { channels: channels.map(variable) },
      });
      await waitFor(() =>
        expect(screen.getAllByText(name).length).toBeGreaterThan(index),
      );
      fireEvent.click(screen.getAllByText(name)[index]);
      await browse.answered;
    };
    await expand("TankPressure", 0, ["Shared"]);
    await expand("PumpSpeed", 0, ["Shared"]);
    await expand("Shared", 0, ["Leaf"]);
    await expand("Shared", 1, ["Leaf"]);
    await expand("Leaf", 1, ["Deep"]);
    await screen.findByText("Deep");
    const rows = () =>
      [...container.querySelectorAll("[draggable=true]")].map((r) => r.textContent);
    await waitFor(() =>
      expect(rows()).toEqual([
        "TankPressure",
        "Shared",
        "Leaf",
        "PumpSpeed",
        "Shared",
        "Leaf",
        "Deep",
      ]),
    );
  });
});
