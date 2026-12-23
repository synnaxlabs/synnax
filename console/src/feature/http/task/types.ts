// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, rack, type task } from "@synnaxlabs/client";
import * as z from "zod";

import { Task } from "@/platform/task";

export const PREFIX = rack.integrationZ.enum.http;

export const READ_TYPE = `${PREFIX}_read`;

export interface ReadEndpoint extends http.ReadEndpoint {}

const readConfigZ = http.readConfigZ;

/**
 * Refuses an enabled read endpoint that sends no request, and one that reads no
 * messages and writes no status code or header.
 */
const validateReads = ({ value, issues }: z.core.ParsePayload<ReadEndpoint[]>) =>
  value.forEach((ep, i) => {
    if (ep.disabled) return;
    const refuse = (field: keyof ReadEndpoint, message: string) =>
      issues.push({
        continue: true,
        code: "custom",
        input: value,
        message,
        path: [i, field],
      });
    if (ep.icd == null || ep.request == null)
      refuse("request", "A request is required");
    if (
      ep.messages.length === 0 &&
      ep.statusChannel == null &&
      ep.responseHeaders.length === 0
    )
      refuse("messages", "A message or a response channel is required");
  });

export const deployReadConfigZ = http.readConfigZ.extend({
  device: Task.deviceKeyZ,
  rate: z.number().positive("Rate must be positive"),
  endpoints: http.readEndpointZ.array().check(validateReads),
});

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: readConfigZ,
  statusData: Task.fieldErrorsZ.nullish(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;

export const WRITE_TYPE = `${PREFIX}_write`;

export interface WriteEndpoint extends http.WriteEndpoint {}

const writeConfigZ = http.writeConfigZ;

/** Refuses an enabled endpoint that sends no message. */
const validateMessages = ({
  value,
  issues,
}: z.core.ParsePayload<Pick<WriteEndpoint, "disabled" | "icd" | "message">[]>) =>
  value.forEach(({ disabled, icd, message }, i) => {
    if (disabled || (icd != null && message != null)) return;
    issues.push({
      continue: true,
      code: "custom",
      input: value,
      message: "A message is required",
      path: [i, "message"],
    });
  });

export const deployWriteConfigZ = writeConfigZ.extend({
  device: Task.deviceKeyZ,
  endpoints: http.writeEndpointZ.array().check(validateMessages),
});

export const WRITE_SCHEMAS = {
  type: z.literal(WRITE_TYPE),
  config: writeConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type WriteSchemas = typeof WRITE_SCHEMAS;
