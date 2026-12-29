// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { filter } from "@synnaxlabs/x";
import type { z } from "zod";

/**
 * @returns the schema of {@link filter.requestInputZ} for request, with the filter
 * fields that fields builds from the members of request but where.
 */
export const requestInputZ = <
  Shape extends z.ZodRawShape & { where: z.ZodType },
  FieldsOut,
  FieldsIn,
>(
  request: z.ZodObject<Shape>,
  fields: (members: Omit<Shape, "where">) => z.ZodType<FieldsOut, FieldsIn>,
) => {
  const { where: _, ...members } = request.shape;
  return filter.requestInputZ(request, fields(members));
};
