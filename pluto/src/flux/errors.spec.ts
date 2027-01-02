// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  NotFoundError,
  PathError,
  ValidationError,
} from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Flux } from "@/flux";

describe("refusalText", () => {
  it.each([
    ["localAddress", "must be an IP address", "Local address must be an IP address"],
    ["data_type", "must be unique", "Data type must be unique"],
    ["name", "'a b' has invalid characters", "Name 'a b' has invalid characters"],
    ["name", "a channel named x already exists", "A channel named x already exists"],
    ["name", "an index keeps its name", "An index keeps its name"],
    ["name", "the name is reserved", "The name is reserved"],
  ])("should show %s with %s", (field, message, expected) => {
    expect(Flux.refusalText(field, message)).toBe(expected);
  });
});

describe("refusalOf", () => {
  const refuse = (path: string[]): PathError =>
    new PathError(path, new ValidationError("must be unique"));

  it.each([
    ["a field", ["name"], { field: "name", message: "Name must be unique" }],
    [
      "a field of the first record of a list",
      ["0", "data_type"],
      { field: "dataType", message: "Data type must be unique" },
    ],
  ])("should return the refusal of %s", (_, path, expected) => {
    expect(Flux.refusalOf(refuse(path))).toEqual(expected);
  });

  it.each([
    ["a nested field", refuse(["config", "port"])],
    ["an error with no path", new ValidationError("must be unique")],
  ])("should return undefined for %s", (_, error) => {
    expect(Flux.refusalOf(error)).toBeUndefined();
  });
});

describe("isDeleted", () => {
  it.each([
    ["the Core holds no record", new NotFoundError("no range"), true],
    ["the user cannot read it", new AccessDeniedError("no access"), false],
  ])("should tell whether %s", (_, cause, expected) => {
    const error = new Error("Failed to retrieve range", { cause });
    expect(Flux.isDeleted(Flux.errorResult("retrieve range", error))).toBe(expected);
  });

  it("should hold for a record that another user just deleted", () => {
    const error = new Flux.DeletedError("Stand was deleted", { name: "Stand" });
    expect(Flux.isDeleted(Flux.errorResult("retrieve range", error))).toBe(true);
  });

  it("should not hold for a query that loads", () => {
    expect(Flux.isDeleted(Flux.loadingResult("retrieving range"))).toBe(false);
  });
});
