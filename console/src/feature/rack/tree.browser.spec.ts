// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  connection,
  ethercat,
  group,
  logix,
  ni,
  NotFoundError,
  opcua,
  rack,
  type resource,
  rtsp,
  status,
  type Synnax as Client,
  task,
  udp,
} from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { binary } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  type RenderOptions,
  screen,
  waitFor,
} from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Group } from "@/feature/group";
import { Logix } from "@/feature/logix";
import { createController } from "@/feature/logix/testutil";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { SERVER_CERTIFICATE } from "@/feature/opcua/testutil";
import { Rack } from "@/feature/rack";
import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack as createRTSPRack } from "@/feature/rtsp/testutil";
import { Arc } from "@/platform/arc";
import { Device } from "@/platform/device";
import { answerNextCommand } from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import {
  createResource,
  expandTreeRow,
  findModalButton,
  findTreeRow,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { createTestClientWithGrants, selectTestProject } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const Item = Rack.TREE_ITEMS.rack;

/** Longer than the wait between two reads of the log, in milliseconds. */
const READ_AGAIN = 6_000;

const createRack = async () => await client.racks.create({ name: uniqueName("rack") });

const createArcRack = async () =>
  await client.racks.create({
    name: uniqueName("arc_rack"),
    integrations: [Arc.INTEGRATION_KEY],
  });

const createNIRackWithScanner = async () => {
  const r = await client.racks.create({
    name: uniqueName("ni_rack"),
    integrations: ["ni"],
  });
  const scanTask = await r.createTask({
    name: uniqueName("ni_scanner"),
    type: NI.Task.SCAN_TYPE,
    config: ni.scanConfigZ.parse({}),
  });
  return { rack: r, scanTask };
};

const createOPCUARackWithScanner = async () => {
  const r = await client.racks.create({
    name: uniqueName("opcua_rack"),
    integrations: [OPCUA.Device.INTEGRATION_KEY],
  });
  const scanTask = await r.createTask({
    name: uniqueName("opcua_scanner"),
    type: OPCUA.Device.SCAN_TYPE,
    config: {},
  });
  return { rack: r, scanTask };
};

const rackResource = (key: number, name: string) =>
  createResource(rack.resourceID(key), name);

const renderMenu = async (
  racks: { key: number; name: string }[],
  as: Client = client,
  onCaughtError?: RenderOptions["onCaughtError"],
  connectionStatus?: connection.Status,
) => {
  assertDefined(Item.ContextMenu);
  return await renderTreeContextMenu(Item.ContextMenu, {
    client: as,
    status: connectionStatus,
    resources: racks.map((r) => rackResource(r.key, r.name)),
    onCaughtError,
  });
};

/**
 * A client that may rename racks and read everything the menu touches, differing only
 * in the types it may create.
 */
const createRackWriter = async (...creatable: resource.ID[]) =>
  await createTestClientWithGrants(client, {
    retrieve: [rack.TYPE_RESOURCE_ID, task.TYPE_RESOURCE_ID, arc.TYPE_RESOURCE_ID],
    update: [rack.TYPE_RESOURCE_ID],
    create: creatable,
  });

describe("rack tree item", () => {
  describe("drop", () => {
    const root = Device.SCOPE_RESOURCE_ID;
    const destination = createResource(rack.resourceID(1), "rack");
    const canDrop = (id: resource.ID, ancestors: resource.ID[]): boolean =>
      Item.canDrop({
        source: { key: "tree", type: PTree.HAUL_TYPE },
        items: [PTree.createHaulItem(`${id.type}:${id.key}`)],
        root,
        destination,
        ancestors: [root],
        moved: [{ id, name: id.key, ancestors }],
      });

    it("should accept a group of its own rack", () => {
      expect(canDrop(group.resourceID("g"), [rack.resourceID(1), root])).toBe(true);
    });

    it("should refuse a group from another rack", () => {
      expect(canDrop(group.resourceID("g"), [rack.resourceID(2), root])).toBe(false);
    });

    it("should refuse a legacy device", () => {
      expect(canDrop({ type: "device", key: "d" }, [rack.resourceID(1), root])).toBe(
        false,
      );
    });

    it("should accept a typed device of its own rack out of a group", () => {
      const from = [group.resourceID("g"), rack.resourceID(1), root];
      expect(canDrop(logix.controller.resourceID("c"), from)).toBe(true);
      expect(canDrop(opcua.server.resourceID("s"), from)).toBe(true);
      expect(canDrop(rtsp.camera.resourceID("c"), from)).toBe(true);
      expect(canDrop(udp.socket.resourceID("u"), from)).toBe(true);
    });

    it("should refuse a typed device that another record holds", () => {
      const r = rack.resourceID(1);
      const slave = ethercat.slave.resourceID("s");
      expect(canDrop(slave, [ethercat.master.resourceID("m"), r, root])).toBe(false);
    });

    it("should refuse a rack", () => {
      expect(canDrop(rack.resourceID(2), [root])).toBe(false);
    });
  });

  it("should expose rename, arc creation, and delete for a single rack", async () => {
    const r = await createArcRack();
    await renderMenu([r]);
    expect(await screen.findByText("Create Arc automation")).toBeTruthy();
    expect(screen.getByText("Rename")).toBeTruthy();
    expect(screen.getByText("Delete")).toBeTruthy();
  });

  it("should hide arc creation for a rack without the Arc integration", async () => {
    const r = await createRack();
    await renderMenu([r]);
    await screen.findByText("Rename");
    expect(screen.queryByText("Create Arc automation")).toBeNull();
  });

  it("should offer Reload Console", async () => {
    const r = await createRack();
    await renderMenu([r]);
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should hide single-selection actions for a multi-rack selection", async () => {
    const a = await createRack();
    const b = await createRack();
    await renderMenu([a, b]);
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Create Arc automation")).toBeNull();
    expect(screen.queryByText("Copy as JSON")).toBeNull();
  });

  it("should delete the rack on the Core after confirmation", async () => {
    const r = await createRack();
    // The menu outlives the rack it deletes, and its items throw the deletion.
    await renderMenu([r], client, () => {});
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${r.name}?`);
    fireEvent.click(findModalButton("Delete"));
    await waitFor(async () => {
      await expect(client.racks.retrieve(r.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  it("should call several racks Drivers in the delete confirmation", async () => {
    const a = await createRack();
    const b = await createRack();
    await renderMenu([a, b], client, () => {});
    fireEvent.click(await screen.findByText("Delete"));
    expect(
      await screen.findByText("Are you sure you want to delete 2 Drivers?"),
    ).toBeTruthy();
  });

  it("should bind an automation created from the context menu to the rack", async () => {
    const r = await createArcRack();
    const name = uniqueName("arc");
    const { store } = await renderMenu([r]);
    await selectTestProject(store, client);
    fireEvent.click(await screen.findByText("Create Arc automation"));
    fireEvent.change(await screen.findByPlaceholderText("Arc name"), {
      target: { value: name },
    });
    fireEvent.click(findModalButton("Create"));
    await waitFor(async () => {
      const a = await client.arcs.retrieve({ name });
      expect((await client.arcs.task.retrieve(a.key))?.rack).toBe(r.key);
    });
  });

  it("should open the device picker scoped to the rack", async () => {
    const r = await createRack();
    await renderMenu([r]);
    fireEvent.click(await screen.findByText("Connect device"));
    expect(await screen.findByText("Connect by address")).toBeTruthy();
    const reasons = await screen.findAllByText("Driver not running");
    expect(reasons.length).toBeGreaterThan(0);
    expect(screen.queryByText(/^No running Driver has/)).toBeNull();
  });

  it("should hide the toggle scanner item for a rack without the NI integration", async () => {
    const r = await createRack();
    await renderMenu([r]);
    await screen.findByText("Rename");
    expect(screen.queryByText("Toggle NI device scanner")).toBeNull();
  });

  it("should hide the OPC UA Driver certificate for a rack without the OPC UA integration", async () => {
    const r = await createRack();
    await renderMenu([r]);
    await screen.findByText("Rename");
    expect(screen.queryByText("Show OPC UA Driver certificate")).toBeNull();
  });

  it("should open the OPC UA Driver certificate of the rack", async () => {
    const { rack: r, scanTask } = await createOPCUARackWithScanner();
    const { answered } = await answerNextCommand(client, scanTask, {
      type: OPCUA.Device.GET_CERTIFICATE_COMMAND_TYPE,
      data: { current: SERVER_CERTIFICATE },
    });
    await renderMenu([r]);
    fireEvent.click(await screen.findByText("Show OPC UA Driver certificate"));
    await answered;
    expect(
      await screen.findByText(
        "FF:65:16:FC:E0:22:F9:7F:23:B6:F6:79:17:9D:B7:FE:68:CB:2D:9C",
      ),
    ).toBeTruthy();
  });

  it("should toggle the NI scanner's disabled flag from the rack context menu", async () => {
    const { rack: r, scanTask } = await createNIRackWithScanner();
    await renderMenu([r]);
    fireEvent.click(await screen.findByText("Toggle NI device scanner"));
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve(scanTask.key);
      expect(ni.scanConfigZ.parse(config).disabled).toBe(true);
    });
  });
});

describe("rack groups", () => {
  it("should list a typed device in its group, not on the rack", async () => {
    const r = await createRack();
    const g = await client.groups.create({
      parent: rack.resourceID(r.key),
      name: uniqueName("group"),
    });
    const createChassis = async (grp?: group.Key) =>
      await client.ni.chassis.create({
        rack: r.key,
        name: uniqueName("chassis"),
        resourceName: uniqueName("res"),
        model: "cDAQ-9178",
        group: grp,
      });
    const loose = await createChassis();
    const grouped = await createChassis(g.key);
    // Groups list their members by the scope of the tree, so the tree is rooted at the
    // device scope.
    await renderLiveTree({
      client,
      root: Device.SCOPE_RESOURCE_ID,
      items: {
        ...Rack.TREE_ITEMS,
        ...NI.Chassis.TREE_ITEMS,
        ...Group.createTreeItems([NI.Chassis.GROUP_MEMBER]),
      },
      listRoot: (c) => [
        Tree.createSource(c.racks, { key: [r.key] }, (rk) =>
          Tree.toResource("rack")(rk.payload),
        ),
      ],
    });
    await findTreeRow(r.name);
    expandTreeRow(r.name);
    await findTreeRow(loose.name);
    expect(screen.queryByText(grouped.name)).toBeNull();
    expandTreeRow(g.name);
    expect(await findTreeRow(grouped.name)).not.toBeNull();
  });
});

describe("rack RTSP cameras", () => {
  it("should list the cameras of the rack", async () => {
    const r = await createRTSPRack(client);
    const camera = await createCamera(client, r.key);
    await renderLiveTree({
      client,
      root: Device.SCOPE_RESOURCE_ID,
      items: { ...Rack.TREE_ITEMS, ...RTSP.TREE_ITEMS },
      listRoot: (c) => [
        Tree.createSource(c.racks, { key: [r.key] }, (rk) =>
          Tree.toResource("rack")(rk.payload),
        ),
      ],
    });
    await findTreeRow(r.name);
    expandTreeRow(r.name);
    expect(await findTreeRow(camera.name)).toBeTruthy();
  });
});

describe("rack Logix controllers", () => {
  it("should list the controllers of the rack", async () => {
    const controller = await createController(client);
    const r = await client.racks.retrieve({ key: controller.rack });
    await renderLiveTree({
      client,
      root: Device.SCOPE_RESOURCE_ID,
      items: { ...Rack.TREE_ITEMS, ...Logix.TREE_ITEMS },
      listRoot: (c) => [
        Tree.createSource(c.racks, { key: [r.key] }, (rk) =>
          Tree.toResource("rack")(rk.payload),
        ),
      ],
    });
    await findTreeRow(r.name);
    expandTreeRow(r.name);
    expect(await findTreeRow(controller.name)).toBeTruthy();
  });
});

describe("rack NI devices", () => {
  it("should list an NI module under its chassis, not on the rack", async () => {
    const r = await createRack();
    const chassis = await client.ni.chassis.create({
      rack: r.key,
      name: uniqueName("chassis"),
      resourceName: uniqueName("res"),
      model: "cDAQ-9178",
    });
    const createDevice = async (holder?: ni.chassis.Key) =>
      await client.ni.devices.create({
        rack: r.key,
        name: uniqueName("ni_device"),
        resourceName: uniqueName("res"),
        model: "NI 9205",
        chassis: holder,
      });
    const mod = await createDevice(chassis.key);
    const standalone = await createDevice();
    await renderLiveTree({
      client,
      root: Device.SCOPE_RESOURCE_ID,
      items: { ...Rack.TREE_ITEMS, ...NI.Chassis.TREE_ITEMS, ...NI.TREE_ITEMS },
      listRoot: (c) => [
        Tree.createSource(c.racks, { key: [r.key] }, (rk) =>
          Tree.toResource("rack")(rk.payload),
        ),
      ],
    });
    await findTreeRow(r.name);
    expandTreeRow(r.name);
    await findTreeRow(standalone.name);
    await findTreeRow(chassis.name);
    expect(screen.queryByText(mod.name)).toBeNull();
    expandTreeRow(chassis.name);
    expect(await findTreeRow(mod.name)).not.toBeNull();
  });

  it("should move an NI module under the rack when it leaves its chassis", async () => {
    const r = await createRack();
    const chassis = await client.ni.chassis.create({
      rack: r.key,
      name: uniqueName("chassis"),
      resourceName: uniqueName("res"),
      model: "cDAQ-9178",
    });
    const mod = await client.ni.devices.create({
      rack: r.key,
      name: uniqueName("ni_device"),
      resourceName: uniqueName("res"),
      model: "NI 9205",
      chassis: chassis.key,
    });
    await renderLiveTree({
      client,
      root: Device.SCOPE_RESOURCE_ID,
      items: { ...Rack.TREE_ITEMS, ...NI.Chassis.TREE_ITEMS, ...NI.TREE_ITEMS },
      listRoot: (c) => [
        Tree.createSource(c.racks, { key: [r.key] }, (rk) =>
          Tree.toResource("rack")(rk.payload),
        ),
      ],
    });
    await findTreeRow(r.name);
    expandTreeRow(r.name);
    await findTreeRow(chassis.name);
    expect(screen.queryByText(mod.name)).toBeNull();
    await createTestClient().ni.devices.dispatch(
      mod.key,
      ni.device.set({ path: ["chassis"], value: null }),
    );
    expect(await findTreeRow(mod.name)).not.toBeNull();
  });
});

describe("copy properties", () => {
  it("should copy the stored rack as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const r = await createRack();
    await renderMenu([r]);
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(binary.JSON_CODEC.encodeString(r.payload)),
    );
  });
});

describe("rack log", () => {
  // As the Core sends it, with the time as a string.
  const LINE = {
    time: "1790014509000000000",
    level: "warn",
    logger: "ethercat",
    message: "slow bus",
  };

  /**
   * Answers the requests for the log of a Driver with LINE, because only a Driver can
   * write a log, through gRPC. Other requests reach the test Core.
   */
  const answerLog = () => {
    const answer = vi.fn(() => Response.json({ entries: [LINE] }));
    const real = globalThis.fetch;
    const spy = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async (input, init) => {
        const url = input instanceof Request ? input.url : input.toString();
        const [path] = url.split("?");
        if (path.endsWith("/api/v1/rack/log/retrieve")) return answer();
        return await real(input, init);
      });
    onTestFinished(() => spy.mockRestore());
    return answer;
  };

  const openLog = async (r: rack.Rack): Promise<HTMLElement> => {
    await renderMenu([r], client, undefined, {
      ...connection.DEFAULT_STATUS,
      variant: "success",
      message: "Connected",
    });
    fireEvent.click(await screen.findByText("Show log"));
    return await screen.findByRole("dialog");
  };

  it("should say that a Driver has sent no lines yet", async () => {
    const r = await createRack();
    const dialog = await openLog(r);
    await waitFor(() => expect(dialog.textContent).toContain(r.name));
    expect(
      await screen.findByText(
        "The Driver has sent no log lines since the Core started. " +
          "A Driver that logs in with a password cannot send its log.",
      ),
    ).toBeTruthy();
  });

  it("should show the lines of the Driver, and copy them with a header", async () => {
    const writeText = stubClipboardWriteText();
    const r = await createRack();
    answerLog();
    await openLog(r);
    const log = await screen.findByLabelText("Log");
    await waitFor(() => expect(log.textContent).toContain("WARN ethercat slow bus"));
    fireEvent.click(findModalButton("Copy logs"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(writeText.mock.calls[0][0]).toMatch(
      new RegExp(
        `^Synnax Driver log\\nName: ${r.name}\\nVersion: unknown\\nState: .+\\n` +
          "Copied: \\S+Z\\n\\n\\S+Z WARN ethercat slow bus$",
      ),
    );
  });

  it("should keep the lines when it cannot read the log again, and say why", async () => {
    // The client compares the clock with the one of the Core, so the clock stays real.
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const r = await createRack();
    const answer = answerLog();
    await openLog(r);
    const log = await screen.findByLabelText("Log");
    await waitFor(() => expect(log.textContent).toContain("slow bus"));
    answer.mockImplementation(() => new Response("no file", { status: 500 }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(READ_AGAIN);
    });
    expect(await screen.findByText("Failed to read the log")).toBeTruthy();
    expect(log.textContent).toContain("slow bus");
  });

  it("should wait five seconds after each answer before it reads again", async () => {
    // The clock measures the faked timeouts, not the time that the specs take.
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout", "performance"],
      shouldAdvanceTime: true,
    });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const r = await createRack();
    const reads: number[] = [];
    answerLog().mockImplementation(() => {
      reads.push(performance.now());
      return Response.json({
        entries: reads.map((_, i) => ({ ...LINE, message: `answer ${i + 1}` })),
      });
    });
    await openLog(r);
    const log = await screen.findByLabelText("Log");
    for (let i = 1; i < 4; i++) {
      await waitFor(() => expect(log.textContent).toContain(`answer ${i}`));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(READ_AGAIN);
      });
    }
    await waitFor(() => expect(log.textContent).toContain("answer 4"));
    const waits = reads.slice(1).map((time, i) => time - reads[i]);
    expect(Math.min(...waits)).toBeGreaterThanOrEqual(5_000);
  });

  it("should offer no log for the embedded Driver", async () => {
    const [embedded] = await client.racks.retrieve({
      where: { embedded: { eq: true } },
    });
    await renderMenu([embedded]);
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.queryByText("Show log")).toBeNull();
  });
});

describe("permission to write the rack", () => {
  it("should withhold rename, arc creation, and delete from a viewer", async () => {
    const r = await createArcRack();
    await renderMenu([r], await roles.get("Viewer"));
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Create Arc automation")).toBeNull();
    expect(screen.queryByText("Show log")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });

  it("should withhold the OPC UA Driver certificate from a viewer", async () => {
    const { rack: r } = await createOPCUARackWithScanner();
    await renderMenu([r], await roles.get("Viewer"));
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.queryByText("Show OPC UA Driver certificate")).toBeNull();
  });

  it("should withhold the scanner toggle from a subject who cannot create tasks", async () => {
    const { rack: r } = await createNIRackWithScanner();
    await renderMenu([r], await createRackWriter(arc.TYPE_RESOURCE_ID));
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Toggle NI device scanner")).toBeNull();
  });

  it("should withhold Connect device from a subject who cannot create devices", async () => {
    const r = await createRack();
    await renderMenu([r], await createRackWriter(arc.TYPE_RESOURCE_ID));
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Connect device")).toBeNull();
  });

  it("should withhold arc creation from a subject who cannot create tasks", async () => {
    const r = await createArcRack();
    await renderMenu([r], await createRackWriter(arc.TYPE_RESOURCE_ID));
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Create Arc automation")).toBeNull();
  });

  it("should offer arc creation to a subject who may create Arcs, tasks, and statuses", async () => {
    const r = await createArcRack();
    await renderMenu(
      [r],
      await createRackWriter(
        arc.TYPE_RESOURCE_ID,
        task.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
      ),
    );
    expect(await screen.findByText("Create Arc automation")).toBeTruthy();
  });

  it("should offer Connect device to a subject who may create devices", async () => {
    const r = await createRack();
    await renderMenu([r], await createRackWriter(Device.SCOPE_RESOURCE_ID));
    expect(await screen.findByText("Connect device")).toBeTruthy();
  });

  it("should offer the scanner toggle to a subject who may create tasks", async () => {
    const { rack: r } = await createNIRackWithScanner();
    await renderMenu([r], await createRackWriter(task.TYPE_RESOURCE_ID));
    expect(await screen.findByText("Toggle NI device scanner")).toBeTruthy();
  });
});
