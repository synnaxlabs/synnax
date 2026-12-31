// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project } from "@synnaxlabs/client";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Project, Synnax } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import { useLinks } from "@/feature/core-link/Scope";
import { CoreScope } from "@/platform/core-scope";
import { Session } from "@/session";

type Found = Record<string, CoreScope.Partner>;

interface FinderProps {
  project: project.Key;
  onChange: (update: (prev: Found) => Found) => void;
}

// Finds the project of the same name on each linked Core.
const Finder = ({ project, onChange }: FinderProps): null => {
  const name = Project.useResult({ key: project }).data?.name;
  const links = (useLinks() ?? []).flatMap(({ key, status }) =>
    status?.details.cluster == null ? [] : [{ key, core: status.details.cluster }],
  );
  const clients = Synnax.useLinked(links.map(({ key }) => key));
  const cores = JSON.stringify(links);
  useEffect(() => {
    if (name == null) return;
    const releases = (JSON.parse(cores) as typeof links).flatMap(({ key, core }) => {
      const client = clients.get(key);
      if (client == null) return [];
      const set = (partner?: project.Key) =>
        onChange((prev) => {
          if (prev[core]?.client === client && prev[core].project === partner)
            return prev;
          const { [core]: _, ...rest } = prev;
          return partner == null
            ? rest
            : { ...rest, [core]: { core, client, project: partner } };
        });
      const list = client.projects.watch({ where: { name: { eq: name } } });
      const release = list.onChange((w) => {
        if (w != null) set(w.records.at(0)?.key);
      });
      list
        .retrieve()
        .then((w) => set(w.records.at(0)?.key))
        // A Core that is away keeps the partner that was found before.
        .catch((e: unknown) => console.warn("failed to find the partner project", e));
      return [release];
    });
    return () => releases.forEach((release) => release());
  }, [clients, cores, name, onChange]);
  return null;
};

/** Finds the projects of linked Cores that show as one with the selected project. */
export const Partners = ({ children }: PropsWithChildren): ReactElement => {
  const selected = Session.Project.useSelectOptionalSelected();
  const [found, setFound] = useState<{ project?: project.Key; partners: Found }>({
    partners: {},
  });
  if (found.project !== selected) setFound({ project: selected, partners: {} });
  const handleChange = (update: (prev: Found) => Found) =>
    setFound((prev) => {
      const partners = update(prev.partners);
      return partners === prev.partners ? prev : { ...prev, partners };
    });
  const partners = Object.values(found.partners);
  const away = (useLinks() ?? []).flatMap(({ name, status }): CoreScope.Away[] => {
    const core = status?.details.cluster;
    if (status == null || core == null) return [];
    const { state } = status.details;
    if (state !== "disconnected" && state !== "shut_down") return [];
    return [{ core, name, since: Telem.Text.formatTime(status.time, TimeSpan.MINUTE) }];
  });
  return (
    <CoreScope.AwayContext value={away}>
      <CoreScope.PartnersContext value={partners}>
        {selected != null && (
          <Finder key={selected} project={selected} onChange={handleChange} />
        )}
        {children}
      </CoreScope.PartnersContext>
    </CoreScope.AwayContext>
  );
};
