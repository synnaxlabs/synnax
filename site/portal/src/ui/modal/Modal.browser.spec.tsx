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

import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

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
    expect(await screen.findByText("Clerk is down")).toBeTruthy();
    expect(button.className).toContain("lyra--status-error");
  });
});

const schema = z.object({ name: z.string().min(1, "Enter a name") });

const path = deep.path<z.infer<typeof schema>>();

const Rename = ({ onSubmit }: { onSubmit: () => Promise<void> }): ReactElement => (
  <Modal.Form
    methods={Form.use({ values: { name: "" }, schema })}
    submit="Rename"
    onSubmit={onSubmit}
  >
    <Form.TextField path={path.name} label="Name" />
  </Modal.Form>
);

describe("Modal.Form", () => {
  afterEach(cleanup);

  it("should focus the first field with an error", async () => {
    const onSubmit = vi.fn(async () => {});
    render(
      <Modal.Frame name="License.Rename" visible>
        <Rename onSubmit={onSubmit} />
      </Modal.Frame>,
    );
    const submit = screen.getByRole("button", { name: /^Rename/ });
    submit.focus();
    fireEvent.click(submit);
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByLabelText(/^Name/)),
    );
    expect(onSubmit).not.toHaveBeenCalled();
  });
});
