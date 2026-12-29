// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, project } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux, Link, Project } from "@synnaxlabs/pluto";
import { deep, id } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Sources } from "@/feature/core-link/sources";
import { COPY_SCHEMAS, type CopySchemas } from "@/feature/core-link/task/types";
import type { Task } from "@/platform/task";

const path = deep.path<Task.Values<CopySchemas>>();

type OpeningQuery = {
  link: link.Key;
  /** Says which opening of the form asks, so that each one gets a new answer. */
  opening: string;
};

type PlanQuery = OpeningQuery &
  Pick<link.copy.Config, "sources" | "projects"> & {
    /** The projects that the last start found or made there. They change the answer. */
    paired: link.copy.ProjectPair[];
  };

const { useResult: usePlan, useRefresh: useRefreshPlan } = Flux.createRetrieve<
  PlanQuery,
  link.copy.Plan
>({
  name: "plan of the copy",
  retrieve: async ({ client, query: { opening: _, paired: __, ...config } }) =>
    await client.links.copies.plan(COPY_SCHEMAS.config.parse(config)),
});

/** The projects of the Core that a link leads to. */
const { useResult: useProjectsThere, useRefresh: useRefreshProjectsThere } =
  Flux.createRetrieve<OpeningQuery, project.Project[]>({
    name: "projects",
    retrieve: async ({ client, query }) => {
      const there = await client.links.open(query.link);
      try {
        return await there.projects.retrieve({});
      } finally {
        await there.close();
      }
    },
  });

/** The option of a project that a person did not pick another one for. */
const SAME = "same";
const GLOBAL = "Global";
const SHOWN_PATHS = 20;

interface ProjectSelectProps {
  planned: link.copy.PlannedProject;
  /** The name on this Core. */
  name: string;
  /** The key of the project on the other Core that a person picked. */
  picked?: project.Key;
  there: project.Project[];
  onChange: (there: project.Key | null) => void;
  preview: boolean;
}

