// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { type Locator, page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Ranger } from "@/ranger";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Ranger.Select", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    const Synnax = await createAsyncSynnaxWrapper({ client });
    // The Pluto provider mounts the drag layer outside the Synnax provider.
    wrapper = ({ children }) => (
      <Haul.Provider>
        <Synnax>{children}</Synnax>
      </Haul.Provider>
    );
  });

  it("should say that the Core deleted the range, and offer to clear it", async () => {
    const rng = await client.ranges.create({
      name: `deleted-${id.create()}`,
      timeRange: TimeStamp.now().spanRange(TimeSpan.HOUR),
    });
    await client.ranges.delete(rng.key);
    const onChange = vi.fn();
    const c = await render(
      <Ranger.Select value={rng.key} onChange={onChange} allowNone />,
      { wrapper },
    );
    // The clear button takes the place of the icon while the pointer is over the field.
    await c.getByText("Deleted range").hover();
    await c.getByRole("button", { name: /^Clear/ }).click();
    expect(onChange.mock.lastCall?.[0]).toBeNull();
  });

  it("should fill the drag preview with the named color of the range", async () => {
    const named = await client.colors.create({
      name: `drag-${id.create()}`,
      light: "#123456",
    });
    // A range far in the future is never among the running ranges of other specs.
    const start = TimeStamp.now().add(TimeSpan.days(18250));
    const rng = await client.ranges.create({
      name: `drag-${id.create()}`,
      timeRange: { start, end: start.add(TimeSpan.hours(1)) },
      color: { type: "named", key: named.key },
    });
    onTestFinished(async () => {
      await client.ranges.delete(rng.key);
      await client.colors.delete(named.key);
    });
    const c = await render(<Ranger.Select value={rng.key} onChange={vi.fn()} />, {
      wrapper,
    });
    const source = c.getByRole("button", { name: new RegExp(rng.name) });
    await expect.element(source).toBeInTheDocument();
    // The named colors can load after the range, so each try starts a new drag.
    await expect
      .poll(() => {
        // A browser builds a drag event with no DataTransfer unless one is given.
        const dataTransfer = new DataTransfer();
        fireEvent.dragStart(source.element(), { dataTransfer });
        const tile = document.querySelector<HTMLElement>(".lyra-haul-preview__tile");
        const background = tile?.style.background;
        fireEvent.dragEnd(source.element(), { dataTransfer });
        return background;
      })
      .toBe("rgb(18, 52, 86)");
  });

  it("should pick a range on a click on its labels", async () => {
    const label = await client.labels.create({
      name: id.create(),
      color: { type: "fixed", value: "#3774D0" },
    });
    const rng = await client.ranges.create({
      name: `labeled-${id.create()}`,
      timeRange: TimeStamp.now().spanRange(TimeSpan.HOUR),
    });
    await client.ranges.editLabels(rng.key, { added: [label.key] });
    const { innerWidth, innerHeight } = window;
    onTestFinished(async () => {
      await page.viewport(innerWidth, innerHeight);
      await client.ranges.delete(rng.key);
      await client.labels.delete(label.key);
    });
    const onChange = vi.fn();
    const Wrapper = wrapper;
    await page.viewport(1000, 600);
    const c = await renderThemed(
      <Wrapper>
        <Ranger.Select value={undefined} onChange={onChange} />
      </Wrapper>,
    );
    await c.getByRole("button").click();
    await c.getByPlaceholder("Search ranges...").fill(rng.name);
    await c
      .getByRole("option", { name: new RegExp(rng.name) })
      .getByText(label.name)
      .click();
    expect(onChange.mock.lastCall?.[0]).toBe(rng.key);
  });

  it("should fold the labels, then cut the name, and never cut the time", async () => {
    const labels = await client.labels.create(
      ["#3774D0", "#22A06B"].map((value) => ({
        name: id.create(),
        color: { type: "fixed" as const, value },
      })),
    );
    const start = new TimeStamp(new Date(2020, 11, 30, 18));
    const rng = await client.ranges.create({
      name: `soak-${id.create()}-tank`,
      timeRange: { start, end: start.add(TimeSpan.days(2)) },
    });
    await client.ranges.editLabels(rng.key, { added: labels.map(({ key }) => key) });
    const { innerWidth, innerHeight } = window;
    onTestFinished(async () => {
      await page.viewport(innerWidth, innerHeight);
      await client.ranges.delete(rng.key);
      await client.labels.delete(labels.map(({ key }) => key));
    });
    const Wrapper = wrapper;
    await page.viewport(1000, 600);
    const c = await renderThemed(
      <Wrapper>
        <Ranger.Select value={rng.key} onChange={vi.fn()} />
      </Wrapper>,
    );
    await c.getByRole("button", { name: new RegExp(rng.name) }).click();
    await c.getByPlaceholder("Search ranges...").fill(rng.name);
    const option = c.getByRole("option", { name: new RegExp(rng.name) });
    const name = option.getByText(rng.name);
    const time = option.getByText(/^Dec 30, 2020 18:00:00/);
    const boxOf = (l: Locator): DOMRect => l.element().getBoundingClientRect();
    // The part of the name in view: its segment fades out the rest.
    const nameBox = (): DOMRect => {
      const segment = name.element().closest(".lyra-breadcrumb__segment");
      if (segment == null) throw new Error("the name has no segment");
      return segment.getBoundingClientRect();
    };
    const shown = (): number =>
      labels.filter((l) => option.getByText(l.name).element().checkVisibility()).length;
    const settled = async (labelsShown: number): Promise<void> => {
      await expect.poll(shown).toBe(labelsShown);
      expect(nameBox().right).toBeLessThan(boxOf(time).left);
      expect(boxOf(time).right).toBeLessThan(boxOf(option).right);
    };

    await expect.element(option.getByText(labels[1].name)).toBeInTheDocument();
    await settled(2);
    const [fullName, fullTime] = [nameBox(), boxOf(time)];

    await page.viewport(620, 600);
    await settled(0);
    const count = option.element().querySelector("[data-count='2']");
    expect(boxOf(time).left - (count?.getBoundingClientRect().right ?? 0)).toBeLessThan(
      boxOf(time).height * 2,
    );
    expect(nameBox().width).toBeCloseTo(fullName.width);
    expect(boxOf(time).width).toBeCloseTo(fullTime.width);

    await page.viewport(420, 600);
    await expect.poll(() => nameBox().width).toBeLessThan(fullName.width - 1);
    await settled(0);
    expect(nameBox().width).toBeGreaterThan(0);
    expect(boxOf(time).width).toBeCloseTo(fullTime.width);
    expect(boxOf(time).height).toBeCloseTo(fullTime.height);
  });
});
