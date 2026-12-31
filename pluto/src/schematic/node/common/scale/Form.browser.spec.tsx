// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Scale } from "@/schematic/node/general/scale";
import { Tank } from "@/schematic/node/vessels/tank";
import { createAsyncSynnaxWrapper, renderFormSuspended } from "@/testutil";

const path = deep.path<schematic.ScaleNodeConfig>();

describe("Scale.TelemForm", () => {
  const client = createTestClient();

  it.each([
    { variant: "scale", Form: Scale.spec.Form },
    { variant: "tank", Form: Tank.spec.Form },
  ] as const)(
    "should convert the range of a $variant to the unit that a person picks",
    async ({ variant, Form }) => {
      const { key: channel } = await client.channels.create({
        name: `scale_form_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
        unit: "psi",
      });
      const form = await renderFormSuspended(
        <Form />,
        schematic.nodeConfigZ.parse({
          variant,
          channel,
          bounds: { lower: 0, upper: 100 },
        }),
        schematic.nodeConfigZ,
        await createAsyncSynnaxWrapper({ client }),
      );
      const tab = form.queryByRole("tab", { name: "Fill" });
      if (tab != null) fireEvent.click(tab);
      fireEvent.click(await form.findByRole("button", { name: /^Unit / }));
      fireEvent.click(await form.findByRole("option", { name: /^kPa/ }));
      await waitFor(() => expect(form.value(path.units)).toBe("kPa"));
      const { lower, upper } = schematic.scaleNodeConfigZ.shape.bounds.parse(
        form.value(path.bounds),
      );
      expect(lower).toBe(0);
      expect(upper).toBeCloseTo(689.476, 3);
    },
  );
});
