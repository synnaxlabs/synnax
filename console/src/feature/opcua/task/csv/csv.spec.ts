// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { CSV } from "@/feature/opcua/task/csv";

const convertRead = (node: OPCUA.Device.ScannedNode): OPCUA.Task.ReadChannel => ({
  key: OPCUA.Device.nodeIdentity(node),
  nodeName: node.name,
  nodeId: node.nodeId,
  field: node.field,
  dataType: node.dataType,
  channel: 0,
  disabled: false,
  name: "",
});

const convertWrite = (
  node: OPCUA.Device.ScannedNode,
): OPCUA.Task.WriteChannel | null =>
  node.field !== ""
    ? null
    : {
        key: node.nodeId,
        nodeName: node.name,
        nodeId: node.nodeId,
        dataType: node.dataType,
        cmdChannel: 0,
        disabled: false,
        name: "",
      };

const decodeTimed = (
  text: string,
  existing: OPCUA.Task.ReadChannel[] = [],
  time?: opcua.TimeNode,
) => CSV.decode(text, { existing, convert: convertRead, timed: true, time });

const decodeRead = (text: string, existing: OPCUA.Task.ReadChannel[] = []) =>
  decodeTimed(text, existing).channels;

const decodeWrite = (text: string, existing: OPCUA.Task.WriteChannel[] = []) =>
  CSV.decode(text, { existing, convert: convertWrite }).channels;

interface CreateReadChannelOverrides
  extends
    Partial<Omit<OPCUA.Task.ReadChannel, "nodeId">>,
    Pick<OPCUA.Task.ReadChannel, "nodeId"> {}

const createReadChannel = (
  overrides: CreateReadChannelOverrides,
): OPCUA.Task.ReadChannel => {
  const ch: OPCUA.Task.ReadChannel = {
    key: "",
    nodeName: "",
    field: "",
    dataType: "float32",
    channel: 0,
    disabled: false,
    name: "",
    ...overrides,
  };
  return { ...ch, key: OPCUA.Device.nodeIdentity(ch) };
};

interface CreateWriteChannelOverrides
  extends
    Partial<Omit<OPCUA.Task.WriteChannel, "nodeId">>,
    Pick<OPCUA.Task.WriteChannel, "nodeId"> {}

const createWriteChannel = (
  overrides: CreateWriteChannelOverrides,
): OPCUA.Task.WriteChannel => {
  const ch: OPCUA.Task.WriteChannel = {
    key: "",
    nodeName: "",
    dataType: "float32",
    cmdChannel: 0,
    disabled: false,
    name: "",
    ...overrides,
  };
  return { ...ch, key: ch.nodeId };
};

const READ_CHANNELS = [
  createReadChannel({ nodeId: "ns=2;s=Pump", nodeName: "Pump", name: "pump, inlet" }),
  createReadChannel({
    nodeId: "ns=2;s=Motor",
    nodeName: "Motor.Speed",
    field: "Speed",
    disabled: true,
  }),
  createReadChannel({
    nodeId: "nsu=urn:plc;i=1001",
    nodeName: "1001",
    dataType: "timestamp",
  }),
];

const TIME: opcua.TimeNode = {
  nodeId: "nsu=urn:plc;i=1001",
  nodeName: "1001",
  field: "",
};

const WRITE_CHANNELS = [
  createWriteChannel({ nodeId: "ns=2;s=Valve", nodeName: "Valve", name: "valve_cmd" }),
  createWriteChannel({
    nodeId: 'ns=2;s="Setpoint"',
    nodeName: '"Setpoint"',
    dataType: "uint8",
    disabled: true,
  }),
];

