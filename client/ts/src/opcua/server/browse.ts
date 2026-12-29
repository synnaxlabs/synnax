// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, DataType, record } from "@synnaxlabs/x";
import * as z from "zod";

import type { task } from "@/task";

export const SCAN_TYPE = "opc_scan";
export const BROWSE_COMMAND_TYPE = "browse";

export const scanSchemas = {
  type: z.literal(SCAN_TYPE),
  config: record.nullishToEmpty(),
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

const nodeFieldsZ = z.object({
  nodeId: z.string(),
  name: z.string(),
  nodeClass: z.string(),
  dataType: z.string(),
  isArray: z.boolean(),
  field: z.string().default(""),
});

const toNode = <N extends z.infer<typeof nodeFieldsZ>>({
  nodeId,
  dataType,
  ...rest
}: N) => ({
  ...rest,
  nodeID: nodeId,
  dataType: dataType === "" ? undefined : new DataType(dataType),
});

/** A node that a browse found under its parent. */
const nodeZ = nodeFieldsZ.transform(toNode);

export interface Node {
  /** The ID of the node, such as ns=2;s=Tank1. */
  nodeID: string;
  /** The display name of the node. */
  name: string;
  /** The OPC UA class of the node, such as Object or Variable. */
  nodeClass: string;
  /** The type of the values of the node. Undefined when no Synnax type holds them. */
  dataType?: DataType;
  /** Whether the value of the node is an array. */
  isArray: boolean;
  /**
   * The path to a member of the structure value of the node, or empty for the node
   * itself.
   */
  field: string;
}

export const browseResultZ = z
  .object({ channels: z.array(nodeZ), truncated: z.boolean().default(false) })
  .transform(({ channels, truncated }) => ({ nodes: channels, truncated }));

/** The children of a node. */
export interface BrowseResult {
  nodes: Node[];
  /** Whether the Driver stopped at a limit before it found every child. */
  truncated: boolean;
  /** Why the nodes leave out children or structure members of the parent. */
  warning?: string;
}

export interface BrowseParams {
  /** The ID of the node to browse. Defaults to the Objects folder of the server. */
  nodeID?: string;
  /** The member of the structure value of the node whose members to list. */
  field?: string;
  /** How long to wait for the Driver to answer. Defaults to 10 seconds. */
  timeout?: CrudeTimeSpan;
}

export const BROWSE_VARIABLES_COMMAND_TYPE = "browse_variables";

const variableZ = nodeFieldsZ.extend({ path: z.array(z.string()) }).transform(toNode);

/** A variable that a search found under a node. */
export interface Variable extends Node {
  /** The browse names of the nodes from the searched node to the variable. */
  path: string[];
}

export const browseVariablesResultZ = z
  .object({
    channels: z.array(variableZ),
    truncated: z.boolean().default(false),
    skipped: z.array(z.string()).default([]),
  })
  .transform(({ channels, truncated, skipped }) => ({
    variables: channels,
    truncated,
    skipped,
  }));

/** The variables under a node, at any depth. */
export interface BrowseVariablesResult {
  variables: Variable[];
  /** Whether the Driver stopped at a limit before it found every variable. */
  truncated: boolean;
  /** Why variables are missing, for each object that did not list all its nodes. */
  skipped: string[];
}

export interface BrowseVariablesParams {
  /** The ID of the node to search under. Defaults to the Objects folder. */
  nodeID?: string;
  /** How long to wait for the Driver to answer. Defaults to 30 seconds. */
  timeout?: CrudeTimeSpan;
}
