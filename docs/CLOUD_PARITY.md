# Compatibility ledger

Where ZZIRA stands against Jira Cloud, Jira Software, Jira Service Management and
Confluence Cloud. Remaining work is in [PLAN.md](../PLAN.md); every surface has its
own page in the [docs index](README.md).

## Contracts

Atlassian's published OpenAPI documents are vendored in [api/specs](../api/specs)
and pinned in [pins.json](../api/specs/pins.json) ([PINNED.md](../api/PINNED.md)).
[cloud-operations.json](../api/conformance/cloud-operations.json) is generated from
them (`python3 api/conformance/inventory.py`; CI runs it with `--check`).

| Contract | Operations |
|---|---:|
| Jira Cloud Platform REST v3 | 617 |
| Jira Software Cloud REST | 105 |
| Jira Service Management Cloud REST | 75 |
| Confluence Cloud REST v1 | 130 |
| Confluence Cloud REST v2 | 218 |
| Automation REST | 15 |
| Organizations REST | 47 |
| **Total** | **1,207** |

[cloud-coverage.json](../api/conformance/cloud-coverage.json) assesses every
operation: all 1,207 are served and partial, none missing or unassessed.
"Partial" means a tested, useful implementation whose every option and wire
detail is not yet certified. [MATRIX.md](../api/conformance/MATRIX.md) groups the
same evidence by family.

## Compatibility promise

**Paging.** A collection that pages with `startAt` and `maxResults` answers a
request for more rows than it serves with the largest page it serves, and
reports that size in `maxResults`; the contract documents no failure for
asking too much, and where it says anything it says the page size "will
default to 100". A page nobody could serve -- a negative one, or one that is
not a number -- is refused with 400.

The target is for a client of the site-scoped Jira, Jira Software, Jira Service
Management or Confluence APIs to work by changing its base URL: same paths, methods,
authentication, bodies, status codes, headers, paging, expansions, ids,
permission errors and concurrency rules. Automation is served at
`/gateway/api/automation/public/...`. Clients that hardcode `api.atlassian.com` or
`auth.atlassian.com` need an endpoint override. Atlassian billing, Atlassian's AI
models and Atlassian-hosted Forge compute are out of scope and return explicit
errors. Current implementations remain assessed as partial; consult the
operation evidence and the owning surface’s documented gaps before relying on
a specific client behavior.

## Status