const ProjectSelect = ({
  planned,
  name,
  picked,
  there,
  onChange,
  preview,
}: ProjectSelectProps): ReactElement => {
  const isGlobal = planned.project == null;
  let same = isGlobal ? GLOBAL : name;
  if (!isGlobal && picked == null)
    same = planned.there == null ? `${planned.name} (new)` : planned.name;
  const isListed = picked == null || there.some(({ key }) => key === picked);
  return (
    <Input.Item x label={name} padHelpText={false}>
      <Select.Simple<string>
        resourceName="project"
        value={picked ?? SAME}
        onChange={(next: string) => onChange(next === SAME ? null : next)}
        allowNone={false}
        preview={preview}
        triggerProps={{ "aria-label": `Project for ${name}` }}
      >
        <Select.Item itemKey={SAME} label={same}>
          {isGlobal ? GLOBAL : "Same name"}
        </Select.Item>
        {!isListed && <Select.Item itemKey={picked}>{planned.name}</Select.Item>}
        {there.map(({ key, name }) => (
          <Select.Item key={key} itemKey={key}>
            {name}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

interface TakenPathsProps {
  taken: link.copy.TakenPath[];
  preview: boolean;
}

const TakenPaths = ({ taken, preview }: TakenPathsProps): ReactElement => {
  const { get, set } = Form.useContext();
  const exclude = (paths: link.copy.TakenPath[]): void => {
    const { value } = get<link.copy.Source[]>(path.config.sources);
    set(
      path.config.sources,
      Sources.exclude(
        value,
        paths.flatMap(({ channels }) => channels),
      ),
    );
  };
  const more = taken.length - SHOWN_PATHS;
  return (
    <Flex.Box y gap="small">
      <Flex.Box x align="center" justify="between">
        <Text.Text status="warning">
          {taken.length === 1
            ? "1 path is taken there"
            : `${taken.length.toLocaleString()} paths are taken there`}
        </Text.Text>
        {!preview && taken.length > 1 && (
          <Button.Button variant="text" size="small" onClick={() => exclude(taken)}>
            Do not copy any
          </Button.Button>
        )}
      </Flex.Box>
      <Text.Text level="small" color={9}>
        The copy starts without these channels.
      </Text.Text>
      {taken.slice(0, SHOWN_PATHS).map((entry) => (
        <Flex.Box key={entry.path} x align="center" justify="between">
          <Flex.Box y empty grow>
            <Text.Text overflow="fade">{entry.path}</Text.Text>
            <Text.Text level="small" color={9}>
              {entry.reason}
            </Text.Text>
          </Flex.Box>
          {!preview && (
            <Button.Button
              variant="text"
              size="small"
              aria-label={`Do not copy ${entry.path}`}
              onClick={() => exclude([entry])}
            >
              Do not copy
            </Button.Button>
          )}
        </Flex.Box>
      ))}
      {more > 0 && (
        <Text.Text level="small" color={9}>
          {`and ${more.toLocaleString()} more`}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

interface PlannedProps {
  target: link.Link;
  paired: link.copy.ProjectPair[];
  value: link.copy.ProjectPair[];
  onChange: (value: link.copy.ProjectPair[]) => void;
  preview: boolean;
}

/** The plan of the copy, which the Core makes again after each change. */
const Planned = ({
  target,
  paired,
  value,
  onChange,
  preview,
}: PlannedProps): ReactElement | null => {
  const sources = Form.useFieldValue(path.config.sources);
  const [opening] = useState(() => id.create());
  const query: PlanQuery = {
    link: target.key,
    sources,
    projects: value,
    opening,
    paired,
  };
  const { data, variant, status } = usePlan(query);
  const refresh = useRefreshPlan();
  const refreshThere = useRefreshProjectsThere();
  // The last plan stays while the Core makes the next one, so nothing jumps.
  const [last, setLast] = useState(data);
  if (data != null && data !== last) setLast(data);
  const plan = data ?? last;
  const thereQuery: OpeningQuery = { link: target.key, opening };
  const {
    data: there = [],
    variant: thereVariant,
    status: thereStatus,
  } = useProjectsThere(thereQuery);
  const keys = (plan?.projects ?? []).flatMap(({ project }) => project ?? []);
  const { data: here = [] } = Project.useResultMultiple({ keys });
  const checkAgain = (
    <Button.Button
      variant="text"
      size="small"
      onClick={() => {
        refresh(query);
        refreshThere(thereQuery);
      }}
    >
      Check again
    </Button.Button>
  );
  if (variant === "error")
    return (
      <Flex.Box y gap="small" align="start">
        <Status.Summary status={status} center={false} />
        {checkAgain}
      </Flex.Box>
    );
  if (plan == null)
    return (
      <Text.Text color={9}>
        <Icon.Loading />
        Checking {target.name}
      </Text.Text>
    );
  const pick = (project: project.Key | undefined, next: project.Key | null): void => {
    const rest = value.filter((p) => p.project !== project);
    onChange(next == null ? rest : [...rest, { project, there: next }]);
  };
  if (plan.projects.length === 0 && plan.taken.length === 0)
    return <Text.Text color={9}>No channels to copy yet</Text.Text>;
  return (
    <>
      {plan.projects.map((planned) => (
        <ProjectSelect
          key={planned.project ?? GLOBAL}
          planned={planned}
          name={
            planned.project == null
              ? GLOBAL
              : (here.find(({ key }) => key === planned.project)?.name ?? planned.name)
          }
          picked={value.find(({ project }) => project === planned.project)?.there}
          there={there}
          onChange={(next) => pick(planned.project, next)}
          preview={preview}
        />
      ))}
      {thereVariant === "error" && (
        <Status.Summary status={thereStatus} center={false} />
      )}
      {plan.taken.length > 0 && <TakenPaths taken={plan.taken} preview={preview} />}
      <Flex.Box x justify="end">
        {checkAgain}
      </Flex.Box>
    </>
  );
};

interface PlacementProps {
  /** The projects that the last start found or made on the other Core. */
  paired: link.copy.ProjectPair[];
}

/**
 * Says before the start where the channels land on the other Core: the project for each
 * project of this one, and the paths there that are taken.
 */
export const Placement = ({ paired }: PlacementProps): ReactElement | null => {
  const { data: target } = Link.useResult({
    key: Form.useFieldValue(path.config.link),
  });
  if (target == null) return null;
  return (
    <Form.Section title={`Projects on ${target.name}`}>
      {target.status?.details.state === "connected" ? (
        <Form.Field<link.copy.ProjectPair[]>
          path={path.config.projects}
          showLabel={false}
          padHelpText={false}
        >
          {({ value, onChange, preview = false }) => (
            <Planned
              key={target.key}
              target={target}
              paired={paired}
              value={value}
              onChange={onChange}
              preview={preview}
            />
          )}
        </Form.Field>
      ) : (
        <Text.Text status="warning">
          {`${target.name} is not connected, so its projects and paths cannot be checked.`}
        </Text.Text>
      )}
    </Form.Section>
  );
};