describe("CSV", () => {
  describe("encode", () => {
    it("should write a time column for a read task, with the time node first", () => {
      expect(CSV.encode(READ_CHANNELS, { timed: true, time: TIME })).toBe(
        [
          "name,node_name,node_id,field,data_type,enabled,time",
          ",1001,nsu=urn:plc;i=1001,,timestamp,true,true",
          '"pump, inlet",Pump,ns=2;s=Pump,,float32,true,false',
          ",Motor.Speed,ns=2;s=Motor,Speed,float32,false,false",
          ",1001,nsu=urn:plc;i=1001,,timestamp,true,false",
          "",
        ].join("\n"),
      );
    });

    it("should write the field of a time node in a structure", () => {
      const time = { nodeId: "ns=2;s=Clock", nodeName: "Clock.Now", field: "Now" };
      expect(CSV.encode([], { timed: true, time })).toBe(
        [
          "name,node_name,node_id,field,data_type,enabled,time",
          ",Clock.Now,ns=2;s=Clock,Now,timestamp,true,true",
          "",
        ].join("\n"),
      );
    });

    it("should write no time column for a write task", () => {
      expect(CSV.encode(WRITE_CHANNELS)).toBe(
        [
          "name,node_name,node_id,field,data_type,enabled",
          "valve_cmd,Valve,ns=2;s=Valve,,float32,true",
          ',"""Setpoint""","ns=2;s=""Setpoint""",,uint8,false',
          "",
        ].join("\n"),
      );
    });

    it("should put a ' before a name that a spreadsheet would run as a formula", () => {
      const channels = [
        createReadChannel({ nodeId: "ns=2;s=Pump", nodeName: "=Pump", name: "-flow" }),
        createReadChannel({ nodeId: "ns=2;s=Tank", nodeName: "-12.5", name: "@tank" }),
      ];
      expect(CSV.encode(channels, { timed: true })).toBe(
        [
          "name,node_name,node_id,field,data_type,enabled,time",
          `"'-flow","'=Pump",ns=2;s=Pump,,float32,true,false`,
          `"'@tank",-12.5,ns=2;s=Tank,,float32,true,false`,
          "",
        ].join("\n"),
      );
    });

    it("should write only the header for an empty channel list", () => {
      expect(CSV.encode([], { timed: true })).toBe(
        "name,node_name,node_id,field,data_type,enabled,time\n",
      );
    });
  });

  describe("decode", () => {
    it("should decode the channels and the time node a read task encodes", () => {
      expect(
        decodeTimed(CSV.encode(READ_CHANNELS, { timed: true, time: TIME })),
      ).toEqual({ channels: READ_CHANNELS, time: TIME });
    });

    it("should decode the time node of a structure field", () => {
      const time = { nodeId: "ns=2;s=Clock", nodeName: "Clock.Now", field: "Now" };
      expect(decodeTimed(CSV.encode([], { timed: true, time }))).toEqual({
        channels: [],
        time,
      });
    });

    it("should read the index column of a file that v0.62 wrote as the time", () => {
      expect(
        decodeTimed(
          [
            "name,node_name,node_id,field,data_type,enabled,index",
            "plc_time,1001,nsu=urn:plc;i=1001,,timestamp,true,true",
            "pump,Pump,ns=2;s=Pump,,float32,true,false",
          ].join("\n"),
        ),
      ).toEqual({
        channels: [
          createReadChannel({ nodeId: "ns=2;s=Pump", nodeName: "Pump", name: "pump" }),
        ],
        time: TIME,
      });
    });

    it("should read the time column when a file has both columns", () => {
      expect(
        decodeTimed("node_id,index,time\nns=2;s=A,true,false\n").time,
      ).toBeUndefined();
    });

    it("should decode a disabled time row as a disabled channel", () => {
      expect(
        decodeTimed("node_id,data_type,enabled,time\nns=2;s=A,timestamp,false,true\n"),
      ).toEqual({
        channels: [
          createReadChannel({
            nodeId: "ns=2;s=A",
            nodeName: "A",
            dataType: "timestamp",
            disabled: true,
          }),
        ],
      });
    });

    it("should keep the time row of a node that the task holds as a channel", () => {
      const existing = [createReadChannel({ nodeId: TIME.nodeId })];
      expect(
        decodeTimed(CSV.encode([], { timed: true, time: TIME }), existing),
      ).toEqual({ channels: [], time: TIME });
    });

    it("should accept the time node that the task already has", () => {
      expect(
        decodeTimed(CSV.encode(READ_CHANNELS, { timed: true, time: TIME }), [], TIME),
      ).toEqual({ channels: READ_CHANNELS });
    });

    it("should reject a second time row", () => {
      expect(() =>
        decodeTimed("node_id,time\nns=2;s=A,true\nns=2;s=B,false\nns=2;s=C,true\n"),
      ).toThrow(new Error("Row 4 sets time, but row 2 already does."));
    });

    it("should reject a time row when the task has another time node", () => {
      expect(() => decodeTimed("node_id,time\nns=2;s=A,true\n", [], TIME)).toThrow(
        new Error("Row 2 sets time, but the task already has the time node 1001."),
      );
    });

    it("should decode the channels a write task encodes", () => {
      expect(decodeWrite(CSV.encode(WRITE_CHANNELS))).toEqual(WRITE_CHANNELS);
    });

    it("should decode the formula text a task encodes", () => {
      const channels = [
        createReadChannel({ nodeId: "ns=2;s=Pump", nodeName: "=Pump", name: "-flow" }),
        createReadChannel({ nodeId: "ns=2;s=Tank", nodeName: "-12.5", name: "+tank" }),
        createReadChannel({ nodeId: "ns=2;s=Valve", nodeName: "'Valve", name: "'-1" }),
      ];
      expect(decodeRead(CSV.encode(channels, { timed: true }))).toEqual(channels);
    });

    it("should keep the node names that a folder gives its channels", () => {
      const channels = [
        createReadChannel({
          nodeId: "ns=2;s=Line1.Pressure",
          nodeName: "Tank_Pressure",
        }),
      ];
      expect(decodeRead(CSV.encode(channels, { timed: true }))).toEqual(channels);
    });

    it("should keep the spaces at the ends of a node ID", () => {
      const channels = [
        createReadChannel({ nodeId: "ns=2;s=Pump ", nodeName: "Pump " }),
      ];
      expect(decodeRead(CSV.encode(channels, { timed: true }))).toEqual(channels);
    });

    it("should keep commas and quotes inside quoted fields", () => {
      const [ch] = decodeRead(
        'name,node_id\n"flow, total","ns=2;s=Line ""A"", flow"\n',
      );
      expect(ch).toMatchObject({
        name: "flow, total",
        nodeId: 'ns=2;s=Line "A", flow',
        nodeName: 'Line "A", flow',
      });
    });

    it("should decode tab delimited text", () => {
      const [ch] = decodeRead("name\tnode_id\nflow, total\tns=2;s=Flow\n");
      expect(ch).toMatchObject({ name: "flow, total", nodeId: "ns=2;s=Flow" });
    });

    it("should match headers without regard to case and ignore unknown columns", () => {
      const [ch] = decodeRead(
        "Comment,NODE_ID,Data_Type,Name,Enabled\nspare,ns=2;s=Tank,Float64,tank,FALSE\n",
      );
      expect(ch).toMatchObject({
        nodeId: "ns=2;s=Tank",
        dataType: "float64",
        name: "tank",
        disabled: true,
      });
    });

    it("should default a missing column to an enabled float32 channel with no name", () => {
      const [ch] = decodeRead("node_id\nns=2;s=Tank\n");
      expect(ch).toEqual(
        createReadChannel({ nodeId: "ns=2;s=Tank", nodeName: "Tank" }),
      );
    });

    it("should name a node after its node ID when the ID has no identifier type", () => {
      const [ch] = decodeRead("node_id\nTank\n");
      expect(ch.nodeName).toBe("Tank");
    });

    it("should accept 1 and 0 as booleans", () => {
      const { channels, time } = decodeTimed(
        "node_id,enabled,time\nns=2;s=A,0,0\nns=2;s=B,1,1\n",
      );
      expect(channels.map(({ nodeId, disabled }) => [nodeId, disabled])).toEqual([
        ["ns=2;s=A", true],
      ]);
      expect(time?.nodeId).toBe("ns=2;s=B");
    });

    it("should skip rows for a node and field that the task or an earlier row holds", () => {
      const existing = [createReadChannel({ nodeId: "ns=2;s=Motor" })];
      const channels = decodeRead(
        [
          "node_id,field,name",
          "ns=2;s=Motor,,held",
          "ns=2;s=Motor,Speed,speed",
          "ns=2;s=Pump,,pump",
          "ns=2;s=Pump,,again",
          "ns=2;s=Motor,Speed,again",
        ].join("\n"),
        existing,
      );
      expect(channels.map(({ name }) => name)).toEqual(["speed", "pump"]);
    });

    it("should skip structure field rows for a write task", () => {
      const channels = decodeWrite(
        "node_id,field\nns=2;s=Motor,Speed\nns=2;s=Valve,\n",
      );
      expect(channels).toEqual([
        createWriteChannel({ nodeId: "ns=2;s=Valve", nodeName: "Valve" }),
      ]);
    });

    it("should ignore the time column for a write task", () => {
      const [ch] = decodeWrite("node_id,time\nns=2;s=Valve,maybe\n");
      expect(ch).toEqual(
        createWriteChannel({ nodeId: "ns=2;s=Valve", nodeName: "Valve" }),
      );
    });

    it.each([
      ["no text", "", "The CSV file has no node_id column."],
      [
        "no node_id column",
        "name,field\npump,\n",
        "The CSV file has no node_id column.",
      ],
      ["an empty node_id", "name,node_id\na,ns=2;s=A\nb,\n", "Row 3 has no node_id."],
      [
        "an unknown data type",
        "node_id,data_type\nns=2;s=A,float\n",
        'Row 2 has data_type "float", which is not a Synnax data type.',
      ],
      [
        "the unknown data type",
        "node_id,data_type\nns=2;s=A,unknown\n",
        'Row 2 has data_type "unknown", which is not a Synnax data type.',
      ],
      [
        "an enabled value that is not a boolean",
        "node_id,enabled\nns=2;s=A,yes\n",
        'Row 2 has enabled "yes", which is not true or false.',
      ],
      [
        "a time value that is not a boolean",
        "node_id,time\nns=2;s=A,maybe\n",
        'Row 2 has time "maybe", which is not true or false.',
      ],
      [
        "an index value that is not a boolean",
        "node_id,index\nns=2;s=A,maybe\n",
        'Row 2 has index "maybe", which is not true or false.',
      ],
    ])("should reject text with %s", (_, text, message) => {
      expect(() => decodeRead(text)).toThrow(new Error(message));
    });
  });
});
