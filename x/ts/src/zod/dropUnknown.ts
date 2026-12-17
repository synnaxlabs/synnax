// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

/** DropUnknown is the schema that dropUnknown returns for the enum schema E. */
export type DropUnknown<E extends z.ZodEnum> = z.ZodPipe<
  z.ZodArray<z.ZodString>,
  z.ZodTransform<Array<z.output<E>>, string[]>
>;

/**
 * @returns a schema of a list of the members of the enum schema. A parse drops each
 * string that no member has, so a newer writer can add a member that this reader does
 * not know.
 */
export const dropUnknown = <E extends z.ZodEnum>(schema: E): DropUnknown<E> =>
  z.array(z.string()).transform((items) =>
    items.flatMap((item) => {
      const parsed = schema.safeParse(item);
      return parsed.success ? [parsed.data] : [];
    }),
  );
