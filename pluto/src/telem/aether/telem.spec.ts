// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { zod } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { telem } from "@/telem/aether";

class InvalidPropsSource extends telem.AbstractSource<z.ZodNumber> {
  schema = z.number();
  async value(): Promise<number> {
    return this.props;
  }
}

describe("telem", () => {
  it("throws a ParseError when props fail their schema", () => {
    const source = new InvalidPropsSource("nan");
    expect(() => source.props).toThrow(zod.ParseError);
  });
});
