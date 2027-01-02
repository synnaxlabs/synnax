// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { canDisable, type CanDisabledProps } from "@synnaxlabs/lyra/util";
import type { PropsWithChildren, ReactElement } from "react";

import { Aether } from "@/aether";
import { Alamos } from "@/alamos";
import { Arc } from "@/arc";
import { Code } from "@/code";
import { Color } from "@/color";
import DefaultWorkerURL from "@/pluto/defaultWorker.ts?url";
import { Custom } from "@/schematic/node/common/custom";
import { Placement } from "@/schematic/placement";
import { Status } from "@/status";
import { Synnax } from "@/synnax";
import { Telem } from "@/telem";
import { Control } from "@/telem/control";
import { Text } from "@/text";
import { Theming } from "@/theming";
import { Staleness } from "@/vis/staleness";

const CanDisableTelem = canDisable<Telem.ProviderProps>(Telem.Provider);
const CanDisableAether = canDisable<Aether.ProviderProps>(Aether.Provider);

const ARC_LANGUAGES = [Arc.LANGUAGE];

const NO_SHORTCUTS: Omit<Shortcut.ProviderProps, "children"> = { bindings: {} };

export interface ProviderProps extends PropsWithChildren, Synnax.ProviderProps {
  theming?: Theming.ProviderProps;
  workerEnabled?: boolean;
  workerURL?: URL | string;
  alamos?: Alamos.ProviderProps;
  tooltip?: Tooltip.ConfigProps;
  shortcut?: Omit<Shortcut.ProviderProps, "children">;
  haul?: Haul.ProviderProps;
  telem?: CanDisabledProps<Telem.ProviderProps>;
  color?: Color.ProviderProps;
  staleness?: Staleness.ProviderProps;
  code?: Code.ProviderProps;
  status?: Status.AggregatorProps;
}

export const Provider = ({
  children,
  connParams,
  unreachableCause,
  workerEnabled = true,
  workerURL,
  theming,
  tooltip,
  shortcut = NO_SHORTCUTS,
  alamos,
  haul,
  telem,
  color,
  staleness,
  code,
  status,
}: ProviderProps): ReactElement => (
  // The drag preview renders beside the children of Haul.Provider, so motion wraps it.
  <Custom.MotionProvider>
    <Placement.Provider>
      <Shortcut.Provider {...shortcut}>
        <Tooltip.Config {...tooltip}>
          <Tooltip.Overflow />
          <Haul.Provider {...haul}>
            <CanDisableAether
              workerURL={workerURL ?? DefaultWorkerURL}
              workerEnabled={workerEnabled}
            >
              <Alamos.Provider {...alamos}>
                <Status.Aggregator {...status}>
                  <Synnax.Provider
                    connParams={connParams}
                    unreachableCause={unreachableCause}
                  >
                    <Theming.Provider {...theming}>
                      <Color.Provider {...color}>
                        <Text.Provider>
                          <Code.Provider languages={ARC_LANGUAGES} {...code}>
                            <CanDisableTelem {...telem}>
                              <Staleness.Provider {...staleness}>
                                <Control.Colors>
                                  <clipboard.Provider>{children}</clipboard.Provider>
                                </Control.Colors>
                              </Staleness.Provider>
                            </CanDisableTelem>
                          </Code.Provider>
                        </Text.Provider>
                      </Color.Provider>
                    </Theming.Provider>
                  </Synnax.Provider>
                </Status.Aggregator>
              </Alamos.Provider>
            </CanDisableAether>
          </Haul.Provider>
        </Tooltip.Config>
      </Shortcut.Provider>
    </Placement.Provider>
  </Custom.MotionProvider>
);
