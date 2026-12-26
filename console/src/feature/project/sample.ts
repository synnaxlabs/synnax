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
  type channel,
  DataType,
  lineplot,
  NotFoundError,
  type query,
  rack,
  schematic,
  status,
  type Synnax,
  UnexpectedError,
} from "@synnaxlabs/client";
import { dynamicWindow, TimeSpan } from "@synnaxlabs/x";

const NAME = "Sample project";

// The user can hold the names of the sample in the project.
const NAME_OPTIONS: query.NameOptions = { renameIfTaken: true };

// Fixed keys let each new sample replace the last one, even after a rename, so only one
// copy of the Arc programs drives the sample channels.
export const KEYS = {
  project: "adacd22e-b3a6-4b20-a587-136795288889",
  schematic: "07ba9c3b-d84e-4e85-934d-e2c750355791",
  linePlot: "7a17bb62-2916-496d-9b4a-55e95c91bca4",
  panel: "6800879c-af6f-4cc7-999d-b356369c47ce",
  simulator: "c9873e9f-69bd-473f-8653-dd4e760b19ec",
  sequence: "c5886fec-bd93-4e34-ab17-b53f342e9729",
} as const;

const TANK_PT = "sample_tank_pt";
const PRESS_VLV_STATE = "sample_press_vlv_state";
const VENT_VLV_STATE = "sample_vent_vlv_state";
const PRESS_VLV_CMD = "sample_press_vlv_cmd";
const VENT_VLV_CMD = "sample_vent_vlv_cmd";
const START_CMD = "sample_start_cmd";
const ABORT_CMD = "sample_abort_cmd";

type Channels = Record<
  | typeof TANK_PT
  | typeof PRESS_VLV_STATE
  | typeof VENT_VLV_STATE
  | typeof PRESS_VLV_CMD
  | typeof VENT_VLV_CMD
  | typeof START_CMD
  | typeof ABORT_CMD,
  channel.Key
>;

const createChannels = async (client: Synnax): Promise<Channels> => {
  const opts = { retrieveIfNameExists: true };
  const created = await client.channels.create(
    [
      { name: TANK_PT, dataType: DataType.FLOAT64 },
      { name: PRESS_VLV_STATE, dataType: DataType.UINT8 },
      { name: VENT_VLV_STATE, dataType: DataType.UINT8 },
      { name: PRESS_VLV_CMD, dataType: DataType.UINT8, virtual: true },
      { name: VENT_VLV_CMD, dataType: DataType.UINT8, virtual: true },
      { name: START_CMD, dataType: DataType.UINT8, virtual: true },
      { name: ABORT_CMD, dataType: DataType.UINT8, virtual: true },
    ],
    opts,
  );
  return Object.fromEntries(created.map((ch) => [ch.name, ch.key])) as Channels;
};

// Handle offsets below the tops of the valve and vent symbols, measured in the Console.
// A pipe between handles at different heights draws a small jog.
const VALVE_HANDLE_Y = 19.296875;
const VENT_HANDLE_Y = 25.5;

const VENT_VLV_POSITION = { x: 477, y: -35 };

const VALVE: schematic.symbol.Ref = { type: "builtin", name: "valve" };
// The key of the state that a built-in valve opens and closes on.
const ACTIVE = "active";

const createSchematic = (ch: Channels): schematic.New => ({
  key: KEYS.schematic,
  name: "Tank",
  nodes: [
    {
      key: "press_vlv",
      position: { x: 155, y: 180 },
      name: "Press valve",
      config: {
        variant: "symbol",
        spec: VALVE,
        states: [
          {
            key: ACTIVE,
            source: {
              type: "channel",
              key: ch[PRESS_VLV_STATE],
              command: ch[PRESS_VLV_CMD],
            },
          },
        ],
      },
    },
    {
      key: "tank",
      position: { x: 300, y: 0 },
      name: "Tank",
      config: {
        variant: "tank",
        channel: ch[TANK_PT],
        bounds: { lower: 0, upper: 500 },
      },
    },
    {
      key: "vent_vlv",
      position: VENT_VLV_POSITION,
      name: "Vent valve",
      config: {
        variant: "symbol",
        spec: VALVE,
        states: [
          {
            key: ACTIVE,
            source: {
              type: "channel",
              key: ch[VENT_VLV_STATE],
              command: ch[VENT_VLV_CMD],
            },
          },
        ],
      },
    },
    {
      key: "vent",
      position: {
        x: 590,
        y: VENT_VLV_POSITION.y + VALVE_HANDLE_Y - VENT_HANDLE_Y,
      },
      config: { variant: "symbol", spec: { type: "builtin", name: "vent" } },
    },
    {
      key: "tank_pt",
      position: { x: 310, y: 244 },
      name: "Tank pressure",
      config: {
        variant: "readout",
        channel: ch[TANK_PT],
        units: "psi",
        precision: 1,
      },
    },
    {
      key: "start",
      position: { x: 270, y: 292 },
      name: "Start",
      config: {
        variant: "button",
        commandChannel: ch[START_CMD],
      },
    },
    {
      key: "abort",
      position: { x: 394, y: 292 },
      name: "Abort",
      config: {
        variant: "button",
        commandChannel: ch[ABORT_CMD],
      },
    },
  ],
  edges: [
    {
      key: "press_vlv_to_tank",
      source: { node: "press_vlv", param: "2" },
      target: { node: "tank", param: "5" },
      config: { variant: "pipe" },
    },
    {
      key: "tank_to_vent_vlv",
      source: { node: "tank", param: "3" },
      target: { node: "vent_vlv", param: "1" },
      config: { variant: "pipe" },
    },
    {
      key: "vent_vlv_to_vent",
      source: { node: "vent_vlv", param: "2" },
      target: { node: "vent", param: "1" },
      config: { variant: "pipe" },
    },
  ],
});

