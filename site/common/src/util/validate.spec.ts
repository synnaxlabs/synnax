// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";

import { validate } from "./validate";

const field = (id: string, invalid: boolean): string =>
  `<input id="${id}" aria-invalid="${invalid}">`;

describe("validate", () => {
  afterEach(() => document.body.replaceChildren());

  it("should focus the first field with an error", () => {
    const form = {
      validate: () => {
        document.body.innerHTML =
          field("name", false) + field("email", true) + field("message", true);
        return false;
      },
    };
    expect(validate(form)).toBe(false);
    expect(document.activeElement?.id).toBe("email");
  });

  it("should leave the focus alone when the form is valid", () => {
    document.body.innerHTML = field("name", false) + field("email", true);
    document.querySelector<HTMLElement>("#name")!.focus();
    expect(validate({ validate: vi.fn(() => true) })).toBe(true);
    expect(document.activeElement?.id).toBe("name");
  });
});
