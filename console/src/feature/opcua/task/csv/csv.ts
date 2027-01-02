// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua } from "@synnaxlabs/client";
import { csv, DataType } from "@synnaxlabs/x";

import { Device } from "@/feature/opcua/device";
import type { Channel } from "@/feature/opcua/task/types";

const COLUMNS = ["name", "node_name", "node_id", "field", "data_type", "enabled"];

const TIME_COLUMN = "time";

/** The column of the time node in files that v0.62 wrote. */
const INDEX_COLUMN = "index";

const DATA_TYPES = new Set(DataType.ALL.map((dt) => dt.toString()));

// The text after the identifier type, such as Motor in ns=2;s=Motor.
const NODE_ID_IDENTIFIER = /^(?:nsu?=[^;]*;)?[isgb]=(.+)$/su;

export interface EncodeParams {
  /** True when the task can have a time node, which adds the time column. */
  timed?: boolean;
  /** The time node of the task, written as a line with time set to true. */
  time?: opcua.TimeNode;
}

/**
 * @returns the channels as CSV text: a header, then the time node and each channel,
 * one per line.
 */
export const encode = (
  channels: Channel[],
  { timed = false, time }: EncodeParams = {},
): string => {
  const header = timed ? [...COLUMNS, TIME_COLUMN] : COLUMNS;
  const rows = channels.map((ch) => {
    const row = [
      ch.name,
      ch.nodeName,
      ch.nodeID,
      "field" in ch ? ch.field : "",
      ch.dataType ?? "",
      String(!ch.disabled),
    ];
    if (timed) row.push("false");
    return row;
  });
  if (timed && time != null)
    rows.unshift([
      "",
      time.nodeName,
      time.nodeID,
      time.field,
      DataType.TIMESTAMP.toString(),
      "true",
      "true",
    ]);
  const lines = [header, ...rows].map((row) => row.map(csv.formatValue).join(","));
  return `${lines.join("\n")}\n`;
};

export interface DecodeParams<C extends Channel> extends EncodeParams {
  /** The channels the task already holds. */
  existing: C[];
  /** @returns the task's channel for a node, or null if the task cannot hold it. */
  convert: (node: Device.ScannedNode) => C | null;
}

export interface Decoded<C extends Channel> {
  /** The channels to add to the task. */
  channels: C[];
  /** The new time node of the task, if the text gives one. */
  time?: opcua.TimeNode;
}

const parseBoolean = (value: string, column: string, row: number): boolean | null => {
  if (value === "") return null;
  const lower = value.toLowerCase();
  if (lower === "true" || lower === "1") return true;
  if (lower === "false" || lower === "0") return false;
  throw new Error(`Row ${row} has ${column} "${value}", which is not true or false.`);
};

const parseDataType = (value: string, row: number): string => {
  if (value === "") return DataType.FLOAT32.toString();
  const lower = value.toLowerCase();
  if (!DATA_TYPES.has(lower))
    throw new Error(
      `Row ${row} has data_type "${value}", which is not a Synnax data type.`,
    );
  return lower;
};

const nodeName = (nodeID: string, field: string): string => {
  const name = NODE_ID_IDENTIFIER.exec(nodeID)?.[1] ?? nodeID;
  return field === "" ? name : `${name}.${field}`;
};

/**
 * Decodes comma or tab delimited text into the channels to add to a task, and its time
 * node. Header names ignore case, and unknown columns are ignored. An enabled row with
 * time set to true gives the time node, and a disabled one gives a disabled channel. A
 * file that v0.62 wrote names the time column index.
 * @returns a channel for each other row, except rows for a node and field that the
 * task or an earlier row holds, and rows that `convert` rejects. The time row and the
 * channel rows of one node do not hold each other.
 * @throws {Error} if the text has no node_id column, or a row has no node ID, an
 * unknown data type, or a boolean other than true, false, 1, or 0, or if two rows give
 * a time node, or one gives a node other than the time node of the task. The message
 * names the row, with the header as row 1.
 */
export const decode = <C extends Channel>(
  text: string,
  { existing, convert, timed = false, time: held }: DecodeParams<C>,
): Decoded<C> => {
  const [header = [], ...rows] = csv.parseBlock(text);
  const columns = header.map((name) => name.toLowerCase());
  if (!columns.includes("node_id"))
    throw new Error("The CSV file has no node_id column.");
  const timeColumn = columns.includes(TIME_COLUMN) ? TIME_COLUMN : INDEX_COLUMN;
  const identities = new Set(existing.map(Device.nodeIdentity));
  const decoded: Decoded<C> = { channels: [] };
  let timeRow = 0;
  rows.forEach((cells, i) => {
    const row = i + 2;
    const cell = (column: string) => {
      const c = columns.indexOf(column);
      return c === -1 ? "" : csv.removeFormulaGuard(cells[c] ?? "");
    };
    const nodeID = cell("node_id");
    if (nodeID === "") throw new Error(`Row ${row} has no node_id.`);
    const field = cell("field");
    const dataType = parseDataType(cell("data_type"), row);
    const enabled = parseBoolean(cell("enabled"), "enabled", row) ?? true;
    const isTime = timed && (parseBoolean(cell(timeColumn), timeColumn, row) ?? false);
    const name = cell("node_name") || nodeName(nodeID, field);
    const key = Device.nodeIdentity({ nodeID, field });
    if (isTime && enabled) {
      if (timeRow !== 0)
        throw new Error(`Row ${row} sets time, but row ${timeRow} already does.`);
      timeRow = row;
      if (held == null) decoded.time = { nodeID, nodeName: name, field };
      else if (Device.nodeIdentity(held) !== key)
        throw new Error(
          `Row ${row} sets time, but the task already has the time node ${held.nodeName || held.nodeID}.`,
        );
      return;
    }
    if (identities.has(key)) return;
    const ch = convert({
      key,
      name,
      nodeID,
      field,
      dataType,
      isArray: false,
      nodeClass: "Variable",
    });
    if (ch == null) return;
    identities.add(key);
    decoded.channels.push({ ...ch, name: cell("name"), disabled: !enabled });
  });
  return decoded;
};
