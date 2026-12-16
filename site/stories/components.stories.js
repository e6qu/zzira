export default { title: 'Components/Workspace' };

export const Buttons = {
  render: () => `<div style="display:flex;flex-wrap:wrap;gap:12px">
    <button class="btn btn-primary" type="button">Create work item</button>
    <button class="btn" type="button">Save filter</button>
    <button class="btn btn-danger" type="button">Delete selected</button>
    <button class="btn" type="button" disabled>Start move</button>
  </div>`,
};

export const StatusAndPeople = {
  name: 'Statuses and people',
  render: () => `<div style="display:flex;flex-wrap:wrap;align-items:center;gap:12px">
    <span class="lozenge lozenge-default">To do</span>
    <span class="lozenge lozenge-current">In progress</span>
    <span class="lozenge lozenge-success">Done</span>
    <span class="lozenge lozenge-danger">Blocked</span>
    <span class="person-value compact"><span class="avatar" aria-hidden="true">MO</span><span>Maya Oduya</span></span>
  </div>`,
};

export const WorkItemFields = {
  render: () => {
    const section = document.createElement('section');
    section.innerHTML = `<form class="surface-card project-details-form">
      <h2>Work item fields</h2>
      <label for="work-summary">Summary</label><input id="work-summary" required value="Review the checkout rollout">
      <label for="work-priority">Priority</label><select id="work-priority"><option>Low</option><option selected>Medium</option><option>High</option></select>
      <label for="work-description">Description</label><textarea id="work-description" rows="3">Confirm the release checklist with support.</textarea>
      <button class="btn btn-primary" type="submit">Save changes</button>
      <p role="status" hidden></p>
    </form>`;
    section.querySelector('form').addEventListener('submit', event => {
      event.preventDefault();
      const status = section.querySelector('[role="status"]');
      status.textContent = 'Changes saved for this preview.';
      status.hidden = false;
    });
    return section;
  },
};

export const EmptyState = {
  render: () => `<section class="surface-card"><div class="empty-state"><strong>No work matches these filters</strong><small>Clear a filter or broaden the query.</small></div></section>`,
};

export const WorkItemPreview = {
  render: () => `<aside class="navigator-preview" aria-label="Issue preview">
    <article class="issue-preview-card">
      <header><div><span class="eyebrow">PAY-142 · Task</span><h2>Check response codes for retries</h2></div></header>
      <div class="issue-preview-description"><h3>Description</h3><div class="description-text"><p>Verify that a retry returns the prior result without charging the customer twice.</p></div></div>
      <dl><dt>Status</dt><dd><span class="lozenge lozenge-current">In progress</span></dd><dt>Priority</dt><dd>High</dd><dt>Assignee</dt><dd>Maya Oduya</dd></dl>
    </article>
  </aside>`,
};
