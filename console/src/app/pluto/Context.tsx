// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Alamos, Pluto } from "@synnaxlabs/pluto";

import { Analytics } from "@/app/analytics";
import { Command } from "@/app/command";
import { Embedded } from "@/feature/embedded";
import { Core } from "@/platform/core";
import { Runtime } from "@/platform/runtime";
import { Session } from "@/session";

export interface ContextProps extends Pick<
  Pluto.ProviderProps,
  "workerURL" | "children"
> {}

const ALAMOS_PROPS: Alamos.ProviderProps = { level: "info" };
const CODE_PROPS: Pluto.ProviderProps["code"] = { openLink: Runtime.openExternal };

const useConnParams = DESKTOP ? Embedded.useConnParams : Core.useConnParams;

export const Context = (props: ContextProps) => {
  const connParams = useConnParams();
  const proxyStatus = Session.Core.useProxyStatus(Session.Core.useSelectSelected());
  const themingProps = Session.Theme.useProviderProps();
  const haulProps = Session.Haul.useProviderProps();
  const colorProps = Session.Color.useProviderProps();
  const reportStatus = Analytics.useStatusReporter();
  const bindings = Command.useBindings();
  return (
    <Pluto.Provider
      workerEnabled
      connParams={connParams}
      unreachableCause={
        proxyStatus && {
          message: proxyStatus.message,
          description: proxyStatus.description,
        }
      }
      shortcut={{ bindings, preventDefaultOn: Command.PREVENT_DEFAULT_ON }}
      haul={haulProps}
      color={colorProps}
      alamos={ALAMOS_PROPS}
      code={CODE_PROPS}
      theming={themingProps}
      status={{ onAdd: reportStatus }}
      {...props}
    />
  );
};
Context.displayName = "Pluto.Context";
