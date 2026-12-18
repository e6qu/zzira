(() => {
  const snapshot = window.zziraDemoWorkspace;
  const project = document.body.dataset.demoProject;
  const config = snapshot.projects[project];
  const storageKey = 'zzira-pages-demo-work-v1';
  const memoryKey = Symbol.for(storageKey);
  const memory = window.frameElement || window;
  const emptyState = () => ({ issues: {}, order: {}, types: {}, previews: {} });
  let state = emptyState();
  try {
    const saved = memory[memoryKey] || JSON.parse(sessionStorage.getItem(storageKey));
    if (saved?.issues && saved?.order) state = { ...state, ...saved };
  } catch {
    // The demo can still be used with storage disabled.
  }

  const modal = document.getElementById('modal-root');
  const board = document.getElementById('board');
  const table = document.querySelector('.issue-list tbody');
  const typeList = document.querySelector('.page-work-types .metadata-list');
  const preview = document.querySelector('#navigator-preview, #board-preview');
  const scenePath = location.pathname;
  const reporter = document.querySelector('.user-popover strong')?.textContent || 'Demo user';
  const previewPath = key => `/browse/${key}/preview`;
  const projectFor = key => key.slice(0, key.lastIndexOf('-'));
  const keys = Object.keys(snapshot.editors);
  const seedIssues = new Map();
  const sortLinks = [...document.querySelectorAll('[data-demo-sort]')];
  const sortCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  let sortColumn;
  let sortDirection;
  const template = html => {
    const node = document.createElement('template');
    node.innerHTML = html;
    return node.content;
  };
  const editorFor = key => snapshot.editors[key] || snapshot.editors[keys.find(seed => projectFor(seed) === projectFor(key))];
  const workURL = key => `./${snapshot.projects[projectFor(key)].workPage}?selected=${encodeURIComponent(key)}`;
  const save = () => {
    memory[memoryKey] = state;
    try { sessionStorage.setItem(storageKey, JSON.stringify(state)); } catch {}
  };
  preview?.addEventListener('zzira:issue-preview', event => {
    if (table) {
      const url = new URL(location.href);
      if (url.searchParams.get('selected') !== event.detail) {
        url.searchParams.set('selected', event.detail);
        history.replaceState(history.state, '', url);
      }
    }
    if (state.previews[scenePath] !== event.detail) {
      state.previews[scenePath] = event.detail;
      save();
    }
  });
  const options = (form, name, fallback) => form.elements[name]?.selectedOptions?.[0]?.label || fallback;
  const fieldsFrom = form => {
    const data = new FormData(form);
    return Object.fromEntries([...new Set(data.keys())].map(name => [name, data.getAll(name)]));
  };
  const value = (fields, name) => fields[name]?.at(-1) || '';
  const typeName = (id, fallback) => state.types[id]?.name || snapshot.types[id]?.name || fallback;
  const typeID = (projectKey, label) => Object.entries(snapshot.create[projectKey])
    .find(([, type]) => type.label.toLowerCase() === label.toLowerCase())?.[0];
  const projectTypes = projectKey => ({
    ...snapshot.create[projectKey],
    ...Object.fromEntries(Object.entries(state.types).filter(([, type]) => type.created).map(([id, type]) => [
      id, { ...snapshot.create[projectKey][type.kind === 'subtask' ? 'it_subtask' : snapshot.projects[projectKey].defaultType], label: type.name },
    ])),
  });
  const writeFields = (form, fields) => {
    for (const control of form.elements) {
      if (!control.name || !Object.hasOwn(fields, control.name) || control.type === 'hidden') continue;
      const values = fields[control.name];
      if (control.type === 'checkbox') {
        control.checked = values.includes(control.value);
      } else if (control instanceof HTMLSelectElement) {
        const choices = [...control.options].filter(option => values.includes(option.value));
        if (control.multiple) [...control.options].forEach(option => { option.selected = choices.includes(option); });
        else if (choices.length) control.value = choices[0].value;
      } else {
        control.value = values[0] ?? '';
      }
    }
  };

  function seedPreview(key) {
    const path = previewPath(key);
    const html = snapshot.previews[path] || snapshot.previews[Object.keys(snapshot.previews).find(url => projectFor(url.split('/')[2]) === projectFor(key))];
    return template(html).querySelector('.issue-preview-card');
  }

  function previewFields(card) {
    return Object.fromEntries([...card.querySelectorAll('dt')].map(term => [term.textContent, term.nextElementSibling]));
  }

  function readIssue(key) {
    if (Object.hasOwn(state.issues, key)) return state.issues[key];
    if (!Object.hasOwn(snapshot.editors, key)) return null;
    if (seedIssues.has(key)) return seedIssues.get(key);
    const card = seedPreview(key);
    const details = previewFields(card);
    const type = card.querySelector('.eyebrow').textContent.slice(key.length + 3);
    const issue = {
      fields: fieldsFrom(template(editorFor(key)).querySelector('form')),
      summary: card.querySelector('h2').textContent,
      type, typeId: typeID(projectFor(key), type),
      status: details.Status.textContent.trim(),
      priority: details.Priority.textContent.trim(),
      assignee: details.Assignee.textContent.trim(),
      reporter: details.Reporter.textContent.trim(),
    };
    seedIssues.set(key, issue);
    return issue;
  }

  function statusLabel(projectKey, statusId) {
    return snapshot.projects[projectKey].statuses[statusId];
  }

  function setStatus(node, status, statusId) {
    node.textContent = status;
    const kind = statusId === 'st_done' ? 'success' : statusId === 'st_inprogress' ? 'current' : 'default';
    node.className = `lozenge lozenge-${kind}`;
  }

  function renderPreview(key) {
    const issue = readIssue(key);
    if (!issue) return null;
    const card = seedPreview(key);
    const details = previewFields(card);
    card.dataset.previewKey = key;
    card.querySelector('.eyebrow').textContent = `${key} · ${typeName(issue.typeId, issue.type)}`;
    card.querySelector('h2').textContent = issue.summary;
    if (issue.descriptionChanged) card.querySelector('.description-text').textContent = value(issue.fields, 'description');
    if (issue.statusId) setStatus(details.Status.querySelector('.lozenge'), issue.status, issue.statusId);
    if (issue.edited) {
      details.Priority.textContent = issue.priority;
      details.Assignee.textContent = issue.assignee;
      details.Reporter.textContent = issue.reporter;
    }
    if (issue.updated) updateTime(details.Updated.querySelector('time'), issue.updated);
    if (issue.parentKey) {
      const label = document.createElement('dt');
      label.textContent = 'Parent';
      const parent = document.createElement('dd');
      const link = document.createElement('a');
      issueLink(link, issue.parentKey);
      parent.append(link);
      card.querySelector('dl').append(label, parent);
    }
    const oldAction = card.querySelector('header a');
    const edit = document.createElement('button');
    edit.type = 'button';
    edit.className = 'btn';
    edit.dataset.demoEdit = key;
    edit.textContent = 'Edit issue';
    oldAction.replaceWith(edit);
    return card;
  }

  function updateTime(time, updated) {
    time.dateTime = updated;
    time.textContent = updated;
  }

  function issueLink(link, key) {
    link.textContent = key;
    link.href = workURL(key);
    link.removeAttribute('aria-disabled');
    link.removeAttribute('data-demo-unavailable');
  }

  function updateRow(row, key, issue) {
    row.dataset.key = key;
    row.dataset.previewUrl = previewPath(key);
    issueLink(row.querySelector('.key-cell a'), key);
    const checkbox = row.querySelector('[data-bulk-issue]');
    if (checkbox && issue?.created) {
      checkbox.value = key;
      checkbox.setAttribute('aria-label', `Select ${key}`);
    }
    setTypeIcon(row, issue, key);
    if (!issue) return;
    row.querySelector('[data-preview-link]').textContent = issue.summary;
    if (issue.statusId) setStatus(row.querySelector('[data-column="status"] .lozenge'), issue.status, issue.statusId);
    if (issue.edited) {
      row.querySelector('[data-column="priority"]').textContent = issue.priority;
      row.querySelector('[data-column="assignee"]').textContent = issue.assignee;
    }
    if (issue.updated) updateTime(row.querySelector('time'), issue.updated);
  }

  function setTypeIcon(node, issue, key) {
    const icon = node.querySelector('.issue-type-mini');
    const label = icon.getAttribute('aria-label');
    const id = issue?.typeId || typeID(projectFor(key), label);
    icon.setAttribute('aria-label', typeName(id, issue?.type || label));
  }

  function updateCard(card, key, issue) {
    card.dataset.key = key;
    card.dataset.assignee = value((issue || readIssue(key)).fields, 'assignee');
    issueLink(card.querySelector('.board-card-footer a'), key);
    setTypeIcon(card, issue, key);
    if (issue?.created && card.dataset.issue !== key) {
      card.dataset.issue = key;
      card.querySelector('.board-card-summary').id = `board-card-title-${key}`;
      card.setAttribute('aria-labelledby', `board-card-title-${key}`);
      card.querySelector('[data-card-drag]').setAttribute('aria-label', `Pick up ${key} to move`);
      card.querySelector('.board-card-move summary').setAttribute('aria-label', `Move ${key} without dragging`);
    }
    if (!issue) return;
    const button = card.querySelector('.board-card-summary');
    button.dataset.issuePreview = previewPath(key);
    button.textContent = issue.summary;
    button.setAttribute('aria-label', `Preview ${key}: ${issue.summary}`);
    if (issue.edited) {
      const field = card.querySelector('.board-card-priority');
      if (field) field.textContent = issue.priority;
      const labels = card.querySelector('.board-card-labels');
      if (labels) {
        labels.replaceChildren(...value(issue.fields, 'labels').split(',').map(label => label.trim()).filter(Boolean).map(label => {
          const tag = document.createElement('span');
          tag.textContent = label;
          return tag;
        }));
      }
      const avatar = card.querySelector('.board-card-field .avatar');
      if (avatar) {
        const assigned = Boolean(card.dataset.assignee);
        avatar.setAttribute('aria-label', assigned ? `Assigned to ${issue.assignee}` : 'Unassigned');
        avatar.classList.toggle('avatar-empty', !assigned);
        avatar.firstElementChild.textContent = assigned
          ? issue.assignee.split(/\s+/).slice(0, 2).map(name => name[0]).join('').toUpperCase() : '?';
        for (const node of [...avatar.parentElement.childNodes]) {
          if (node !== avatar) node.remove();
        }
      }
    }
  }

  function showPreview(key, focus = false) {
    const card = renderPreview(key);
    if (!card || !preview) return false;
    (preview.querySelector('[data-preview-content]') || preview).replaceChildren(card);
    preview.dispatchEvent(new CustomEvent('zzira:issue-preview', { detail: key }));
    if (focus) {
      preview.scrollIntoView({ block: 'nearest' });
      card.querySelector('[data-demo-edit]').focus({ preventScroll: true });
    }
    return true;
  }

  function syncRows() {
    if (!table) return;
    const currentRows = new Map([...table.querySelectorAll('[data-navigator-row]')].map(row => [row.dataset.key, row]));
    for (const [key, row] of currentRows) updateRow(row, key, state.issues[key]);
    for (const [key, issue] of Object.entries(state.issues)) {
      if (!issue.created || projectFor(key) !== project || currentRows.has(key)) continue;
      const row = template(config.row).firstElementChild;
      updateRow(row, key, issue);
      table.prepend(row);
    }
    sortWorkRows();
    applyWorkFilter();
  }

  function sortWorkRows() {
    if (!sortColumn) return;
    const column = sortColumn.closest('th').cellIndex;
    const rows = [...table.querySelectorAll('[data-navigator-row]')];
    rows.sort((a, b) => sortDirection * sortCollator.compare(a.cells[column].textContent.trim(), b.cells[column].textContent.trim()));
    table.prepend(...rows);
  }

  for (const link of sortLinks) {
    link.addEventListener('click', event => {
      event.preventDefault();
      sortDirection = sortColumn === link ? -sortDirection : (link.dataset.demoDirection === 'desc' ? -1 : 1);
      sortColumn?.closest('th').removeAttribute('aria-sort');
      sortColumn = link;
      link.closest('th').setAttribute('aria-sort', sortDirection === 1 ? 'ascending' : 'descending');
      sortWorkRows();
      applyWorkFilter();
    });
  }

  function applyWorkFilter(updatePreview = false) {
    const form = document.querySelector('.basic-search');
    const query = form.elements.text.value.trim().toLowerCase();
    const status = form.elements.status.value;
    const assignee = form.elements.assignee.value;
    const visible = [...table.querySelectorAll('[data-navigator-row]')].filter(row => {
      const issue = readIssue(row.dataset.key);
      const searchable = `${row.dataset.key} ${issue.summary} ${value(issue.fields, 'description')}`.toLowerCase();
      const owner = value(issue.fields, 'assignee');
      const matchesAssignee = !assignee || assignee === owner ||
        (assignee === 'unassigned' && !owner) || (assignee === 'currentUser()' && issue.assignee.includes(reporter));
      row.hidden = !(searchable.includes(query) && (!status || issue.status === status) && matchesAssignee);
      return !row.hidden;
    }).length;
    const count = document.querySelector('.list-toolbar strong');
    if (count) {
      count.textContent = `${visible} work item${visible === 1 ? '' : 's'}`;
      count.setAttribute('role', 'status');
    }
    let empty = table.querySelector('[data-demo-empty-results]');
    if (!visible && !empty) {
      empty = table.insertRow();
      empty.dataset.demoEmptyResults = '';
      const message = empty.insertCell();
      message.colSpan = table.closest('table').tHead.rows[0].cells.length;
      message.className = 'empty';
      message.textContent = 'No work matches. Clear a filter or broaden the query.';
    }
    if (empty) empty.hidden = visible !== 0;
    table.closest('[data-navigator]').dispatchEvent(new Event('zzira:rows-changed'));
    if (updatePreview) {
      const selected = state.previews[scenePath];
      const row = table.querySelector(`[data-key="${CSS.escape(selected || '')}"]:not([hidden])`) ||
        table.querySelector('[data-navigator-row]:not([hidden])');
      if (row) showPreview(row.dataset.key);
      else {
        const message = document.createElement('p');
        message.className = 'empty-state';
        message.textContent = 'Clear a filter to select a work item.';
        preview.querySelector('[data-preview-content]').replaceChildren(message);
      }
    }
  }

  function syncCards() {
    if (!board) return;
    const columns = [...board.querySelectorAll('[data-column]')];
    const cards = new Map([...board.querySelectorAll('.board-card')].map(card => [card.dataset.key, card]));
    for (const [key, card] of cards) updateCard(card, key, state.issues[key]);
    for (const [key, issue] of Object.entries(state.issues)) {
      if (!issue.created || projectFor(key) !== project || cards.has(key)) continue;
      const card = template(config.card).firstElementChild;
      updateCard(card, key, issue);
      const column = columns.find(node => node.closest('.board-column').dataset.status === issue.statusId) || columns[0];
      if (!column) continue;
      column.append(card);
      cards.set(key, card);
      board.dispatchEvent(new CustomEvent('zzira:card-added', { detail: card }));
    }
    const priorOrder = state.order[project] || [];
    for (const [lane, status, order] of priorOrder) {
      const column = columns.find(node => node.closest('[data-board-row]').dataset.lane === lane &&
        node.closest('.board-column').dataset.status === status);
      if (column) column.prepend(...order.map(key => cards.get(key)).filter(Boolean));
    }
    const filter = document.querySelector('[data-board-filter]');
    if (board.dataset.ready) filter.dispatchEvent(new Event('input'));
    else board.querySelectorAll('.board-column-head').forEach(header => {
      header.querySelector('.column-count').textContent = columns
        .filter(node => node.closest('.board-column').dataset.status === header.dataset.status)
        .reduce((count, node) => count + node.children.length, 0);
    });
  }

  function recordMove(form) {
    const card = [...board.querySelectorAll('.board-card')].find(node => node.dataset.issue === form.get('issue'));
    const statusId = form.get('status');
    if (!card || !Object.hasOwn(config.statuses, statusId)) return false;
    const key = card.dataset.key;
    state.issues[key] = { ...readIssue(key), statusId, status: statusLabel(project, statusId), updated: new Date().toISOString() };
    state.order[project] = [...board.querySelectorAll('[data-column]')].map(column => [
      column.closest('[data-board-row]').dataset.lane,
      column.closest('.board-column').dataset.status,
      [...column.children].map(node => node.dataset.key),
    ]);
    save();
    if (preview.querySelector('[data-preview-key]')?.dataset.previewKey === key) showPreview(key);
    return true;
  }

  function mount(dialog, trigger) {
    if (trigger) window.zzira.openModal(trigger);
    window.zzira.setModalHTML(dialog);
    return modal.querySelector('form');
  }

  function createForm(projectKey, type, fields, trigger, created) {
    const current = snapshot.projects[projectKey];
    const allowed = projectTypes(projectKey);
    const selected = Object.hasOwn(allowed, type) ? type : current.defaultType;
    const context = allowed[selected];
    const dialog = template(context.html);
    const form = dialog.querySelector('form');
    form.dataset.demoIssueForm = 'create';
    for (const option of [...form.elements.project.options]) {
      if (!Object.hasOwn(snapshot.projects, option.value)) option.remove();
    }
    form.elements.project.value = projectKey;
    form.elements.issuetype.replaceChildren(...Object.entries(allowed).map(([id, entry]) =>
      new Option(typeName(id, entry.label), id, false, id === selected)));
    if (form.elements.parent?.required) {
      for (const [key, issue] of Object.entries(state.issues)) {
        if (issue.created && issue.level === 0 && projectFor(key) === projectKey) {
          form.elements.parent.add(new Option(`${key} — ${issue.summary}`, key));
        }
      }
    }
    if (fields) writeFields(form, fields);
    if (created) {
      const success = document.createElement('div');
      success.className = 'create-success';
      success.setAttribute('role', 'status');
      const message = document.createElement('strong');
      message.textContent = `${created} created`;
      const link = document.createElement('a');
      link.href = workURL(created);
      link.textContent = 'Open issue';
      success.append(message, link);
      form.before(success);
    }
    return mount(dialog, trigger);
  }

  function editForm(key, trigger) {
    const issue = readIssue(key);
    if (!issue) return;
    const dialog = template(editorFor(key));
    const form = dialog.querySelector('form');
    form.dataset.demoIssueForm = 'edit';
    form.dataset.demoKey = key;
    dialog.querySelector('.eyebrow').textContent = key;
    const fields = { ...issue.fields };
    if (issue.created) {
      for (const control of form.elements) {
        if (control.name && !Object.hasOwn(fields, control.name) && control.type !== 'hidden') fields[control.name] = [''];
      }
      if (Object.hasOwn(issue.fields, 'timetracking')) {
        fields.originalEstimate = [issue.fields.originalEstimate?.[0] ?? value(issue.fields, 'timetracking')];
        fields.remainingEstimate = [issue.fields.remainingEstimate?.[0] ?? value(issue.fields, 'timetracking')];
      }
      if (form.elements.parent && issue.parentKey) {
        const keep = form.elements.parent.options[0];
        keep.textContent = `Keep current parent: ${issue.parentKey}`;
        fields.parent = [keep.value];
      }
    }
    writeFields(form, fields);
    form.elements.summary.value = issue.summary;
    mount(dialog, trigger);
  }

  function updateIssue(form, notify) {
    const fields = fieldsFrom(form);
    const summary = value(fields, 'summary').trim();
    if (!summary) {
      notify('Enter a summary for this work item.');
      form.elements.summary.focus();
      return;
    }
    const creating = form.dataset.demoIssueForm === 'create';
    const projectKey = creating ? value(fields, 'project') : projectFor(form.dataset.demoKey);
    if (!Object.hasOwn(snapshot.projects, projectKey)) return;
    const typeId = value(fields, 'issuetype');
    const context = projectTypes(projectKey)[typeId];
    const statusId = Object.keys(snapshot.projects[projectKey].statuses)[0];
    const projectKeys = [...keys, ...Object.keys(state.issues)].filter(key => projectFor(key) === projectKey);
    const key = creating
      ? `${projectKey}-${Math.max(0, ...projectKeys.map(key => Number(key.split('-').at(-1)))) + 1}`
      : form.dataset.demoKey;
    const issue = creating
      ? { created: true, typeId, type: context.label, statusId, status: statusLabel(projectKey, statusId), reporter,
        level: state.types[typeId]?.level ?? snapshot.types[typeId]?.level ?? 0 }
      : readIssue(key);
    const parentLabel = options(form, 'parent', '');
    const parentKey = parentLabel.match(/\b[A-Z][A-Z0-9]+-\d+\b/)?.[0];
    state.issues[key] = {
      ...issue, fields: { ...issue.fields, ...fields }, summary, parentKey, edited: true,
      descriptionChanged: creating || issue.descriptionChanged || value(issue.fields, 'description') !== value(fields, 'description'),
      priority: options(form, 'priority', issue.priority || 'None'),
      assignee: options(form, 'assignee', issue.assignee || 'Unassigned'),
      reporter: options(form, 'reporter', issue.reporter), updated: new Date().toISOString(),
    };
    save();
    syncRows();
    syncCards();
    if (creating && value(fields, 'createAnother') === 'true') {
      createForm(projectKey, typeId, { createAnother: ['true'] }, null, key);
      return;
    }
    window.zzira.closeModal();
    if (projectKey === project) {
      setTimeout(() => showPreview(key, true), 0);
      notify(creating ? `${key} created.` : `${key} saved.`);
    } else {
      location.assign(workURL(key));
    }
  }

  modal?.addEventListener('change', event => {
    if (!event.target.matches('#create-project, #create-issuetype')) return;
    const form = event.target.form;
    const projectKey = form.elements.project.value;
    const type = form.elements.issuetype.value;
    const fields = fieldsFrom(form);
    delete fields.project;
    delete fields.issuetype;
    if (event.target.name === 'project') delete fields.parent;
    const rebuilt = createForm(projectKey, type, fields);
    rebuilt.elements[event.target.name].focus();
  });

  function syncTypes(changedId) {
    if (!typeList) return;
    for (const [id, type] of Object.entries(state.types)) {
      if (changedId && changedId !== id) continue;
      let card = typeList.querySelector(`[data-work-type-id="${CSS.escape(id)}"]`);
      if (!card && type.created) {
        card = typeList.querySelector('[data-work-type-id]').cloneNode(true);
        card.dataset.workTypeId = id;
        card.querySelector('header p').textContent = type.kind === 'subtask' ? 'Sub-task · level -1' : 'Standard · level 0';
        card.querySelector('header .lozenge').textContent = type.kind === 'subtask' ? 'subtask' : 'task';
        const form = card.querySelector('form');
        form.elements.workType.value = id;
        for (const name of ['name', 'description']) {
          const field = form.elements[name];
          form.querySelector(`label[for="${field.id}"]`).htmlFor = field.id = `work-type-${name}-${id}`;
        }
        typeList.prepend(card);
      }
      if (!card) continue;
      card.querySelector('h2').textContent = type.name;
      const form = card.querySelector('form');
      form.elements.name.value = type.name;
      form.elements.description.value = type.description;
    }
  }

  function saveType(form, notify) {
    const data = new FormData(form);
    const name = data.get('name').trim();
    const creating = form.dataset.demoWorkType === 'create';
    const id = creating ? `demo-type-${Object.keys(state.types).length + 1}` : data.get('workType');
    const existing = { ...snapshot.types, ...state.types };
    if (!name || Object.entries(existing).some(([key, type]) => key !== id && type.name.toLowerCase() === name.toLowerCase())) {
      notify(name ? 'A work type with that name already exists.' : 'Enter a work type name.');
      form.elements.name.focus();
      return;
    }
    const kind = data.get('kind');
    const type = creating ? { created: true, kind, level: kind === 'subtask' ? -1 : 0 } : existing[id];
    state.types[id] = { ...type, name, description: data.get('description').trim() };
    save();
    syncTypes(id);
    if (creating) form.reset();
    notify(`${name} ${creating ? 'created' : 'saved'}.`);
  }

  // Hydrate stored edits before the app binds the current board and work list.
  if (config) {
    syncRows();
    syncCards();
    const chosen = new URLSearchParams(location.search).get('selected') || state.previews[scenePath];
    if (!chosen || projectFor(chosen) !== project || !showPreview(chosen)) {
      const initial = preview?.querySelector('[data-preview-key]');
      if (initial) showPreview(initial.dataset.previewKey);
    }
  }
  syncTypes();

  window.zziraDemoWork = {
    create(trigger) {
      const requested = trigger.dataset.demoCreate;
      const active = Object.hasOwn(snapshot.projects, requested) ? requested : project || 'PAY';
      createForm(active, snapshot.projects[active].defaultType, null, trigger);
    },
    edit: editForm,
    submit: updateIssue,
    saveType,
    filter(form) {
      if (form.matches('.basic-search') && table) {
        applyWorkFilter(true);
        return true;
      }
      if (form.matches('.board-assignee-filter') && board) {
        const input = document.querySelector('[data-board-filter]');
        input.dataset.assignee = form.elements.assignee.value;
        input.dispatchEvent(new Event('input'));
        return true;
      }
      return false;
    },
    reset() {
      state = emptyState();
      save();
    },
    fetch(url, method, body) {
      if (method === 'GET' && url.pathname.startsWith('/browse/')) {
        const card = renderPreview(url.pathname.split('/')[2]);
        return card ? new Response(card.outerHTML, { headers: { 'Content-Type': 'text/html' } }) : new Response(null, { status: 404 });
      }
      if (method === 'POST' && board && url.pathname === `/board/${config.boardId}/rank`) {
        return new Response(null, { status: recordMove(new URLSearchParams(body)) ? 204 : 400 });
      }
      return null;
    },
  };
})();
