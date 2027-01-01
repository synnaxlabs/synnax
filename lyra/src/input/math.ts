// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors } from "@synnaxlabs/x";

// Users type the Greek capital omega or the ohm sign, which look the same.
const OHM = "Ω";
const OHM_SIGN = "Ω";
const OHMS = [OHM, OHM_SIGN];

// mathjs has no Ω, so a private instance adds it with SI prefixes such as kΩ. The
// shared mathjs instance stays as it is.
const createMath = async () => {
  const { all, create, Unit } = await import("mathjs");
  if (all == null) throw new Error("mathjs exports no functions");
  const math = create(all);
  math.Unit.isValidAlpha = (c) => OHMS.includes(c) || Unit.isValidAlpha(c);
  math.createUnit(OHM, { definition: "1 ohm", prefixes: "short", aliases: [OHM_SIGN] });
  return math;
};

type MathJS = Awaited<ReturnType<typeof createMath>>;

// mathjs is heavy and only an expression or a unit needs it, so it loads on demand.
let loading: Promise<MathJS> | null = null;

/** Loads the mathjs instance of the number inputs, once. */
export const loadMath = (): Promise<MathJS> => {
  loading ??= createMath().catch((err: unknown) => {
    loading = null;
    throw errors.fromUnknown(err);
  });
  return loading;
};
