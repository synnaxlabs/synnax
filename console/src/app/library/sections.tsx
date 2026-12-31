// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { LABELS_SECTION } from "@/app/library/tab";
import {
  useColorsVisible,
  useEnumerationsVisible,
  useICDsVisible,
  useLabelsVisible,
  useScalesVisible,
  useTextStylesVisible,
} from "@/app/library/visible";
import { Color } from "@/feature/color";
import { Enumeration } from "@/feature/enumeration";
import { ICD } from "@/feature/icd";
import { Label } from "@/feature/label";
import { Scale } from "@/feature/scale";
import { Text } from "@/feature/text";
import type { Page } from "@/platform/page";
import { Scale as PlatformScale } from "@/platform/scale";
import { Session } from "@/session";

const Scales = (): ReactElement => {
  const dispatch = Session.useDispatch();
  return (
    <Scale.Settings
      selected={Session.Nav.useSelectItem("library")}
      onShowSelected={() =>
        dispatch(
          Session.Nav.selectSection({
            page: "library",
            section: PlatformScale.LIBRARY_SECTION,
          }),
        )
      }
    />
  );
};

export const GROUPS: Page.Group[] = [
  {
    key: "core",
    name: "Core",
    sections: [
      {
        key: LABELS_SECTION,
        name: "Labels",
        icon: <Icon.Label />,
        Content: Label.Settings,
        useVisible: useLabelsVisible,
      },
      {
        key: "colors",
        name: "Colors",
        icon: <Icon.Swatches />,
        Content: Color.Settings,
        useVisible: useColorsVisible,
      },
      {
        key: "text-styles",
        name: "Text styles",
        icon: <Icon.TextStyle />,
        Content: Text.Settings,
        useVisible: useTextStylesVisible,
      },
      {
        key: "enumerations",
        name: "Enumerations",
        icon: <Icon.Enumeration />,
        Content: Enumeration.Settings,
        useVisible: useEnumerationsVisible,
      },
      {
        key: PlatformScale.LIBRARY_SECTION,
        name: "Scales",
        icon: <Icon.Scale />,
        Content: Scales,
        useVisible: useScalesVisible,
      },
      {
        key: "icds",
        name: "ICDs",
        icon: <Icon.Library />,
        Content: ICD.Settings,
        useVisible: useICDsVisible,
      },
    ],
  },
];
