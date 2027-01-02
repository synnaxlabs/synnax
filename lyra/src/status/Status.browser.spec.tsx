// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";
import type { CSSProperties } from "react";
import { assert, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { CSS } from "@/css";
import { Status } from "@/status";
import { computed, renderThemed, resolve, withMotion } from "@/styletest";

const MESSAGE = "Failed to start the task because the device did not answer in time";

const renderNotification = async (
  description = "Check the device connection.",
): Promise<Element> => {
  const { getByRole } = await renderThemed(
    <Status.Notification
      status={{
        key: "status",
        name: "Task",
        time: TimeStamp.now(),
        count: 1,
        message: MESSAGE,
        description,
        variant: "error",
      }}
      silence={() => {}}
    />,
  );
  return getByRole("status").element();
};

describe("Status", () => {
  it.each([
    ["error", "--pluto-error-z"],
    ["warning", "--pluto-warning-z"],
    ["success", "--pluto-primary-z"],
    ["disabled", "--pluto-text-disabled"],
  ] as const)("should color %s text with its variant token", async (variant, token) => {
    const { getByText } = await renderThemed(
      <Status.Summary variant={variant} message="Message" hideIcon />,
    );
    expect(computed(getByText("Message").element(), "color")).toBe(
      resolve(`var(${token})`),
    );
  });

  describe("summary with a description", () => {
    const DESCRIPTION =
      "Line plots need a GPU to render. Run the Console on a machine with a GPU. ".repeat(
        3,
      );

    const renderSummary = async (
      center?: boolean,
      text: string = DESCRIPTION,
      style?: CSSProperties,
    ) => {
      const { getByText } = await renderThemed(
        <div style={{ width: "1200px", height: "400px", display: "flex", ...style }}>
          <Status.Summary
            variant="error"
            message="GPU required"
            description={text}
            center={center}
          />
        </div>,
      );
      const description = getByText(text.trim()).element();
      const box = description.parentElement!.getBoundingClientRect();
      return { description, box, rect: description.getBoundingClientRect() };
    };

    it("should center a long description as a left-aligned block of 80rem", async () => {
      const { description, box, rect } = await renderSummary();
      expect(computed(description, "text-align")).toBe("left");
      expect(rect.width).toBe(Number.parseFloat(resolve("80rem", "width")));
      expect(rect.left - box.left).toBeCloseTo(box.right - rect.right, 0);
    });

    it("should center a description of one line", async () => {
      const { box, rect } = await renderSummary(undefined, "Run on a GPU.");
      expect(rect.width).toBeLessThan(box.width / 2);
      expect(rect.left - box.left).toBeCloseTo(box.right - rect.right, 0);
    });

    it("should hold a wrapped description off the edges of a narrow box", async () => {
      const { box, rect } = await renderSummary(undefined, DESCRIPTION, {
        width: "240px",
      });
      const inset = Number.parseFloat(resolve("1.5rem", "width"));
      expect(rect.left - box.left).toBeCloseTo(inset, 0);
      expect(box.right - rect.right).toBeCloseTo(inset, 0);
    });

    it("should add no space in a container that clears the inset", async () => {
      const { box, rect } = await renderSummary(undefined, DESCRIPTION, {
        width: "240px",
        "--pluto-status-inset": "0rem",
      } as CSSProperties);
      expect(rect.left).toBeCloseTo(box.left, 0);
      expect(rect.right).toBeCloseTo(box.right, 0);
    });

    it("should start the description at the left edge when not centered", async () => {
      const { description, box, rect } = await renderSummary(false);
      expect(computed(description, "text-align")).toBe("start");
      expect(rect.left).toBe(box.left);
    });
  });

  describe("notification", () => {
    it("should float on the lift shadow with a border", async () => {
      const card = await renderNotification();
      expect(computed(card, "box-shadow")).toBe(
        resolve("var(--pluto-shadow-lift)", "box-shadow"),
      );
      expect(computed(card, "border-top-color")).toBe(resolve("var(--pluto-gray-l6)"));
    });

    it("should wrap a long message inside the card", async () => {
      const card = await renderNotification();
      const message = card.querySelector(`.${CSS.BE("notification", "message")}`)!;
      expect(message.getBoundingClientRect().right).toBeLessThanOrEqual(
        card.getBoundingClientRect().right,
      );
    });

    it("should set code in a description inline with the words around it", async () => {
      const card = await renderNotification("Run `synnax start` again.");
      const description = card.querySelector(
        `.${CSS.BE("notification", "description")}`,
      )!;
      const code = description.querySelector("code")!;
      const lineHeight = Number.parseFloat(computed(description, "line-height"));
      expect(description.getBoundingClientRect().height).toBeCloseTo(lineHeight, 0);
      expect(code.getBoundingClientRect().left).toBeGreaterThan(
        description.getBoundingClientRect().left,
      );
      expect(computed(code.firstElementChild!, "font-family")).toBe(
        resolve("var(--pluto-code-font-family)", "font-family"),
      );
    });

    it("should start a new line at each line break of a description", async () => {
      const card = await renderNotification("Left out:\n`logs/a.json`\nlogs/b.json");
      const description = card.querySelector(
        `.${CSS.BE("notification", "description")}`,
      )!;
      const lineHeight = Number.parseFloat(computed(description, "line-height"));
      expect(description.getBoundingClientRect().height).toBeCloseTo(3 * lineHeight, 0);
    });

    it("should swap its time for its controls on hover", async () => {
      const card = await renderNotification();
      const stamp = card.querySelector(`.${CSS.BE("notification", "stamp")}`)!;
      const controls = card.querySelector(`.${CSS.BE("notification", "controls")}`)!;
      expect(computed(stamp, "opacity")).toBe("1");
      expect(computed(controls, "opacity")).toBe("0");
      await userEvent.hover(card);
      expect(computed(stamp, "opacity")).toBe("0");
      expect(computed(controls, "opacity")).toBe("1");
    });
  });

  it("should play its entrance once, not each time a parent shows it again", async () => {
    const card = await renderNotification();
    card.dispatchEvent(new AnimationEvent("animationend", { bubbles: true }));
    const host = card.parentElement;
    assert(host != null);
    await expect.poll(() => card.className).not.toContain(CSS.M("entering"));
    const replays = withMotion(() => {
      host.style.display = "none";
      host.getBoundingClientRect();
      host.style.display = "";
      host.getBoundingClientRect();
      return card.getAnimations().length;
    });
    expect(replays).toBe(0);
  });
});
