// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, imex, project, schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { useDispatch } from "react-redux";

import { Import } from "@/platform/import";
import { Panel } from "@/platform/panel";
import type { Selector } from "@/platform/selector";
import { Session } from "@/session";

interface Example {
  /** type identifies the example's button in the selector. */
  type: string;
  title: string;
  /** load returns the text of the example's schematic file. */
  load: () => Promise<string>;
}

// Each file is a schematic as an export writes it. The files load only when picked.
const EXAMPLES: Example[] = [
  {
    type: "schematic_example_dilution_refrigerator",
    title: "Dilution refrigerator",
    load: async () =>
      (await import("@/feature/schematic/example/dilutionRefrigerator.json?raw"))
        .default,
  },
  {
    type: "schematic_example_engine_stand",
    title: "Engine stand",
    load: async () =>
      (await import("@/feature/schematic/example/engineStand.json?raw")).default,
  },
  {
    type: "schematic_example_vehicle",
    title: "Vehicle",
    load: async () =>
      (await import("@/feature/schematic/example/vehicle.json?raw")).default,
  },
];

const useVisible = (): boolean => {
  const canCreate = Access.useCreateGranted(schematic.TYPE_RESOURCE_ID);
  const canImport = Import.useCanImport();
  return canCreate && canImport;
};

const encoder = new TextEncoder();

const createSelectable = ({ type, title, load }: Example): Selector.Selectable => {
  // A pick imports a copy of the example into the active project, through the same
  // route and checks as a file the user imports, and opens it in view mode.
  const useCopy = ({ tabKey }: Selector.OnSelectParams = {}): (() => void) => {
    const client = Synnax.use();
    const getActiveProject = Session.Project.useGetSelected();
    const openTab = Panel.useOpenTab();
    const dispatch = useDispatch();
    const handleError = Status.useErrorHandler();
    return () =>
      handleError(
        async () => {
          if (client == null) throw new DisconnectedError();
          const id = await client.imex.import(encoder.encode(await load()), {
            ...imex.JSON_OPTIONS,
            filename: `${title}.json`,
            parent: project.resourceID(getActiveProject()),
          });
          dispatch(Session.Schematic.create({ key: id.key, editable: false }));
          openTab({ variant: "resource", resource: id, key: tabKey });
        },
        { name: title, message: "Failed to copy example" },
      );
  };
  return {
    type,
    title,
    icon: <Icon.Schematic />,
    useOnSelect: useCopy,
    useVisible,
  };
};

/** The example schematics, as a group of buttons that each copy one. */
export const SECTION: Selector.Section = {
  key: "examples",
  title: "Examples",
  groups: [
    {
      key: "schematic",
      title: "Schematic",
      icon: <Icon.Schematic />,
      selectables: EXAMPLES.map(createSelectable),
    },
  ],
};
