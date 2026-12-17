export const scenes = [
  { id: 'work', label: 'Triage work', path: '/issues/PAY', project: 'PAY', instruction: 'Select a work item to preview and edit it. Use Create issue to try a different issue type.' },
  { id: 'board', label: 'Payments Scrum', project: 'PAY', instruction: 'Drag cards or move them with the card menu. Open a card to preview and edit it.' },
  { id: 'kanban', label: 'Storefront Kanban', project: 'WEB', instruction: 'Create a Bug or Task, then drag it to the next status. The card menu also works with a keyboard.' },
  { id: 'storefront', label: 'Storefront work', path: '/issues/WEB', project: 'WEB', instruction: 'Review and edit issues from the Storefront board. Use Columns to change the table.' },
  { id: 'types', label: 'Manage work types', path: '/settings/work-types', instruction: 'Create or rename a work type. Open Create issue to use it in either sample project.' },
  { id: 'dashboard', label: 'Review workload', heading: 'This sprint', instruction: 'Compare estimates by assignee and use Refresh to replay the dashboard snapshot.' },
  { id: 'wiki', label: 'Read the handbook', heading: 'Engineering handbook', instruction: 'Read the team handbook and open its table of contents or discussion.' },
  { id: 'whiteboard', label: 'Map a system', heading: 'Payments architecture', instruction: 'Zoom, fit, or pan the canvas. Drag a note or move it with the arrow keys. Reset restores the sample.' },
  { id: 'service', label: 'Browse service desks', path: '/service', heading: 'Service', instruction: 'See the request portals and the categories available to customers.' },
];
