// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { Control } from "@/telem/control";
import {
  createControl,
  type TestControl,
  TestProvider,
} from "@/telem/control/parts/testutil";
import { render } from "@/testutil";

describe("Control.Menu.ToggleItem", () => {
  let control: TestControl;
  beforeEach(() => {
    control = createControl();
  });

  const renderItem = (item: ReactElement, disabled = false) =>
    render(<TestProvider disabled={disabled}>{item}</TestProvider>, {
      synnax: { props: null },
      registry: control.registry,
    });

  it("should offer control once a part of the view sends commands", async () => {
    const c = renderItem(<Control.Menu.ToggleItem />);
    await control.need();
    expect(c.queryByRole("menuitem")).toBeNull();
    await control.need(1);
    expect(c.getByRole("menuitem").textContent).toContain("Take control");
    expect(c.getByRole("menuitem").getAttribute("aria-disabled")).toBeNull();
  });

  it("should still return control after the last part that sends commands goes", async () => {
    const c = renderItem(<Control.Menu.ToggleItem />);
    await control.need(1);
    await control.setStatus("acquired");
    await control.need();
    expect(c.getByRole("menuitem").textContent).toContain("Return control");
    await control.setStatus("released");
    expect(c.queryByRole("menuitem")).toBeNull();
  });

  it("should still offer control while the controller is disabled", async () => {
    const c = renderItem(<Control.Menu.ToggleItem />, true);
    await control.need(1);
    expect(c.getByRole("menuitem").textContent).toContain("Take control");
    expect(c.getByRole("menuitem").getAttribute("aria-disabled")).toBeNull();
  });

  it("should bar control when the caller disables it", async () => {
    const c = renderItem(<Control.Menu.ToggleItem disabled />);
    await control.need(1);
    expect(c.getByRole("menuitem").getAttribute("aria-disabled")).toEqual("true");
  });

  it("should render nothing outside a controller", () => {
    const c = render(<Control.Menu.ToggleItem />, {
      synnax: { props: null },
      registry: control.registry,
    });
    expect(c.queryByRole("menuitem")).toBeNull();
  });
});
