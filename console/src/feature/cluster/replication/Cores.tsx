// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type link, resource, type Synnax as Client } from "@synnaxlabs/client";
import { Link, Status as PStatus, Synnax } from "@synnaxlabs/pluto";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useEffect,
  useState,
} from "react";

import { Reader } from "@/feature/cluster/Reader";
import {
  copiesStatusKey,
  type Core,
  namedIn,
  policiesStatusKey,
  type Reading,
  type Status,
} from "@/feature/cluster/replication/lines";
import {
  useResultNames,
  useResultPolicies,
} from "@/feature/cluster/replication/queries";
import { CoreLink } from "@/platform/core-link";

const ALL = {};
const NO_IDS: resource.ID[] = [];

/** The key of the Core that the Console is connected to. No link leads to it. */
const HERE = "here";

/** A Core with what is needed to ask it more. */
export interface OpenCore extends Core {
  /** The key of the link that leads to it, or `here`. */
  key: string;
  /** Its client, or null while it does not answer. */
  client: Client | null;
}

interface Answer extends Pick<Core, "reading"> {
  client: Client | null;
  error: string | null;
}

const NO_ANSWER: Answer = { client: null, reading: null, error: null };

interface PoliciesReaderProps {
  coreKey: string;
  /** What to read the names of. */
  ids: resource.ID[];
  onChange: (key: string, answer: Answer) => void;
}

/** Follows the policies of a Core, its links, and the statuses of both. */
const PoliciesReader = ({ coreKey, ids, onChange }: PoliciesReaderProps): null => {
  const client = Synnax.use();
  const { data: policies, variant, status } = useResultPolicies(ALL);
  const { data: links } = Link.useResultList(ALL);
  const keys = (links ?? []).flatMap(({ key }) => [
    policiesStatusKey(key),
    copiesStatusKey(key),
  ]);
  const { data: statuses } = PStatus.useResultMultiple({ keys });
  const { data: names } = useResultNames({ ids });
  const error = variant === "error" ? (status.description ?? status.message) : null;
  useEffect(() => {
    const reading: Reading | null =
      error != null || policies == null || links == null
        ? null
        : {
            policies,
            links,
            // The cache holds the details as the Core sent them, without their type.
            statuses: new Map(
              statuses?.map((status) => [status.key, status as Status]),
            ),
            names: new Map(
              names?.map(({ id, name }) => [resource.idToString(id), name]),
            ),
          };
    onChange(coreKey, { client, reading, error });
  }, [client, policies, links, statuses, names, error]);
  return null;
};

const CoresContext = createContext<OpenCore[] | null>(null);
CoresContext.displayName = "Cluster.Cores";

/**
 * @returns this Core first and then each Core that it has a link to, with what each
 * says of its policies, kept live. Throws outside a {@link CoresProvider}.
 */
export const useCores = (): OpenCore[] => {
  const cores = use(CoresContext);
  if (cores == null) throw new Error("useCores must be inside a CoresProvider");
  return cores;
};

const isUp = ({ status }: link.Link): boolean => status?.details.state === "connected";

/** Reads this Core and every linked one for as long as it is mounted. */
export const CoresProvider = ({ children }: PropsWithChildren): ReactElement => {
  const { data: links } = Link.useResultList(ALL);
  const { clusterKey } = Synnax.useConnectionStatus().details;
  const name = CoreLink.useHereName();
  const [answers, setAnswers] = useState<Readonly<Record<string, Answer>>>({});
  const handleAnswer = (key: string, answer: Answer): void =>
    setAnswers((prev) => ({ ...prev, [key]: answer }));
  const handleClosed = (key: link.Key, error: Error | null): void =>
    handleAnswer(key, { ...NO_ANSWER, error: error?.message ?? null });
  const { error: hereError, ...here } = answers[HERE] ?? NO_ANSWER;
  const cores: OpenCore[] = [
    { key: HERE, cluster: clusterKey, name, ...here, reason: hereError ?? undefined },
    ...(links ?? []).map((l): OpenCore => {
      const { key, name, status } = l;
      const cluster = status?.details.cluster ?? null;
      const { error, ...answer } = isUp(l) ? (answers[key] ?? NO_ANSWER) : NO_ANSWER;
      const reason = isUp(l) ? error : (status?.message ?? "Connecting");
      return { key, cluster, name, ...answer, reason: reason ?? undefined };
    }),
  ];
  const ids = namedIn(cores);
  const idsOf = (cluster?: string | null): resource.ID[] =>
    (cluster != null && ids.get(cluster)) || NO_IDS;
  return (
    <CoresContext value={cores}>
      <PoliciesReader coreKey={HERE} ids={idsOf(clusterKey)} onChange={handleAnswer} />
      {links?.map((l) => (
        <Reader
          key={l.key}
          linkKey={l.key}
          isConnected={isUp(l)}
          onClosed={handleClosed}
        >
          <PoliciesReader
            coreKey={l.key}
            ids={idsOf(l.status?.details.cluster)}
            onChange={handleAnswer}
          />
        </Reader>
      ))}
      {children}
    </CoresContext>
  );
};