const createLinePlot = (ch: Channels): lineplot.New => ({
  key: KEYS.linePlot,
  name: "Tank pressure",
  channels: {
    y1: [ch[TANK_PT]],
    y2: [ch[PRESS_VLV_STATE], ch[VENT_VLV_STATE]],
  },
  ranges: [{ variant: "window", window: dynamicWindow(TimeSpan.seconds(30)) }],
});

const deploy = async (client: Synnax, key: arc.Key): Promise<void> => {
  const racks = await client.racks.retrieve({
    integrations: rack.integrationZ.enum.arc,
    embedded: true,
  });
  if (racks.length === 0) throw new NotFoundError("No Driver can run Arc programs");
  const task = await client.arcs.updateTask(key, { rack: racks[0].key });
  if (task == null) throw new UnexpectedError(`Arc ${key} has no task`);
  // A start leaves a running Arc alone, so the stop resets its stage and state. The
  // Driver does not answer a stop for a new task, but it runs commands in order, so the
  // start's status also means the stop ran.
  await task.stop();
  const state = await task.executeCommandSync({ type: "start" });
  if (state.variant === "error") throw status.toError(state);
};

export const exists = async (client: Synnax): Promise<boolean> => {
  const found = await client.projects.retrieve({ key: { eq: KEYS.project } });
  return found.length > 0;
};

/**
 * The text of the sample's Arc programs, from `sampleSimulator.arc` and
 * `sampleSequence.arc`.
 */
export interface Programs {
  simulator: string;
  sequence: string;
}

/**
 * Creates the sample project and starts its Arc programs, replacing any old sample. The
 * line plot shows the last 30 seconds.
 */
export const create = async (client: Synnax, programs: Programs): Promise<void> => {
  const ch = await createChannels(client);
  // A reset keeps the project, so the visualizations that the user added to it stay.
  // The project also keeps its name when another project holds the name of the sample.
  if (await exists(client)) {
    const projects = await client.projects.retrieve({});
    if (projects.every(({ name }) => name !== NAME))
      await client.projects.rename(KEYS.project, NAME);
  } else await client.projects.create({ key: KEYS.project, name: NAME }, NAME_OPTIONS);
  // Deleting an Arc deletes its task, which stops the old program.
  await Promise.all([
    client.arcs.delete([KEYS.simulator, KEYS.sequence]),
    client.panels.delete(KEYS.panel),
    client.schematics.delete(KEYS.schematic),
    client.lineplots.delete(KEYS.linePlot),
  ]);
  await client.schematics.create(
    { ...createSchematic(ch), project: KEYS.project },
    NAME_OPTIONS,
  );
  await client.lineplots.create(
    { ...createLinePlot(ch), project: KEYS.project },
    NAME_OPTIONS,
  );
  await client.arcs.create([
    {
      key: KEYS.simulator,
      name: "Tank simulator",
      type: "automation",
      source: { mode: "text", text: { raw: programs.simulator } },
    },
    {
      key: KEYS.sequence,
      name: "Press sequence",
      type: "automation",
      source: { mode: "text", text: { raw: programs.sequence } },
    },
  ]);
  await deploy(client, KEYS.simulator);
  await deploy(client, KEYS.sequence);
  await client.panels.create(
    {
      key: KEYS.panel,
      name: NAME,
      project: KEYS.project,
      root: {
        variant: "split",
        direction: "x",
        size: 0.55,
        first: {
          variant: "split",
          direction: "y",
          size: 0.55,
          first: {
            variant: "leaf",
            tabs: [
              { variant: "resource", resource: schematic.resourceID(KEYS.schematic) },
            ],
          },
          last: {
            variant: "leaf",
            tabs: [
              { variant: "resource", resource: lineplot.resourceID(KEYS.linePlot) },
            ],
          },
        },
        last: {
          variant: "leaf",
          tabs: [
            { variant: "resource", resource: arc.resourceID(KEYS.sequence) },
            { variant: "resource", resource: arc.resourceID(KEYS.simulator) },
          ],
        },
      },
    },
    NAME_OPTIONS,
  );
};