| Surface | Built | Remaining |
|---|---|---|
| Identity | Password, sessions, two-step verification and security keys with enrolled-method prompts, verification restart and retryable registration/sign-in ([ADMIN.md](ADMIN.md#security-keys)); self-service API tokens (labelled, expiring, revocable, shown once); OIDC (Google, Entra, Atlassian 3LO, custom providers with encrypted rotation); SAML 2.0 sign-in ([ADMIN.md](ADMIN.md)); identity linking; back-channel logout; login audit; an instance that accepts only its identity provider's sessions ([shauth-sso.md](shauth-sso.md)) | [Plan 6](../PLAN.md#6-enterprise-identity): SAML single logout and encrypted assertions, SCIM product access, managed accounts |
| Organization administration | All 47 Organizations operations; directories, groups, domains (DNS verification), IP allowlists, managed profiles, audit, product plans ([ADMIN.md](ADMIN.md)) | [Plan 6](../PLAN.md#6-enterprise-identity) |
| Permissions | Permission, notification and issue security schemes enforced in the command layer behind every work item change, including board drags, navigator bulk actions, attached forms and service agent actions; browser issue controls follow their individual permissions; relationships, history and replicas respect issue and comment visibility; project roles; global permissions; browser scheme reassignment with complete level mapping; anonymous REST reads and paged public project/work item browser journeys ([ANONYMOUS_ACCESS.md](ANONYMOUS_ACCESS.md)); permission configuration ([PERMISSION_SCHEMES.md](PERMISSION_SCHEMES.md)) | [Plan 16](../PLAN.md#16-certification): certification across operations and journeys |
| Projects | Create and edit for all project types; categories, properties, features, sender, templates; archive, trash, restore, delete; components; versions ([PROJECT_GOVERNANCE.md](PROJECT_GOVERNANCE.md), [PROJECT_LIFECYCLE.md](PROJECT_LIFECYCLE.md)) | [Plan 1](../PLAN.md#1-work-item-model): sender bounce handling, template refs |
| Fields and screens | Work types on a hierarchy an administrator extends above Epic, work type schemes, priorities with their schemes, and resolutions, all administered in the browser; custom fields, contexts and options; field configurations and association schemes with persisted renderer choices; screens and screen schemes, including intentionally empty create/edit/view screens and required subtask creation context and retained drafts on context refresh, configured edit tabs and field order ([ISSUE_METADATA.md](ISSUE_METADATA.md), [JIRA_PLATFORM.md](JIRA_PLATFORM.md)) | [Plan 1](../PLAN.md#1-work-item-model): work type scoping and priority update tasks |
| Work items | Create, edit, transition, comments, links, attachments, votes, watches, worklogs, time tracking, resolution, properties, archive, bulk edit/move/transition/delete/watch ([ISSUE_SURFACE.md](ISSUE_SURFACE.md), [BULK_ISSUES.md](BULK_ISSUES.md)); screen-configured Environment create/edit/read/search and rich-text preservation ([ISSUE_FIELDS.md](ISSUE_FIELDS.md#environment)) | [Plan 1](../PLAN.md#1-work-item-model): classification, worklog visibility and screen layout |
| Workflows | Workflow editor, drafts and publishing; conditions, validators, post functions, configured transition tabs; workflow schemes ([WORKFLOW_RULES.md](WORKFLOW_RULES.md), [WORKFLOW_SCHEMES.md](WORKFLOW_SCHEMES.md)) | [Plan 1](../PLAN.md#1-work-item-model), [Plan 13](../PLAN.md#13-apps): app rules executed |
| Search | JQL with live workspace catalogue validation, history predicates and 54 built-in functions, app functions, autocomplete, saved filters, sharing, subscriptions ([JQL.md](JQL.md), [FILTERS.md](FILTERS.md)) | [Plan 5](../PLAN.md#5-jql-and-filters) |
| Boards and sprints | Scrum and Kanban boards, backlog, ranking, epics, estimation, column and swimlane configuration, board administrators, parallel sprints; a drag runs a real workflow transition ([AGILE_BOARDS.md](AGILE_BOARDS.md)) | [Plan 1](../PLAN.md#1-work-item-model): reports above Epic; boards and backlogs deliberately stop at Epic |
| Plans | Plan REST, sources, exclusions, selected custom columns, filters and saved view filters/layout/zoom, scenarios, browser archive/trash/restore, automatic 60-day trash retention and independent plan duplication, teams with browser add/remove and plan-only creation, capacity, dependencies, inferred sprint/release dates, atomic auto-scheduling with active-sprint protection and unestimated release-date fallback ([JIRA_SOFTWARE.md](JIRA_SOFTWARE.md)) | [Plan 2](../PLAN.md#2-plans): estimated-work release constraints, custom fields and scenario coverage |
| Releases | Release hub, readiness, approvals, related work, release notes, ordering, unresolved-work moves ([RELEASES.md](RELEASES.md)) | [Plan 3](../PLAN.md#3-cross-project-releases) |
| Reports and dashboards | Sprint, velocity, cumulative flow, control, epic, version, created vs resolved, resolution time, DORA and service reports; dashboards, gadgets (including Workload pie chart, DORA and deployment frequency), wallboards with complete gadget passes, pause controls and interaction preservation, email; dashboard refresh recovery and interaction preservation ([REPORTS.md](REPORTS.md), [DASHBOARDS.md](DASHBOARDS.md)) | [Plan 4](../PLAN.md#4-boards-reports-and-dora): dashboard REST layout, favourites and gadget properties; scale evidence |
| Automation | All 15 Automation operations; event, scheduled, manual and incoming-webhook triggers; conditions; action catalog including watchers, cloning and page append/archive; templates; audit ([AUTOMATION.md](AUTOMATION.md)) | [Plan 7](../PLAN.md#7-automation): connections, usage limits and remaining action/trigger catalog |
| Service Management | Portals, request types, forms with draft recovery and parent-scoped cascading choices, queues, SLAs, approvals, CSAT, customers, organizations, knowledge base, incidents, problems, changes, reports ([SERVICE_MANAGEMENT.md](SERVICE_MANAGEMENT.md)) | [Plan 9](../PLAN.md#9-service-management) |
| Assets | Per-desk schemas, objects, relationships, request impact, portal field, Assets REST API, CSV imports and AQL-filtered portal choices ([SERVICE_MANAGEMENT.md](SERVICE_MANAGEMENT.md#assets)) | [Plan 8](../PLAN.md#8-assets): attribute inheritance, typed references, AQL in JQL, richer imports and per-schema roles |
| Confluence | All v1 and v2 operations served; spaces, pages, blog posts, recent and starred content, comments, templates, history, CQL, tasks, analytics, redaction, audit ([CONFLUENCE_SITE_SURFACES.md](CONFLUENCE_SITE_SURFACES.md)) | [Plan 10](../PLAN.md#10-confluence): Confluence import/export formats, remaining macros and permission classes |
| Whiteboards and databases | Canvas with editable starter templates, draggable and keyboard-movable objects, zoom, fit and pan, form controls and connectors; databases ([CONFLUENCE_SITE_SURFACES.md](CONFLUENCE_SITE_SURFACES.md#whiteboards)) | [Plan 11](../PLAN.md#11-whiteboards-and-diagrams) |
| Live collaboration | Polled presence and body merge, carets, account-scoped offline recovery from the first keystroke ([CONFLUENCE_LIVE.md](CONFLUENCE_LIVE.md)) | [Plan 12](../PLAN.md#12-live-collaboration) |
| Development integrations | Dev info, builds, deployments, feature flags, remote links, operations, security, deployment gating, rate limits ([JIRA_SOFTWARE.md](JIRA_SOFTWARE.md#development-and-devops-data)) | [Plan 13](../PLAN.md#13-apps): async processing, issue view panels |
| Apps | Connect and native descriptors, signed lifecycle, JWT, scopes, storage, 20 Connect module families, dynamic modules, JQL functions, webhooks ([APPS.md](APPS.md)) | [Plan 13](../PLAN.md#13-apps) |
| Local-first | Work item replicas with separate tab pools, retained legacy migration and failed-install recovery; atomic outbox/display updates with save acknowledgement, offline edits including description clearing, convergence, durable server-refused drafts with download and explicit ordered retry, revocation purge | [Plan 14](../PLAN.md#14-local-first-closure) |
| Accessibility | Light and dark themes, keyboard, reflow, axe checks ([ACCESSIBILITY.md](ACCESSIBILITY.md)) | [Plan 16](../PLAN.md#16-certification): the same coverage for every journey, browser and locale |

## References

- [Jira Cloud Platform REST v3](https://developer.atlassian.com/cloud/jira/platform/rest/v3/)
- [Jira Software Cloud REST](https://developer.atlassian.com/cloud/jira/software/rest/)
- [Jira Service Management Cloud REST](https://developer.atlassian.com/cloud/jira/service-desk/rest/)
- [Confluence Cloud REST v2](https://developer.atlassian.com/cloud/confluence/rest/v2/)
- [Confluence Cloud REST v1](https://developer.atlassian.com/cloud/confluence/rest/v1/)
- [Automation REST](https://developer.atlassian.com/cloud/automation/rest/)
- [Organizations REST](https://developer.atlassian.com/cloud/admin/organization/rest/)
- [Connect app descriptor](https://developer.atlassian.com/cloud/jira/platform/connect-app-descriptor/)
- [Forge platform](https://developer.atlassian.com/platform/forge/introduction/the-forge-platform/)
