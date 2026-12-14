// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack } from "@synnaxlabs/client";

import { http, zod } from "@synnaxlabs/x";
import type { z } from "zod";

export const MAKE = "http";

/** The name a rack lists in its integrations when its Driver runs this one. */
export const INTEGRATION_KEY = rack.integrationZ.enum.http;

export const headersZ = http.headerZ.array().check(
  zod.uniqueBy<http.Header, "name">(
    "name",
    (name) => `Duplicate header "${name}"`,
    ({ name }) => name === "",
  ),
);

export const queryParamsZ = http.queryParamZ.array().check(
  zod.uniqueBy<http.QueryParam, "parameter">(
    "parameter",
    (parameter) => `Duplicate query parameter "${parameter}"`,
    ({ parameter }) => parameter === "",
  ),
);

/**
 * Adds an issue to payload at the value of each header in headers that has none, as the
 * Driver refuses one. path leads from the value of payload to headers.
 */
export const validateHeaders = (
  payload: z.core.ParsePayload,
  headers: http.Header[],
  path: PropertyKey[] = [],
) =>
  headers.forEach(({ value }, i) => {
    if (value === "")
      payload.issues.push({
        continue: true,
        code: "custom",
        input: payload.value,
        message: "Value is required",
        path: [...path, i, "value"],
      });
  });
