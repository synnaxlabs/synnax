// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, location } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Orientation } from "@/schematic/node/common/orientation";
import { renderForm } from "@/testutil";

const schema = z.object({ orientation: location.outerZ });
const path = deep.path<z.infer<typeof schema>>();

describe("Orientation.Field", () => {
  it.each([
    ["Left", "left"],
    ["Top", "top"],
    ["Right", "right"],
    ["Bottom", "bottom"],
  ] as const)(
    "should store the orientation that the %s arrow picks",
    (name, picked) => {
      const orientation = picked === "top" ? "left" : "top";
      const { getByRole, value } = renderForm(
        <Orientation.Field path={path.orientation} />,
        { orientation },
        schema,
      );
      fireEvent.click(getByRole("button", { name }));
      expect(value(path.orientation)).toBe(picked);
    },
  );
});
