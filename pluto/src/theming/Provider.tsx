// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import geistMono from "@fontsource/geist-mono/files/geist-mono-latin-400-normal.woff2";
import interStandard from "@fontsource-variable/inter/files/inter-latin-standard-normal.woff2";
import interWeight from "@fontsource-variable/inter/files/inter-latin-wght-normal.woff2";
import { Theming } from "@synnaxlabs/lyra/theming";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";

import { Aether } from "@/aether";
import { theming } from "@/theming/aether";

const FONT_URLS: theming.FontSpec[] = [
  { name: "Inter Variable", url: interStandard },
  { name: "Inter Tabular", url: interStandard, tabular: true },
  { name: "Inter Nine", url: interWeight, weight: 900 },
  { name: "Inter Eight", url: interWeight, weight: 800 },
  { name: "Inter Seven", url: interWeight, weight: 700 },
  { name: "Inter Six", url: interWeight, weight: 600 },
  { name: "Inter Five", url: interWeight, weight: 500 },
  { name: "Inter Four", url: interWeight, weight: 400 },
  { name: "Inter Three", url: interWeight, weight: 300 },
  { name: "Inter Two", url: interWeight, weight: 200 },
  { name: "Geist Mono", url: geistMono },
];

const WorkerBridge = ({ children }: PropsWithChildren): ReactElement => {
  const theme = Theming.use();
  const { path, setState } = Aether.useLifecycle({
    type: theming.Provider.TYPE,
    schema: theming.Provider.z,
    initialState: { theme, fontURLs: FONT_URLS },
  });
  // The theme.key dep will not trigger a re-render if the theme properties change
  // but not the key. This reduces re-renders, but should be corrected once the user
  // has the ability to edit the theme themselves.
  useEffect(() => setState((p) => ({ ...p, theme })), [theme.key]);
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

/** Props for {@link Provider}. */
export interface ProviderProps extends Theming.ProviderProps {}

/**
 * The lyra theming provider plus a bridge that hands the theme and its fonts to the
 * Aether worker thread. Mount it inside the Aether provider.
 */
export const Provider = ({ children, ...rest }: ProviderProps): ReactElement => (
  <Theming.Provider {...rest}>
    <WorkerBridge>{children}</WorkerBridge>
  </Theming.Provider>
);
