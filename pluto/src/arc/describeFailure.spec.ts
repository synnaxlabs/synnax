// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, ValidationError } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Arc } from "@/arc";

describe("Arc.describeFailure", () => {
  const refusal = (path: string[], message: string): PathError =>
    new PathError(path, new ValidationError(message));
  const USED = 'an Arc with this name already exists in the folder "interlocks"';

  it.each([
    { name: "a used name", path: ["name"], message: USED },
    { name: "a used name in a batch", path: ["requests", "1", "name"], message: USED },
    { name: "a used name in a list", path: ["0", "name"], message: USED },
  ])("should drop the path of $name", ({ path, message }) => {
    expect(Arc.toFailure(refusal(path, message)).message).toBe(
      'An Arc with this name already exists in the folder "interlocks"',
    );
  });

  it.each([
    'handle "pump" is already used in this folder',
    "Handle must hold only letters, digits, and underscores",
  ])("should drop the path of a refused handle: %s", (message) => {
    expect(Arc.toFailure(refusal(["requests", "1", "handle"], message)).message).toBe(
      message.replace(/^h/, "H"),
    );
  });

  it("should keep the file of each error of an import", () => {
    const e = new PathError(
      ["name"],
      new ValidationError('an Arc named "Press" already exists'),
      {
        prefix: "arc/press.json",
        others: [
          new ValidationError("arc/vent.json: no channel"),
          new PathError(["channels", "0"], new ValidationError("required"), {
            prefix: "logs/events.json",
          }),
        ],
      },
    );
    expect(Arc.toFailure(e).message).toBe(
      'arc/press.json: an Arc named "Press" already exists\n' +
        "arc/vent.json: no channel\n" +
        "logs/events.json: channels.0: required",
    );
  });

  it("should keep the case of a quoted name", () => {
    const message = '"math" is a standard module name';
    expect(Arc.toFailure(refusal(["name"], message)).message).toBe(message);
  });

  it("should keep a path that the reason needs", () => {
    const e = refusal(["name"], "required");
    expect(Arc.toFailure(e).message).toBe("Name: required");
  });

  it("should give an error with no path a capital", () => {
    const e = new ValidationError("two of the moved entries are named X");
    expect(Arc.toFailure(e).message).toBe("Two of the moved entries are named X");
  });

  it("should throw the converted error of a request", async () => {
    const e = refusal(["name"], "a folder with this name already exists");
    await expect(
      Arc.describeFailure(async () => await Promise.reject(e)),
    ).rejects.toMatchObject({ message: "A folder with this name already exists" });
  });

  it("should leave an error at a path as it is for a form", async () => {
    const e = refusal(["name"], USED);
    const request = async () => await Promise.reject(e);
    await expect(Arc.describeFailure(request, { keepPath: true })).rejects.toBe(e);
  });
});
