import { Effect } from 'effect';
import { AppConfig } from '../config/config.ts';
import { enc, GitlabError, graphql, rest } from './client.ts';
import type { Issue, Note } from './types.ts';

type Kind = 'status' | 'label';

/** Statuses come from the status widget; labels from the labels widget, matched against the three column names.
 *  The iteration filter is only emitted when enabled — GitLab CE has no iteration support at all. */
const itemsQuery = (kind: Kind, withIteration: boolean) =>
  `query($group: ID!, $assignee: String!, $labels: [String!], ${withIteration ? '$iteration: IterationWildcardId, ' : ''}$after: String) {
  group(fullPath: $group) {
    workItems(includeDescendants: true, state: opened, assigneeUsernames: [$assignee],
              labelName: $labels, ${withIteration ? 'iterationWildcardId: $iteration, ' : ''}types: [ISSUE], first: 100, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes {
        id iid title webUrl namespace { fullPath }
        widgets {
          ... on WorkItemWidgetDescription { description }
          ${kind === 'status' ? '... on WorkItemWidgetStatus { status { name } }' : '... on WorkItemWidgetLabels { labels { nodes { title } } }'}
        }
      }
    }
  }
}`;

type Node = {
  id: string;
  iid: string;
  title: string;
  webUrl: string;
  namespace: { fullPath: string };
  widgets: Widget[];
};

type Widget =
  | { description?: string | null }
  | { labels?: { nodes: { title: string }[] } | null }
  | { status?: { name: string } | null };

const hasDescription = (w: Widget): w is { description?: string | null } => 'description' in w;
const hasLabels = (w: Widget): w is { labels?: { nodes: { title: string }[] } | null } => 'labels' in w;
const hasStatus = (w: Widget): w is { status?: { name: string } | null } => 'status' in w;

type Page = { group: null | { workItems: { nodes: Node[]; pageInfo: { hasNextPage: boolean; endCursor: string } } } };

/** Every open, assigned, labelled, current-iteration issue across the group's projects. */
export const listIssues = Effect.gen(function* () {
  const config = yield* AppConfig;
  const columnNames = [config.status.todo, config.status.doing, config.status.review];
  const nodes: Node[] = [];
  let after: string | null = null;
  do {
    const variables: Record<string, unknown> = {
      group: config.group,
      assignee: config.assignee,
      labels: config.triggerLabel ? [config.triggerLabel] : null,
      after,
    };
    if (config.currentIterationOnly) variables.iteration = 'CURRENT';
    const data: Page = yield* graphql<Page>(itemsQuery(config.boardLists, config.currentIterationOnly), variables);
    if (!data.group) return yield* new GitlabError({ message: `Group "${config.group}" not found or not accessible` });
    const { nodes: page, pageInfo } = data.group.workItems;
    nodes.push(...page);
    after = pageInfo.hasNextPage ? pageInfo.endCursor : null;
  } while (after);
  return nodes.map((n): Issue => {
    const labels = n.widgets.find(hasLabels)?.labels?.nodes.map((l) => l.title) ?? [];
    return {
      gid: n.id,
      iid: Number(n.iid),
      project: n.namespace.fullPath,
      title: n.title,
      description: n.widgets.find(hasDescription)?.description ?? '',
      status:
        config.boardLists === 'status'
          ? (n.widgets.find(hasStatus)?.status?.name ?? null)
          : (labels.find((title) => columnNames.includes(title)) ?? null),
      webUrl: n.webUrl,
    };
  });
});

const issuePath = (issue: Issue) => `projects/${enc(issue.project)}/issues/${issue.iid}`;

export const isClosed = (issue: Issue) =>
  rest<{ state: string }>('GET', issuePath(issue)).pipe(Effect.map((i) => i.state === 'closed'));

/** Move the issue to a board column: set its status, or swap the column labels. */
export const setStatus = (issue: Issue, name: string) =>
  Effect.gen(function* () {
    const { boardLists, status } = yield* AppConfig;
    if (boardLists === 'status') {
      yield* graphql<{ workItemUpdate: { errors: string[] } }>(
        `
          mutation ($id: WorkItemID!, $name: String!) {
            workItemUpdate(input: { id: $id, statusWidget: { name: $name } }) {
              errors
            }
          }
        `,
        { id: issue.gid, name },
      ).pipe(
        Effect.flatMap(({ workItemUpdate: { errors } }) =>
          errors.length ? Effect.fail(new GitlabError({ message: `setStatus: ${errors.join('; ')}` })) : Effect.void,
        ),
      );
      return;
    }
    const remove = [status.todo, status.doing, status.review].filter((s) => s !== name).join(',');
    yield* rest('PUT', issuePath(issue), { add_labels: name, remove_labels: remove });
  });

export const getNotes = (issue: Issue) =>
  rest<Note[]>('GET', `${issuePath(issue)}/notes?sort=asc&per_page=100`).pipe(
    Effect.map((notes) => notes.filter((n) => !n.system)),
  );

export const comment = (issue: Issue, body: string) => rest('POST', `${issuePath(issue)}/notes`, { body });
