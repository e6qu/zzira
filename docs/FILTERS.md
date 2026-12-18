# Saved filters

Saved filters store a JQL query with an owner, view and edit shares, favorites,
navigator columns and email subscriptions. The REST API and the browser use the
same workspace-scoped records. Part of the [Jira platform](JIRA_PLATFORM.md);
see [CLOUD_PARITY.md](CLOUD_PARITY.md) for status.

## API

All 19 Jira Cloud filter and filter-sharing operations under
`/rest/api/3/filter`:

- Create, read, update, delete; `filter/my`, `filter/favourite` and paginated
  `filter/search` (exact or substring name, owner, group, project, IDs,
  ordering, `expand`).
- `PUT`/`DELETE /filter/{id}/favourite` (`POST` is kept as an alias).
- `GET/PUT/DELETE /filter/{id}/columns`: columns are HTML form data naming
  navigable fields (400 otherwise, 403 for non-owners, 404 while unset);
  responses are `ColumnItem` lists.
- `PUT /filter/{id}/owner`: by the owner or a Jira administrator; the new
  owner must be an active member without a same-named filter.
- `GET/POST /filter/{id}/permission`, `GET/DELETE /filter/{id}/permission/{permissionId}`.
- `GET/PUT /filter/defaultShareScope`: per user; `GLOBAL` is normalized to
  `AUTHENTICATED`.
- `expand=subscriptions` and `expand=sharedUsers` fill those lists, with
  Jira's `[start:end]` ranges; unexpanded they are empty but still counted.
  A published subscription names one subscriber, a user or a group, and
  nothing else, so a schedule that emails several people is reported as the
  subscriptions it stands for; its schedule belongs to the browser.
- A searched filter names what it can expand and carries no `sharedUsers`,
  which that search does not offer.
- `GET /filter/search` matches `filterName` case-insensitively and partially:
  by default the query's words are searched as text and match in any order,
  and with `isSubstringMatch=true` the query is one run of text the name must
  contain.

## Behavior

- Names are unique per owner, case-insensitively.
- Only queries the [JQL](JQL.md) compiler accepts can be saved.
- **Sharing.** View shares: authenticated users, a user, a group, a project or
  a project role. Edit shares grant updates without ownership. Group shares
  follow current membership; project shares reach people who can browse the
  project; role shares evaluate the role in that project. Private filters are
  visible only to their owner. Public (anonymous) sharing does not exist, as in
  Jira Cloud, so anonymous callers see no filters.
- Viewing a filter is required to favorite it or read its columns and
  permissions.
- **Audit.** Create, update, delete, share changes and owner transfer write
  organization audit events without the JQL.
- **Subscriptions.** Anyone who can see a filter can schedule its results for
  up to 50 active workspace members and stop schedules they create. Choose
  daily, weekdays, a day of the week, the first of each month or a cron
  expression, with an IANA time zone. Personal schedules default to the
  person setting them up. A subscription can name a group instead of people, which
  needs the **Manage group filter subscriptions** global permission and reaches
  the group's active members as they are when the mail is sent. A filter that
  matches nothing is not emailed unless the subscription asked for it, as in
  Jira. A runner claims due runs (recovering stale claims), evaluates the
  JQL with each recipient's permissions, deduplicates per recipient through
  the outbox, retries delivery, and records result counts and errors. The last
  result count reflects the subscriber's own view. Emails link directly to
  work items.
  Delivery checks the subscriber's current filter access and group-subscription
  permission. An unavailable recipient is reported while delivery continues
  to the remaining recipients. Finite schedules send their final email and
  then show no upcoming runs. Schedules skip local times that disappear when
  clocks move forward.

- **Sharing.** Sharing a filter with anyone beyond the people it names needs
  the **Create shared objects** global permission, which every workspace grants
  its product users until an administrator takes it away.

## UI

- `/filters` lists visible filters with JQL, owner, favorite count and
  separate view and edit access. Owners edit details, JQL and columns, manage
  shares (everyone signed in, person, group, project, project role), transfer
  ownership, delete, and add or remove an email schedule showing next and last
  run. Each user sets whether new filters start private or shared with
  everyone signed in.
- Site administrators see private filters and can reassign ownership when an
  owner leaves. The administration page lists every filter subscription on
  the site and can delete any of them.
- `/settings/shared-items` is the shared filters and dashboards of the whole
  site: who owns each one, who it reaches and how many people favourited it,
  with the two things an administrator needs when an owner leaves -- hand it
  on, or delete it. Private items are not listed. Deleting a filter is the
  owner's or an administrator's, which is what Atlassian documents for
  `DELETE /rest/api/3/filter/{id}`.
- The issue navigator saves the current query as a filter
  (`POST /issues/{projectKey}/filters`).

## Gaps

See [PLAN.md](../PLAN.md).

- Use an advanced cron expression to choose several custom weekdays or a
  different day of the month.

## See also

[JQL.md](JQL.md) · [DASHBOARDS.md](DASHBOARDS.md) ·
[AGILE_BOARDS.md](AGILE_BOARDS.md) · [PERMISSION_SCHEMES.md](PERMISSION_SCHEMES.md)
