// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";
import { IMMERSION_COIL, sized } from "@/schematic/node/exchangers/drawing";

const { px } = Sketch;

/** DEFINITIONS holds each heat exchanger by its name. An exchanger that drew before
 * this family keeps the box it had. The plate exchanger flanges its own ports. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  heat_exchanger_general: {
    name: "General",
    label: "General heat exchanger",
    ...sized("general", { width: px(66), height: px(66) }),
  },
  heat_exchanger_m: {
    name: "U tube",
    label: "U tube heat exchanger",
    ...sized("uTube", { width: px(66), height: px(66) }),
  },
  heat_exchanger_straight_tube: {
    name: "Fixed tube sheet",
    label: "Fixed tube sheet heat exchanger",
    ...sized("fixedTubeSheet", { width: px(199), height: px(48) }),
  },
  heat_exchanger_floating_head: {
    name: "Floating head",
    label: "Floating head heat exchanger",
    ...sized("floatingHead"),
  },
  heat_exchanger_kettle: { name: "Kettle reboiler", ...sized("kettle") },
  heat_exchanger_plate: {
    name: "Plate and frame",
    label: "Plate heat exchanger",
    ...sized("plates"),
    ownEnds: true,
  },
  heat_exchanger_plate_fin: {
    name: "Plate fin",
    label: "Plate fin heat exchanger",
    ...sized("plateFin"),
  },
  heat_exchanger_spiral: {
    name: "Spiral",
    label: "Spiral heat exchanger",
    ...sized("spiral"),
  },
  heat_exchanger_coil: {
    name: "Coil in a bath",
    label: "Coil heat exchanger",
    ...sized("bath"),
  },
  immersion_coil: { name: "Immersion coil", ...IMMERSION_COIL },
  heat_exchanger_jacketed: { name: "Jacketed vessel", ...sized("jacketed") },
  heat_exchanger_pipe_in_pipe: {
    name: "Pipe in pipe",
    label: "Pipe in pipe heat exchanger",
    ...sized("pipeInPipe"),
  },
  heat_exchanger_air_cooled: { name: "Air cooler", ...sized("airCooled") },
  heat_exchanger_ambient_vaporizer: {
    name: "Ambient vaporizer",
    ...sized("vaporizer"),
  },
};
