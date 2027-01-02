// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";
import "@/styles/portal.css";

import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Modal } from "@/ui/modal";

describe("Modal.Confirm", () => {
  afterEach(cleanup);

  it("should drop its red fill while it runs, then show why it failed", async () => {
    const run = Promise.withResolvers<void>();
    render(
      <Modal.Frame name="Revoke" visible>
        <Modal.Confirm
          question="Revoke this license?"
          confirm="Revoke"
          delay={0}
          onConfirm={async () => await run.promise}
        >
          Its machines stop.
        </Modal.Confirm>
      </Modal.Frame>,
    );
    const button = screen.getByRole("button", { name: "Revoke" });
    expect(button.className).toContain("lyra--status-error");
    fireEvent.click(button);
    await waitFor(() => expect(button.className).not.toContain("lyra--status-error"));
    run.reject(new Error("Clerk is down"));
    expect((await screen.findByRole("alert")).textContent).toBe("Clerk is down");
    expect(button.className).toContain("lyra--status-error");
  });
});
