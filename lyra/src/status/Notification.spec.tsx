// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";
import { fireEvent, render, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Button } from "@/button";
import { Icon } from "@/icon";
import { Status } from "@/status";

const mockSilence = vi.fn();

describe("Notification Component", () => {
  const notificationProps: Status.NotificationProps = {
    status: {
      key: "test-key",
      name: "test-name",
      time: TimeStamp.now(),
      count: 1,
      message: "Test notification message",
      description: "Test notification description",
      variant: "info",
    },
    silence: mockSilence,
    actions: [
      <Button.Button key="action1">Action 1</Button.Button>,
      { key: "action2", children: "Action 2" },
    ],
  };

  it("renders notification message and description", () => {
    const c = render(<Status.Notification {...notificationProps} />);

    expect(c.getByText("Test notification message")).toBeTruthy();
    expect(c.getByText("Test notification description")).toBeTruthy();
  });

  describe("description", () => {
    const renderDescription = (description: string): HTMLElement => {
      const c = render(
        <Status.Notification
          {...notificationProps}
          status={{ ...notificationProps.status, description }}
        />,
      );
      const el = c.container.querySelector<HTMLElement>(
        ".lyra-notification__description",
      );
      if (el == null) throw new Error("no description");
      return el;
    };

    it("should render each span in backticks as code", () => {
      const el = renderDescription("Run `synnax update 1.6.0` on `/opt/synnax`.");
      const codes = Array.from(el.querySelectorAll("code"));
      expect(codes.map((c) => c.textContent)).toEqual([
        "synnax update 1.6.0",
        "/opt/synnax",
      ]);
      expect(codes.every((c) => c.classList.contains("lyra-text__code"))).toBe(true);
      expect(el.textContent).toBe("Run synnax update 1.6.0 on /opt/synnax.");
    });

    it("should render code at the start and the end of the description", () => {
      const el = renderDescription("`a` and `b`");
      expect(el.querySelectorAll("code")).toHaveLength(2);
      expect(el.textContent).toBe("a and b");
    });

    it("should render a description with no code as plain text", () => {
      const el = renderDescription("Free some space.");
      expect(el.querySelector("code")).toBeNull();
      expect(el.textContent).toBe("Free some space.");
    });

    it("should keep a lone backtick as text", () => {
      const el = renderDescription("Press ` to open the console.");
      expect(el.querySelector("code")).toBeNull();
      expect(el.textContent).toBe("Press ` to open the console.");
    });

    it("should keep an empty pair of backticks as text", () => {
      const el = renderDescription("Use `` here.");
      expect(el.querySelector("code")).toBeNull();
      expect(el.textContent).toBe("Use `` here.");
    });

    it("should not render code across lines", () => {
      const el = renderDescription("Line `one\ntwo` ends.");
      expect(el.querySelector("code")).toBeNull();
    });

    it("should keep the backticks in the copied text", () => {
      expect(
        Status.toString({
          ...notificationProps.status,
          description: "Run `synnax start`.",
        }),
      ).toContain("Run `synnax start`.");
    });
  });

  it("omits the description entirely when the status carries an empty one", () => {
    const c = render(
      <Status.Notification
        {...notificationProps}
        status={{ ...notificationProps.status, description: "" }}
      />,
    );

    expect(c.container.querySelector(".lyra-notification__description")).toBeNull();
  });

  it("omits the name entirely when the status carries an empty one", () => {
    const c = render(
      <Status.Notification
        {...notificationProps}
        status={{ ...notificationProps.status, name: "" }}
      />,
    );

    expect(c.container.querySelector(".lyra-notification__name")).toBeNull();
  });

  it("renders a custom icon tinted with the variant color as the indicator", () => {
    const c = render(
      <Status.Notification
        {...notificationProps}
        status={{ ...notificationProps.status, variant: "error" }}
        icon={<Icon.Device />}
      />,
    );

    expect(c.container.querySelector(".lyra-icon--status-concentric")).toBeNull();
    const icon = c.container.querySelector<SVGElement>(".lyra-notification__indicator");
    expect(icon?.classList.contains("lyra-icon--device")).toBe(true);
    expect(icon?.style.color).toBe("var(--pluto-error-z)");
  });

  it("keeps the loading spinner even when a custom icon is given", () => {
    const c = render(
      <Status.Notification
        {...notificationProps}
        status={{ ...notificationProps.status, variant: "loading" }}
        icon={<Icon.Device />}
      />,
    );

    const icon = c.container.querySelector(".lyra-notification__indicator");
    expect(icon?.classList.contains("lyra-icon--loading")).toBe(true);
  });

  it("calls silence function when close button is clicked", () => {
    const c = render(<Status.Notification {...notificationProps} />);

    const closeButton = c.getByRole("button", { name: "Silence" });
    fireEvent.click(closeButton);

    expect(mockSilence).toHaveBeenCalledWith("test-key");
  });

  it("renders action buttons correctly", () => {
    const c = render(<Status.Notification {...notificationProps} />);

    expect(c.getByText("Action 1")).toBeTruthy();
    expect(c.getByText("Action 2")).toBeTruthy();
  });

  it("should copy diagnostics to clipboard when copy button is clicked", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText } });
    const c = render(<Status.Notification {...notificationProps} />);
    const copyButton = c.getByRole("button", { name: "Copy diagnostics" });
    fireEvent.click(copyButton);
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(Status.toString(notificationProps.status)),
    );
  });
});
