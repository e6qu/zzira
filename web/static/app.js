// ZZIRA page glue: owns the sync worker, feeds it the current view, swaps
// locally-rendered HTML into the DOM, and queues commands in the outbox when
// offline (server-wins reconciliation on reconnect).
(function () {
  'use strict';

  // Preferences must not prevent using the page when storage is blocked or full.
  function storageGet(area, key) {
    try { return window[area].getItem(key); } catch (_) { return null; }
  }
  function storageSet(area, key, value) {
    try { window[area].setItem(key, value); } catch (_) { /* keep the current page usable */ }
  }
  function storageRemove(area, key) {
    try { window[area].removeItem(key); } catch (_) { /* storage may be blocked */ }
  }

  function modalIsOpen() {
    return document.getElementById('modal-root')?.style.display === 'block';
  }

  const authPage = location.pathname === '/login' || location.pathname === '/signed-out';
  const staticDemo = document.body.hasAttribute('data-static-demo');
  if (authPage) storageRemove('sessionStorage', 'zzira-replica-id');

  function savedTheme() {
    const value = storageGet('localStorage', 'zzira-theme');
    return value === 'light' || value === 'dark' ? value : null;
  }

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    document.querySelectorAll('[data-theme-toggle]').forEach((button) => {
      const dark = theme === 'dark';
      button.setAttribute('aria-pressed', String(dark));
      button.setAttribute('aria-label', dark ? 'Switch to light mode' : 'Switch to dark mode');
      button.innerHTML = `<span aria-hidden="true">${dark ? '🌙' : '☀️'}</span>`;
    });
  }

  function positionThemeToggle() {
    const header = document.querySelector('.global-header');
    const button = header?.querySelector('[data-theme-toggle]');
    const menu = header?.querySelector('.user-menu .user-popover');
    if (!button || !menu) return;
    const destination = window.matchMedia('(max-width:680px)').matches ? menu : header;
    if (button.parentElement !== destination) destination.append(button);
  }
  window.matchMedia('(max-width:680px)').addEventListener('change', positionThemeToggle);

  function initThemeToggle() {
    positionThemeToggle();
    const theme = savedTheme() || document.documentElement.dataset.theme;
    applyTheme(theme);
    document.querySelectorAll('[data-theme-toggle]').forEach((button) => {
      if (button.dataset.ready) return;
      button.dataset.ready = '1';
      button.addEventListener('click', () => {
        const next = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
        storageSet('localStorage', 'zzira-theme', next);
        applyTheme(next);
      });
    });
  }
  document.addEventListener('DOMContentLoaded', initThemeToggle);

  function initAnnouncement() {
    const banner = document.querySelector('[data-announcement-hash]');
    if (!banner) return;
    const hash = banner.getAttribute('data-announcement-hash');
    if (storageGet('localStorage', 'zzira-announcement-dismissed') === hash) {
      banner.hidden = true;
      return;
    }
    const dismiss = banner.querySelector('[data-dismiss-announcement]');
    if (dismiss) dismiss.addEventListener('click', () => {
      storageSet('localStorage', 'zzira-announcement-dismissed', hash);
      banner.hidden = true;
    });
  }
  document.addEventListener('DOMContentLoaded', initAnnouncement);

  function initIssueContexts(root) {
    root.querySelectorAll('[data-issue-context-key]').forEach((panel) => {
      if (panel.dataset.ready) return;
      panel.dataset.ready = '1';
      const storageKey = 'zzira-issue-context:' + panel.dataset.issueContextKey;
      panel.open = storageGet('localStorage', storageKey) === 'open';
      panel.addEventListener('toggle', () => {
        storageSet('localStorage', storageKey, panel.open ? 'open' : 'closed');
      });
    });
  }
  document.addEventListener('DOMContentLoaded', () => initIssueContexts(document));
  document.body.addEventListener('htmx:afterSettle', (event) => initIssueContexts(event.target));

  function productKeyForPage() {
    if (location.pathname === '/login' || location.pathname === '/signed-out' || location.pathname.startsWith('/auth/') || location.pathname.startsWith('/admin')) return '';
    if (location.pathname === '/wiki' || location.pathname.startsWith('/wiki/')) return 'confluence';
    if (location.pathname === '/servicedesk' || location.pathname.startsWith('/servicedesk/')) return 'jira-service-management';
    return 'jira-software';
  }

  function initProductActivity() {
    const productKey = productKeyForPage();
    if (!productKey) return;
    let visibleTimer = 0;
    const stop = () => {
      if (visibleTimer) window.clearTimeout(visibleTimer);
      visibleTimer = 0;
    };
    const start = () => {
      stop();
      if (document.visibilityState !== 'visible') return;
      visibleTimer = window.setTimeout(() => {
        visibleTimer = 0;
        fetch('/rest/zzira/1/product-activity', {
          method: 'POST',
          credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ productKey }),
          keepalive: true,
        }).then((response) => {
          if (!response.ok) console.warn('ZZIRA product activity was not recorded:', response.status);
        }).catch((error) => console.warn('ZZIRA product activity was not recorded:', error));
      }, 2000);
    };
    document.addEventListener('visibilitychange', start);
    window.addEventListener('pagehide', stop, { once: true });
    start();
  }
  document.addEventListener('DOMContentLoaded', initProductActivity);

  // ---- Application shell ----
  function setNavigationState(open) {
    const mobile = window.matchMedia('(max-width: 960px)').matches;
    const sidebar = document.getElementById('workspace-navigation');
    if (mobile) {
      document.body.classList.toggle('nav-open', open);
      document.body.classList.remove('nav-collapsed');
      if (sidebar) sidebar.inert = !open;
    } else {
      document.body.classList.remove('nav-open');
      document.body.classList.toggle('nav-collapsed', !open);
      if (sidebar) sidebar.inert = false;
      storageSet('localStorage', 'zzira-sidebar', open ? 'open' : 'collapsed');
    }
    document.querySelectorAll('[data-nav-toggle]').forEach((button) => {
      button.setAttribute('aria-expanded', String(open));
      button.setAttribute('aria-label', open ? 'Collapse sidebar' : 'Expand sidebar');
    });
  }

  function initShell() {
    const sidebar = document.getElementById('workspace-navigation');
    if (!sidebar) return;
    const media = window.matchMedia('(max-width: 960px)');
    const startOpen = media.matches ? false : storageGet('localStorage', 'zzira-sidebar') !== 'collapsed';
    setNavigationState(startOpen);
    document.querySelectorAll('[data-nav-toggle]').forEach((button) => {
      button.addEventListener('click', () => {
        const open = media.matches
          ? !document.body.classList.contains('nav-open')
          : document.body.classList.contains('nav-collapsed');
        setNavigationState(open);
      });
    });
    sidebar.addEventListener('click', (event) => {
      if (media.matches && event.target.closest('a')) setNavigationState(false);
    });
    media.addEventListener('change', (event) => {
      setNavigationState(event.matches ? false : storageGet('localStorage', 'zzira-sidebar') !== 'collapsed');
    });
    document.addEventListener('keydown', (event) => {
      if (event.defaultPrevented || event.isComposing) return;
      const target = event.target;
      const typing = target && (target.matches('input, textarea, select') || target.closest('[contenteditable]'));
      if (modalIsOpen()) {
        if (event.key === 'Escape') { event.preventDefault(); window.zzira.closeModal(); }
        return;
      }
      if (event.key === 'Escape' && target instanceof Element) {
        const details = target.closest('details[open]');
        if (details) {
          event.preventDefault();
          details.open = false;
          const summary = details.querySelector('summary');
          if (summary) summary.focus();
          return;
        }
      }
      if (event.key === '/' && !typing && !event.metaKey && !event.ctrlKey && !event.altKey) {
        const search = document.getElementById('global-work-query');
        if (search) { event.preventDefault(); search.focus(); }
      }
      if (event.key === '[' && event.ctrlKey && !typing) {
        event.preventDefault();
        const open = media.matches
          ? !document.body.classList.contains('nav-open')
          : document.body.classList.contains('nav-collapsed');
        setNavigationState(open);
      }
      if (event.key === 'Escape' && media.matches && document.body.classList.contains('nav-open')) {
        event.preventDefault();
        setNavigationState(false);
        const button = document.querySelector('[data-nav-toggle]');
        if (button) button.focus();
      }
    });
    document.addEventListener('pointerdown', (event) => {
      const target = event.target;
      document.querySelectorAll('details.project-switcher[open], details.user-menu[open], details.app-switcher[open], details.more-menu[open], details.column-picker[open], details.save-search[open], details.board-card-move[open], details.backlog-item-menu[open], details.create-sprint[open], details.edit-sprint[open], details.start-sprint[open]').forEach((details) => {
        if (!(target instanceof Node) || !details.contains(target)) details.open = false;
      });
      if (media.matches && document.body.classList.contains('nav-open') &&
          !sidebar.contains(target) && !target.closest('[data-nav-toggle]')) {
        setNavigationState(false);
      }
    });
    initProjectSwitcher(sidebar);
    sidebar.querySelectorAll('nav[aria-label="Primary"] a').forEach(link => {
      link.title = link.querySelector('span')?.textContent.trim() || '';
    });
  }

  function initProjectSwitcher(sidebar) {
    const switcher = sidebar.querySelector('.project-switcher');
    const input = switcher?.querySelector('[data-project-filter]');
    if (!input) return;
    const choices = Array.from(switcher.querySelectorAll('[data-project-choice]'));
    const searchText = choices.map(link => link.dataset.projectChoice.toLowerCase());
    const empty = switcher.querySelector('[data-project-empty]');
    input.hidden = false;
    function filterProjects() {
      const query = input.value.trim().toLowerCase();
      let any = false;
      choices.forEach((link, index) => {
        link.hidden = !searchText[index].includes(query);
        any ||= !link.hidden;
      });
      empty.hidden = any;
    }
    input.addEventListener('input', filterProjects);
    input.addEventListener('keydown', event => {
      if (event.key !== 'Enter' || event.isComposing) return;
      event.preventDefault();
      choices.find(link => !link.hidden)?.focus();
    });
    switcher.addEventListener('toggle', () => {
      if (switcher.open) return;
      input.value = '';
      filterProjects();
    });
  }

  function setNotificationBadge(count) {
    const value = Number.isFinite(count) ? Math.max(0, count) : 0;
    document.querySelectorAll('[data-notification-count]').forEach((badge) => {
      badge.textContent = value > 99 ? '99+' : String(value);
      badge.hidden = value === 0;
    });
    const headerLink = document.querySelector('.header-notifications');
    if (headerLink) {
      headerLink.setAttribute('aria-label', value ? `Notifications, ${value} unread` : 'Notifications');
    }
  }

  let badgeRequest;
  function refreshNotificationBadge(useRenderedCount = false) {
    if (!document.querySelector('[data-notification-count]')) return;
    const renderedCount = document.body.getAttribute('data-notification-unread');
    if (useRenderedCount && renderedCount !== null) {
      setNotificationBadge(Number(renderedCount));
      return;
    }
    if (!navigator.onLine || badgeRequest) return;
    badgeRequest = fetch('/rest/zzira/1/notifications/badge', { headers: { Accept: 'application/json' } })
      .then((response) => {
        if (!response.ok) throw new Error('HTTP ' + response.status);
        return response.json();
      })
      .then((payload) => setNotificationBadge(Number(payload.unreadCount) || 0))
      .catch(() => { /* retain the last count while offline */ })
      .finally(() => { badgeRequest = null; });
  }

  function setSyncRail(state, label, detail) {
    if (staticDemo) return;
    const rail = document.getElementById('sync-rail');
    if (!rail) return;
    rail.dataset.state = state;
    const labelNode = rail.querySelector('[data-sync-label]');
    const detailNode = rail.querySelector('[data-sync-detail]');
    if (labelNode) labelNode.textContent = label;
    if (detailNode) detailNode.textContent = detail;
  }

  function initBoardFilter() {
    const input = document.querySelector('[data-board-filter]');
    if (!input || input.dataset.ready) return;
    input.dataset.ready = '1';
    input.addEventListener('input', () => {
      const query = input.value.trim().toLocaleLowerCase();
      document.querySelectorAll('.board-card').forEach((card) => {
        const match = !query || card.textContent.toLocaleLowerCase().includes(query);
        const assignee = input.dataset.assignee;
        const matchesAssignee = !assignee || (card.dataset.assignee || 'unassigned') === assignee;
        card.hidden = !(match && matchesAssignee);
      });
      document.querySelectorAll('.board-column-head[data-status]').forEach((header) => {
        const statusID = header.getAttribute('data-status');
        let visible = 0;
        document.querySelectorAll('.board-column[data-status]').forEach((column) => {
          if (column.getAttribute('data-status') === statusID) {
            visible += column.querySelectorAll('.board-card:not([hidden])').length;
          }
        });
        const count = header.querySelector('.column-count');
        if (count) count.textContent = String(visible);
      });
      const visible = document.querySelectorAll('.board-card:not([hidden])').length;
      const status = document.querySelector('[data-board-filter-status]');
      if (status) status.textContent = visible + (visible === 1 ? ' card shown' : ' cards shown');
    });
  }

  function initBoardSettings() {
    const form = document.querySelector('[data-board-settings]');
    if (!form || form.dataset.ready) return;
    form.dataset.ready = '1';
    const list = form.querySelector('[data-quick-filter-list]');
    const template = form.querySelector('[data-quick-filter-template]');
    const add = form.querySelector('[data-add-quick-filter]');
    if (list && template && add) {
      add.addEventListener('click', () => {
        const fragment = template.content.cloneNode(true);
        const firstInput = fragment.querySelector('input[name="quickFilterName"]');
        list.appendChild(fragment);
        if (firstInput) firstInput.focus();
      });
      list.addEventListener('click', (event) => {
        const remove = event.target.closest('[data-remove-quick-filter]');
        if (!remove) return;
        const row = remove.closest('[data-quick-filter-row]');
        if (row) row.remove();
      });
    }
  }

  let issuePreviewRequest = null;
  function loadIssuePreview(trigger) {
    const selector = trigger.getAttribute('data-preview-target');
    const path = trigger.getAttribute('data-issue-preview');
    if (!selector || !path) return;
    const target = document.querySelector(selector);
    if (target) requestIssuePreview(path, target);
  }

  function requestIssuePreview(path, target, onLoaded) {
    const content = target.querySelector('[data-preview-content]') || target;
    if (issuePreviewRequest) {
      issuePreviewRequest.controller.abort();
      issuePreviewRequest.target.setAttribute('aria-busy', 'false');
    }
    const request = { controller: new AbortController(), target };
    issuePreviewRequest = request;
    let timedOut = false;
    const deadline = setTimeout(() => {
      timedOut = true;
      request.controller.abort();
    }, 15000);
    content.querySelector('[data-preview-error]')?.remove();
    target.setAttribute('aria-busy', 'true');
    fetch(path, { headers: { 'HX-Request': 'true' }, signal: request.controller.signal, redirect: 'error' })
      .then(async response => {
        if ([401, 403, 404].includes(response.status)) {
          if (issuePreviewRequest === request) content.replaceChildren();
        }
        if (!response.ok) throw new Error('HTTP ' + response.status);
        const html = await response.text();
        const fragment = new DOMParser().parseFromString(html, 'text/html');
        const card = fragment.querySelector('.issue-preview-card');
        const key = decodeURIComponent(path.split('/')[2]);
        if (!card || card.dataset.previewKey !== key) throw new Error('Invalid preview');
        return card;
      })
      .then(card => {
        // An earlier selection can finish reading its body after cancellation.
        if (issuePreviewRequest !== request) return;
        content.replaceChildren(card);
        if (staticDemo) target.dispatchEvent(new CustomEvent('zzira:issue-preview', { detail: card.dataset.previewKey }));
        onLoaded?.(card.dataset.previewKey);
      })
      .catch(() => {
        if (issuePreviewRequest !== request) return;
        const error = document.createElement('p');
        error.className = 'form-error';
        error.dataset.previewError = '';
        error.setAttribute('role', 'alert');
        error.textContent = timedOut
          ? 'The preview took too long to load. Select the work item again to retry.'
          : 'Could not load this preview. Select the work item again to retry.';
        content.prepend(error);
      })
      .finally(() => {
        clearTimeout(deadline);
        if (issuePreviewRequest !== request) return;
        target.setAttribute('aria-busy', 'false');
        issuePreviewRequest = null;
      });
  }

  function initBulkOptions(form, selectedIssues) {
    form.querySelectorAll('[data-bulk-options]').forEach(picker => {
      const panel = picker.querySelector('[data-bulk-panel]');
      let request;
      let loadedSelection;
      let destination = '';
      function syncMoveParent() {
        const label = panel.querySelector('[data-move-parent]');
        if (!label) return;
        const input = label.querySelector('input');
        const required = panel.querySelector('[data-move-type]').selectedOptions[0]?.hasAttribute('data-subtask');
        label.hidden = !required;
        input.disabled = !required;
        input.required = Boolean(required);
      }
      async function load(restoreFocus = false) {
        request?.abort();
        request = null;
        const issues = selectedIssues();
        const selection = JSON.stringify([issues, destination]);
        if (selection === loadedSelection) return;
        loadedSelection = undefined;
        panel.textContent = '';
        const status = document.createElement('p');
        status.className = 'muted';
        status.setAttribute('role', 'status');
        panel.append(status);
        if (!issues.length) {
          status.textContent = 'Select work items to continue.';
          return;
        }
        status.textContent = 'Loading options…';
        if (restoreFocus) {
          status.tabIndex = -1;
          status.focus();
        }
        const controller = new AbortController();
        request = controller;
        const deadline = setTimeout(() => controller.abort(), 15000);
        const body = new URLSearchParams();
        issues.forEach(issue => body.append('issue', issue));
        if (destination) body.set('destination', destination);
        try {
          const response = await fetch(picker.dataset.bulkOptions, {
            method: 'POST', body, redirect: 'error', signal: controller.signal,
          });
          if (!response.ok) throw new Error('HTTP ' + response.status);
          const html = await response.text();
          if (request !== controller) return;
          const fields = document.createElement('fieldset');
          fields.className = 'bulk-option-fields';
          fields.disabled = !picker.open;
          fields.innerHTML = html;
          const hadFocus = document.activeElement === status;
          panel.replaceChildren(fields);
          syncMoveParent();
          window.htmx?.process(panel);
          if (hadFocus && picker.open) fields.querySelector('[data-move-type]')?.focus();
          loadedSelection = selection;
        } catch (_) {
          if (request !== controller) return;
          status.textContent = 'Could not load options.';
          const retry = document.createElement('button');
          retry.type = 'button';
          retry.className = 'btn';
          retry.textContent = 'Retry';
          retry.addEventListener('click', () => load());
          panel.append(retry);
          if (document.activeElement === status) retry.focus();
        } finally {
          clearTimeout(deadline);
          if (request === controller) request = null;
        }
      }
      picker.addEventListener('toggle', () => {
        const fields = panel.querySelector('.bulk-option-fields');
        if (fields) fields.disabled = !picker.open;
        if (!picker.open) return;
        form.querySelectorAll('[data-bulk-options][open]').forEach(other => {
          if (other !== picker) other.open = false;
        });
        load();
      });
      panel.addEventListener('change', event => {
        if (event.target.matches('[data-move-destination]')) {
          destination = event.target.value;
          load(document.activeElement === event.target);
        }
        if (event.target.matches('[data-move-type]')) syncMoveParent();
      });
      form.addEventListener('change', event => {
        if (!event.target.matches('[data-bulk-issue], [data-bulk-select-all]')) return;
        request?.abort();
        request = null;
        loadedSelection = undefined;
        destination = '';
        panel.textContent = '';
        picker.open = false;
      });
    });
  }

  function initNavigator() {
    const navigatorRoot = document.querySelector('[data-navigator]');
    if (!navigatorRoot || navigatorRoot.dataset.ready) return;
    navigatorRoot.dataset.ready = '1';
    let rows = Array.from(navigatorRoot.querySelectorAll('[data-navigator-row]:not([hidden])'));
    let rowIndices = new Map(rows.map((row, index) => [row, index]));
    let previewLinks = rows.map(row => row.querySelector('[data-preview-link]'));
    const preview = document.getElementById('navigator-preview');
    let selectedIndex = -1;

    const bulkForm = document.querySelector('[data-bulk-delete-form]');
    const selectAll = document.querySelector('[data-bulk-select-all]');
    const bulkIssues = Array.from(document.querySelectorAll('[data-bulk-issue]'));
    const bulkSelection = bulkForm?.querySelector('[data-bulk-selection]');
    if (bulkSelection && selectAll) {
      const count = bulkSelection.querySelector('[data-bulk-count]');
      const selectedIssues = () => bulkIssues.filter(input => input.checked).map(input => input.value);
      function updateBulkSelection() {
        const total = selectedIssues().length;
        selectAll.checked = total === bulkIssues.length;
        selectAll.indeterminate = total > 0 && !selectAll.checked;
        count.textContent = `${total} selected`;
        bulkSelection.hidden = total === 0;
      }
      initBulkOptions(bulkForm, selectedIssues);
      bulkForm.addEventListener('change', event => {
        if (event.target === selectAll) {
          bulkIssues.forEach(input => { input.checked = selectAll.checked; });
        }
        if (event.target === selectAll || event.target.matches('[data-bulk-issue]')) updateBulkSelection();
      });
      bulkSelection.querySelector('[data-bulk-clear]').addEventListener('click', () => {
        selectAll.checked = false;
        selectAll.dispatchEvent(new Event('change', { bubbles: true }));
        selectAll.focus();
      });
      updateBulkSelection();
      window.addEventListener('pageshow', updateBulkSelection);
      bulkForm.addEventListener('submit', event => {
        if (selectedIssues().length) return;
        event.preventDefault();
        announce('Select at least one work item.', 4000);
        bulkIssues[0]?.focus();
      });
    }

    function selectRow(index, loadPreview, scroll = false) {
      if (!rows.length) return;
      const next = Math.max(0, Math.min(index, rows.length - 1));
      if (selectedIndex !== next) {
        rows[selectedIndex]?.removeAttribute('data-selected');
        previewLinks[selectedIndex]?.removeAttribute('aria-current');
        rows[next].setAttribute('data-selected', 'true');
        previewLinks[next]?.setAttribute('aria-current', 'true');
        selectedIndex = next;
      }
      const row = rows[selectedIndex];
      if (scroll) row.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      if (!loadPreview) return;
      const path = row.getAttribute('data-preview-url');
      if (path && preview) requestIssuePreview(path, preview, key => {
        const url = new URL(window.location.href);
        url.searchParams.set('selected', key);
        window.history.replaceState(window.history.state, '', url);
      });
    }

    const initialPreview = preview?.querySelector('[data-preview-key]')?.dataset.previewKey;
    selectRow(rows.findIndex(row => row.dataset.key === initialPreview), false);
    preview?.addEventListener('zzira:issue-preview', event => {
      const index = rows.findIndex(row => row.dataset.key === event.detail);
      if (index >= 0) selectRow(index, false);
    });
    const narrow = window.matchMedia('(max-width: 960px)');
    const returnButton = preview?.querySelector('[data-preview-return]');
    if (returnButton && rows.length) {
      returnButton.hidden = false;
      returnButton.addEventListener('click', () => previewLinks[selectedIndex]?.focus());
    }
    navigatorRoot.addEventListener('click', event => {
      const index = rowIndices.get(event.target.closest('[data-navigator-row]'));
      if (index === undefined) return;
      if (event.target.closest('[data-preview-link]')) {
        if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        selectRow(index, true);
        if (narrow.matches && preview) {
          preview.focus({ preventScroll: true });
          preview.scrollIntoView({ block: 'start' });
        }
      } else {
        selectRow(index, false);
      }
    });
    navigatorRoot.addEventListener('focusin', event => {
      const index = rowIndices.get(event.target.closest('[data-navigator-row]'));
      if (index !== undefined) selectRow(index, false);
    });

    document.addEventListener('keydown', (event) => {
      if (event.defaultPrevented || event.isComposing || modalIsOpen()) return;
      const target = event.target;
      if (event.key === 'Escape' && preview?.contains(target)) {
        previewLinks[selectedIndex]?.focus();
        return;
      }
      const typing = target instanceof Element && (target.matches('input, textarea, select') || target.closest('[contenteditable]'));
      if (typing || event.metaKey || event.ctrlKey || event.altKey || !rows.length) return;
      const key = event.key.toLocaleLowerCase();
      const navigatorFocused = target instanceof Element && Boolean(target.closest('[data-navigator]'));
      if (key === 'j' || (event.key === 'ArrowDown' && navigatorFocused)) {
        event.preventDefault();
        selectRow(selectedIndex + 1, true, true);
      } else if (key === 'k' || (event.key === 'ArrowUp' && navigatorFocused)) {
        event.preventDefault();
        selectRow(selectedIndex - 1, true, true);
      } else if (key === 'o' || (event.key === 'Enter' && target === navigatorRoot)) {
        event.preventDefault();
        const link = rows[selectedIndex].querySelector('.key-cell a');
        if (link) location.assign(link.href);
      }
    });

    const columnInputs = Array.from(document.querySelectorAll('[data-navigator-column]'));
    const knownColumns = new Set(columnInputs.map((input) => input.value));
    let visibleColumns = new Set(knownColumns);
    try {
      const storedColumns = storageGet('localStorage', 'zzira-navigator-columns');
      const saved = JSON.parse(storedColumns || 'null');
      if (Array.isArray(saved)) visibleColumns = new Set(saved.filter((column) => knownColumns.has(column)));
      else if (!storedColumns && window.matchMedia('(max-width: 680px)').matches) visibleColumns = new Set(['type']);
    } catch (_) {
      storageRemove('localStorage', 'zzira-navigator-columns');
    }
    function applyColumns() {
      columnInputs.forEach((input) => { input.checked = visibleColumns.has(input.value); });
      knownColumns.forEach((column) => {
        document.querySelectorAll(`[data-column="${CSS.escape(column)}"]`).forEach((cell) => {
          cell.hidden = !visibleColumns.has(column);
        });
      });
    }
    columnInputs.forEach((input) => {
      input.addEventListener('change', () => {
        if (input.checked) visibleColumns.add(input.value);
        else visibleColumns.delete(input.value);
        storageSet('localStorage', 'zzira-navigator-columns', JSON.stringify(Array.from(visibleColumns)));
        applyColumns();
      });
    });
    navigatorRoot.addEventListener('zzira:rows-changed', () => {
      const selected = rows[selectedIndex];
      selected?.removeAttribute('data-selected');
      previewLinks[selectedIndex]?.removeAttribute('aria-current');
      rows = Array.from(navigatorRoot.querySelectorAll('[data-navigator-row]:not([hidden])'));
      rowIndices = new Map(rows.map((row, index) => [row, index]));
      previewLinks = rows.map(row => row.querySelector('[data-preview-link]'));
      selectedIndex = -1;
      selectRow(rows.indexOf(selected), false);
      if (returnButton) returnButton.hidden = !rows.length;
      applyColumns();
    });
    applyColumns();
  }

  let activityFilter = 'comment';
  let activityOldestFirst = false;

  function applyActivityView(root) {
    const ledger = root.querySelector('[data-activity-ledger]');
    if (!ledger) return;
    const filterButtons = Array.from(root.querySelectorAll('[data-activity-filter]'));
    if (!filterButtons.some((button) => button.dataset.activityFilter === activityFilter)) activityFilter = 'comment';
    const appSelected = activityFilter.startsWith('app-');
    const nativePanel = root.querySelector('[data-native-activity-panel]');
    if (nativePanel) nativePanel.hidden = appSelected;
    root.querySelectorAll('[data-app-activity-panel]').forEach((panel) => {
      const selected = panel.dataset.appActivityPanel === activityFilter;
      panel.hidden = !selected;
      if (selected) {
        const frame = panel.querySelector('[data-app-frame-src]');
        if (frame && !frame.getAttribute('src')) frame.setAttribute('src', frame.dataset.appFrameSrc || '');
      }
    });
    const entries = Array.from(ledger.querySelectorAll('[data-activity-kind]'));
    const empty = ledger.querySelector('[data-activity-filter-empty]');
    let visible = 0;
    entries.forEach((entry) => {
      entry.hidden = activityFilter !== 'all' && entry.dataset.activityKind !== activityFilter;
      if (!entry.hidden) visible += 1;
    });
    entries.sort((left, right) => {
      const order = (left.dataset.created || '').localeCompare(right.dataset.created || '');
      return activityOldestFirst ? order : -order;
    }).forEach((entry) => ledger.insertBefore(entry, empty));
    if (empty) empty.hidden = visible !== 0 || entries.length === 0;
    filterButtons.forEach((button) => {
      button.setAttribute('aria-pressed', String(button.dataset.activityFilter === activityFilter));
    });
    const sortButton = root.querySelector('[data-activity-sort]');
    if (sortButton) {
      sortButton.hidden = appSelected;
      sortButton.setAttribute('aria-pressed', String(activityOldestFirst));
      sortButton.setAttribute('aria-label', activityOldestFirst ? 'Oldest first. Sort activity newest first' : 'Newest first. Sort activity oldest first');
      sortButton.textContent = activityOldestFirst ? 'Oldest first ↑' : 'Newest first ↓';
    }
  }

  function initIssueTriage(scope) {
    const root = (scope || document).querySelector('#issue-root');
    if (!root || root.dataset.triageReady) return;
    root.dataset.triageReady = '1';
    applyActivityView(root);
  }

  // Delegation keeps these controls interactive during the interval between
  // an HTMX root swap and its hydration event.
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (!target) return;
    const filter = target.closest('[data-activity-filter]');
    if (filter) {
      const root = filter.closest('#issue-root');
      if (!root) return;
      activityFilter = filter.dataset.activityFilter || 'all';
      applyActivityView(root);
      return;
    }
    const sort = target.closest('[data-activity-sort]');
    if (sort) {
      const root = sort.closest('#issue-root');
      if (!root) return;
      activityOldestFirst = !activityOldestFirst;
      applyActivityView(root);
    }
  });

  // A form whose screen has more than one tab shows them as tabs: one
  // panel at a time, with the arrow keys moving between them as ARIA asks.
  function selectFieldTab(list, index, focus = true) {
    const tabs = Array.from(list.querySelectorAll('[data-field-tab]'));
    tabs.forEach((tab, position) => {
      const selected = position === index;
      tab.setAttribute('aria-selected', selected ? 'true' : 'false');
      tab.tabIndex = selected ? 0 : -1;
      const panel = document.getElementById(tab.getAttribute('aria-controls') || '');
      if (panel) panel.hidden = !selected;
    });
    if (focus && tabs[index]) tabs[index].focus();
  }
  // Native validation reports every invalid control before focusing the
  // first one. Reveal only that first control's tab so later invalid fields
  // cannot hide it again during the same validation attempt.
  let revealingInvalidField = false;
  document.addEventListener('invalid', (event) => {
    if (revealingInvalidField || !(event.target instanceof HTMLElement)) return;
    revealingInvalidField = true;
    setTimeout(() => { revealingInvalidField = false; }, 0);
    const field = event.target;
    let ancestor = field.parentElement;
    while (ancestor) {
      if (ancestor.tagName === 'DETAILS') ancestor.open = true;
      ancestor = ancestor.parentElement;
    }
    const panel = field.closest('[role="tabpanel"]');
    if (!panel) return;
    const list = panel.parentElement?.querySelector('[role="tablist"]');
    if (!list) return;
    const tabs = Array.from(list.querySelectorAll('[data-field-tab]'));
    const index = tabs.findIndex(tab => tab.getAttribute('aria-controls') === panel.id);
    if (index >= 0) selectFieldTab(list, index);
  }, true);
  document.addEventListener('click', (event) => {
    const target = event.target;
    const tab = target instanceof Element ? target.closest('[data-field-tab]') : null;
    if (!tab) return;
    const list = tab.closest('[role="tablist"]');
    if (!list) return;
    event.preventDefault();
    selectFieldTab(list, Array.from(list.querySelectorAll('[data-field-tab]')).indexOf(tab));
  });
  document.addEventListener('keydown', (event) => {
    if (event.defaultPrevented) return;
    const target = event.target;
    const tab = target instanceof Element ? target.closest('[data-field-tab]') : null;
    if (!tab || !['ArrowRight', 'ArrowLeft', 'Home', 'End'].includes(event.key)) return;
    const list = tab.closest('[role="tablist"]');
    if (!list) return;
    const tabs = Array.from(list.querySelectorAll('[data-field-tab]'));
    const step = event.key === 'ArrowRight' ? 1 : -1;
    event.preventDefault();
    const index = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length - 1 :
      (tabs.indexOf(tab) + step + tabs.length) % tabs.length;
    selectFieldTab(list, index);
  });

  document.addEventListener('DOMContentLoaded', () => {
    initShell();
    refreshNotificationBadge(true);
    initBoardFilter();
    initBoardSettings();
    initNavigator();
    initIssueTriage(document);
    setSyncRail(navigator.onLine ? 'online' : 'offline', navigator.onLine ? 'Ready' : 'Offline', navigator.onLine ? 'Connected' : 'Showing local copy');
  });
  document.body.addEventListener('htmx:afterSettle', () => initIssueTriage(document));
  document.addEventListener('keydown', (event) => {
    if (event.defaultPrevented || modalIsOpen()) return;
    const target = event.target;
    const typing = target instanceof Element && (target.matches('input, textarea, select') || target.closest('[contenteditable]'));
    if (typing || event.metaKey || event.ctrlKey || event.altKey || event.key.toLocaleLowerCase() !== 'w') return;
    const watchButton = document.querySelector('#issue-root .watch-button');
    if (watchButton instanceof HTMLButtonElement) {
      event.preventDefault();
      watchButton.click();
    }
  });

  // The replica belongs to views that consume it. Starting one on the
  // post-login home page and immediately replacing it on /browse races two
  // OPFS access handles for the same database during navigation.
  const replicaView = document.body.hasAttribute('data-current-issue') ||
    document.body.hasAttribute('data-board');
  function replicaID() {
    const key = 'zzira-replica-id';
    const existing = storageGet('sessionStorage', key);
    if (existing) return existing;
    const id = crypto.randomUUID();
    storageSet('sessionStorage', key, id);
    return id;
  }
  const worker = replicaView && !staticDemo && typeof Worker === 'function'
    ? new Worker('/static/worker.js?v=70&replica=' + encodeURIComponent(replicaID()))
    : null;
  const banner = () => document.getElementById('sync-banner');
  let workerReady = false;
  let mutationAwaitingSync = false;
  let mutationMinSeq = 0;
  const pendingWorkerMessages = [];
  const pendingOfflineForms = new Map();

  // A page can be used before the SQLite/WASM worker finishes booting. Keep
  // commands until it advertises readiness instead of dropping the first
  // view or an offline edit on the floor.
  function postWorker(message) {
    if (!worker) return;
    if (!workerReady) {
      pendingWorkerMessages.push(message);
      return;
    }
    worker.postMessage(message);
  }

  // HTML returned by the Go renderer is inserted outside HTMX's own swap
  // machinery. Hydrate it explicitly so forms in replica renders and fetched
  // dialogs keep their hx-* behavior (including the offline outbox hook).
  function hydrate(scope) {
    if (!scope) return;
    if (window.htmx) window.htmx.process(scope);
    initRichEditors(scope);
    initBoard(scope);
    initModals(scope);
    initIssueTriage(scope);
  }

  let modalReturnFocus = null;
  let modalReturnFocusSelector = '';
  let editRequest = null;
  const modalInertState = new Map();
  function setBackgroundInert(inert) {
    Array.from(document.body.children).forEach((child) => {
      if (child.id === 'modal-root') return;
      if (inert) {
        if (!modalInertState.has(child)) modalInertState.set(child, child.inert);
        child.inert = true;
      } else if (modalInertState.has(child)) {
        child.inert = modalInertState.get(child);
        modalInertState.delete(child);
      }
    });
  }
  function modalFocusable(modal) {
    return Array.from(modal.querySelectorAll('a[href], button, input, select, textarea, summary, [contenteditable], [tabindex]'))
      .filter((element) => element.tabIndex >= 0 && !element.matches(':disabled') &&
        !element.closest('[inert]') && element.getClientRects().length > 0 &&
        getComputedStyle(element).visibility !== 'hidden');
  }
  function initModals(scope) {
    const root = scope || document;
    const modal = root.querySelector ? root.querySelector('.modal[role="dialog"]') : null;
    if (!modal || modal.dataset.ready) return;
    // Wire field refreshes before exposing readiness: HTMX's native settle
    // task can run after the dialog is already visible and accepting input.
    if (window.htmx) window.htmx.process(modal);
    modal.dataset.ready = '1';
    const createForm = modal.querySelector('.create-context')?.closest('form');
    if (createForm) {
      createForm.dataset.metadataProject = createForm.elements.namedItem('project').value;
      createForm.dataset.metadataIssueType = createForm.elements.namedItem('issuetype').value;
    }
    setBackgroundInert(true);
    root.querySelectorAll('[data-modal-backdrop]').forEach((backdrop) => {
      backdrop.addEventListener('click', () => window.zzira.closeModal());
    });
    modal.addEventListener('keydown', (event) => {
      if (event.isComposing) return;
      if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); window.zzira.closeModal(); return; }
      if (event.key !== 'Tab') return;
      const targets = modalFocusable(modal);
      if (!targets.length) { event.preventDefault(); modal.focus(); return; }
      const first = targets[0], last = targets[targets.length - 1];
      const outsideOrder = !targets.includes(document.activeElement);
      if (event.shiftKey && (document.activeElement === first || outsideOrder)) { event.preventDefault(); last.focus(); }
      if (!event.shiftKey && (document.activeElement === last || outsideOrder)) { event.preventDefault(); first.focus(); }
    });
    const focusable = modalFocusable(modal);
    const autofocus = focusable.find(element => element.hasAttribute('autofocus')) ||
      focusable.find(element => element.matches('input, select, textarea')) || focusable[0] || modal;
    autofocus.focus();
  }

  function setModalHTML(content) {
    const root = document.getElementById('modal-root');
    if (!root || !modalIsOpen()) return;
    if (typeof content === 'string') root.innerHTML = content;
    else root.replaceChildren(content);
    root.style.display = 'block';
    initModals(root);
    if (!navigator.onLine) {
      root.querySelectorAll('form[hx-post], form[hx-delete]').forEach((form) => {
        const path = form.getAttribute('hx-post') || form.getAttribute('hx-delete');
        form.setAttribute('data-outbox-path', path);
        form.removeAttribute('hx-post');
        form.removeAttribute('hx-delete');
        // This is an offline command form, not an HTMX form with an error
        // handler. Bind its submit control directly before hydration so one
        // user action produces one outbox command.
        const queue = (event) => {
          event.preventDefault();
          event.stopImmediatePropagation();
          queueOfflineForm(form);
        };
        form.addEventListener('submit', queue);
        form.querySelectorAll('button[type="submit"]').forEach((button) => {
          button.addEventListener('click', queue, true);
        });
      });
    }
    hydrate(root);
  }

  function currentIssueId() {
    return document.body.getAttribute('data-current-issue') || '';
  }

  function currentIssueKey() {
    const el = document.querySelector('.issue-view');
    return el ? el.getAttribute('data-issue-key') : '';
  }

  window.__bannerLog = [];
  let announcementTimer = 0;
  function announce(text, ms) {
    window.__bannerLog.push(text);
    if (window.__bannerLog.length > 100) window.__bannerLog.shift();
    const el = banner();
    if (!el) return;
    clearTimeout(announcementTimer);
    el.textContent = text;
    el.hidden = false;
    if (ms) announcementTimer = setTimeout(() => { el.hidden = true; }, ms);
  }

  let outboxState = { pending: 0, refusedStatus: 0 };
  let exportRequested = false;
  function showOutboxState() {
    let panel = document.getElementById('offline-recovery');
    if (outboxState.refusedStatus && !panel) {
      panel = document.createElement('section');
      panel.id = 'offline-recovery';
      panel.className = 'offline-recovery';
      panel.setAttribute('aria-label', 'Offline save recovery');
      const message = document.createElement('p');
      message.dataset.recoveryMessage = '';
      panel.append(message);
      const download = document.createElement('button');
      download.type = 'button';
      download.className = 'btn';
      download.textContent = 'Download queued drafts';
      download.addEventListener('click', () => {
        exportRequested = true;
        worker.postMessage({ type: 'export-outbox' });
      });
      const retry = document.createElement('button');
      retry.type = 'button';
      retry.className = 'btn';
      retry.dataset.recoveryRetry = '';
      retry.textContent = 'Retry refused save';
      retry.addEventListener('click', () => {
        retry.disabled = true;
        worker.postMessage({ type: 'retry-outbox' });
      });
      panel.append(download, retry);
      const main = document.getElementById('main-content');
      if (main) main.prepend(panel);
    }
    if (panel) {
      panel.hidden = !outboxState.refusedStatus;
      panel.querySelector('[data-recovery-message]').textContent =
        'The server refused a save (HTTP ' + outboxState.refusedStatus + '). ' +
        outboxState.pending + ' queued draft(s) remain on this device. Local changes are not saved on the server. ' +
        'Download them for review, then retry after resolving the refusal. Later saves are paused.';
      panel.querySelector('[data-recovery-retry]').disabled = offlineMode || !navigator.onLine;
    }
    if (outboxState.refusedStatus) {
      announce('Save needs attention — queued drafts retained', 0);
      setSyncRail('offline', 'Save needs attention', outboxState.pending + ' retained draft(s)');
    } else if (outboxState.pending) {
      const offline = offlineMode || !navigator.onLine;
      announce((offline ? 'offline — queued' : 'Changes pending') + ' (' + outboxState.pending + ')', 0);
      setSyncRail(offline ? 'offline' : 'syncing', offline ? 'Queued offline' : 'Changes pending', outboxState.pending + ' queued');
    }
  }

  if (worker) worker.onmessage = (e) => {
    const msg = e.data || {};
    switch (msg.type) {
      case 'ready':
        workerReady = true;
        while (pendingWorkerMessages.length) worker.postMessage(pendingWorkerMessages.shift());
        announce('local sync ready (renderer ' + (msg.renderer || '?') + ')', 2500);
        setSyncRail('syncing', 'Syncing', 'Opening local replica');
        pushView();
        break;
      case 'synced':
        sawSync = true;
        outboxState = { pending: Number(msg.pending) || 0, refusedStatus: Number(msg.refusedStatus) || 0 };
        if (mutationAwaitingSync && mutationMinSeq > 0 && msg.seq >= mutationMinSeq) {
          mutationAwaitingSync = false;
          mutationMinSeq = 0;
          pendingRootHtml = null;
        }
        if (!outboxState.pending && msg.caughtUp !== false) {
          announce('synced \u00b7 seq ' + msg.seq, 1500);
          setSyncRail('online', 'Synced', 'Sequence ' + msg.seq);
        } else if (!outboxState.pending) {
          announce('Syncing — receiving server updates', 0);
          setSyncRail('syncing', 'Syncing', 'Receiving server updates');
        }
        showOutboxState();
        if (msg.caughtUp !== false) refreshBoardRegion(Number(msg.seq));
        refreshNotificationBadge();
        break;
      case 'outbox-state': {
        const hadPending = outboxState.pending > 0;
        outboxState = { pending: Number(msg.pending) || 0, refusedStatus: Number(msg.refusedStatus) || 0 };
        if (hadPending && !outboxState.pending) {
          announce('Confirming saved changes with the server', 0);
          setSyncRail('syncing', 'Confirming saves', 'Waiting for server state');
        }
        showOutboxState();
        break;
      }
      case 'outbox-export': {
        if (!exportRequested) break;
        exportRequested = false;
        const commands = (msg.commands || []).map(command => ({
          ...command, fields: Array.from(new URLSearchParams(command.body || '').entries()),
        }));
        const url = URL.createObjectURL(new Blob([JSON.stringify({ version: 1, commands }, null, 2)], { type: 'application/json' }));
        const link = document.createElement('a');
        link.href = url;
        link.download = 'zzira-queued-drafts.json';
        document.body.append(link);
        link.click();
        link.remove();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
        break;
      }
      case 'queued':
        finishOfflineForm(msg.requestId);
        announce('offline \u2014 queued (' + msg.size + ')', 4000);
        setSyncRail('offline', 'Queued offline', msg.size + ' pending');
        break;
      case 'queue-error':
        finishOfflineForm(msg.requestId, msg.message || 'The change could not be saved offline. Try again.');
        announce(msg.message || 'The change could not be saved offline.', 5000);
        setSyncRail('offline', 'Save needs attention', 'Your change was not queued');
        pushView();
        break;
      case 'offline':
        announce('offline \u2014 showing local copy', 4000);
        setSyncRail('offline', 'Offline', 'Showing local copy');
        showOutboxState();
        break;
      case 'revoked':
        worker.terminate();
        storageRemove('sessionStorage', 'zzira-replica-id');
        if (navigator.serviceWorker.controller) {
          navigator.serviceWorker.controller.postMessage({ type: 'CLEAR_PRIVATE_CACHE' });
        }
        location.replace('/signed-out');
        break;
      case 'html':
        // Keep the online server view until the first sync. An offline
        // cached page can contain an older server root: the local replica
        // must replace it so queued edits remain visible after a reload.
        if (!sawSync && !offlineMode && navigator.onLine && document.querySelector('.issue-view#issue-root')) break;
        if (msg.issueId && msg.issueId === currentIssueId()) {
          if (!offlineMode && navigator.onLine) {
            const key = currentIssueKey();
            if (!key) break;
            // A render that started before a newer one landed is out of date
            // by the time it arrives, and must not replace it.
            const startedAt = rootRenderCount;
            fetch('/browse/' + encodeURIComponent(key), { headers: { 'HX-Request': 'true' } })
              .then((response) => {
                if (!response.ok) throw new Error('HTTP ' + response.status);
                return response.text();
              })
              .then((html) => {
                if (rootRenderCount !== startedAt) return;
                applyRootHtml(html);
              })
              .catch(() => { /* a later sync or reconnect will retry */ });
          } else {
            applyRootHtml(msg.html);
          }
        }
        break;
      case 'info':
        announce('worker: ' + (msg.message || ''), 4000);
        break;
      case 'dialog-html':
        setModalHTML(msg.html);
        break;
      case 'error':
        if (/^worker(:| rejection:)/.test(msg.message || '')) {
          workerReady = false;
          for (const requestId of pendingOfflineForms.keys()) {
            finishOfflineForm(requestId, 'Offline saving stopped. Your draft is still here; copy it before reloading.');
          }
        }
        mutationAwaitingSync = false;
        mutationMinSeq = 0;
        pendingRootHtml = null;
        announce('sync error: ' + (msg.message || 'unknown'), 5000);
        setSyncRail('offline', 'Sync needs attention', msg.message || 'Unknown error');
        break;
    }
  };

  let pendingRootHtml = null;
  let sawSync = false;
  let offlineMode = !navigator.onLine;

  // applyRootHtml swaps in a re-render unless the user is typing inside the
  // issue view; in that case it is deferred until focus leaves (no clobbered
  // edits, no lost renders).
  function seqOf(html) {
    const m = /data-seq="(\d+)"/.exec(html);
    return m ? Number(m[1]) : 0;
  }
  function seqOfDom() {
    const el = document.querySelector('#issue-root');
    return el ? Number(el.getAttribute('data-seq') || 0) : 0;
  }
  // Both saves and replica updates replace these panels. Keep each panel's
  // open/closed state by identity, including a composer the person closed.
  function issueSections() {
    const root = document.getElementById('issue-root');
    if (!root) return [];
    return Array.from(root.querySelectorAll('details[data-issue-section]')).map((details) => ({
      key: details.dataset.issueSection,
      open: details.open,
      focused: details.querySelector('summary') === document.activeElement,
      tabs: Array.from(details.querySelectorAll('[role="tablist"]')).map((list) => list.querySelector('[data-field-tab][aria-selected="true"]')?.id).filter(Boolean),
    }));
  }
  function restoreIssueSections(sections) {
    const root = document.getElementById('issue-root');
    if (!root) return;
    const states = new Map(sections.map((section) => [section.key, section]));
    root.querySelectorAll('details[data-issue-section]').forEach((details) => {
      const state = states.get(details.dataset.issueSection);
      if (!state) return;
      details.open = state.open;
      details.querySelectorAll('[role="tablist"]').forEach((list) => {
        const tabs = Array.from(list.querySelectorAll('[data-field-tab]'));
        const index = tabs.findIndex((tab) => state.tabs.includes(tab.id));
        if (index >= 0) selectFieldTab(list, index, false);
      });
      if (state.focused && document.activeElement === document.body) {
        details.querySelector('summary')?.focus({ preventScroll: true });
      }
    });
  }
  // rootRenderCount counts how many times the work item view has been
  // replaced, so a slower render can tell that a newer one has already landed.
  let rootRenderCount = 0;
  function replaceIssueRoot(root, html) {
    const sections = issueSections();
    root.outerHTML = html;
    restoreIssueSections(sections);
    rootRenderCount++;
  }
  // A save answers with the whole work item view, so it replaces the boxes of
  // every other field with the server's values -- including one somebody is
  // part way through filling in. What is typed and not yet sent is carried
  // across the swap; what was sent is not, because the answer is the truth
  // about it.
  let typedBeforeSwap = null;
  document.body.addEventListener('htmx:configRequest', (event) => {
    const form = event.detail && event.detail.elt && event.detail.elt.closest && event.detail.elt.closest('form');
    if (form) form.removeAttribute('data-dirty');
  });
  // A field is found again after the swap by its own id where it has one,
  // and otherwise by the form it belongs to and its name -- a comment's
  // hidden document field has no id, and losing it sends an empty comment.
  function formKey(form) {
    const transition = form.querySelector('input[name="transition"]');
    return 'form:' + (form.getAttribute('action') || form.id || '') + (transition ? ':transition:' + encodeURIComponent(transition.value) : '');
  }
  function typedFieldValue(field) {
    return field instanceof HTMLSelectElement && field.multiple
      ? Array.from(field.selectedOptions, (option) => option.value)
      : field.value;
  }
  function restoreTypedField(field, value) {
    if (field instanceof HTMLSelectElement && field.multiple && Array.isArray(value)) {
      let changed = false;
      for (const option of field.options) {
        const selected = value.includes(option.value);
        if (option.selected !== selected) {
          option.selected = selected;
          changed = true;
        }
      }
      return changed;
    }
    if (field.value === value) return false;
    field.value = value;
    return true;
  }
  function typedValues(root) {
    const typed = {};
    root.querySelectorAll('form[data-dirty="true"]').forEach((form) => {
      const key = formKey(form);
      form.querySelectorAll('input[id], textarea[id], select[id]').forEach((field) => {
        typed['#' + field.id] = typedFieldValue(field);
      });
      form.querySelectorAll('input[name]:not([id]), textarea[name]:not([id]), select[name]:not([id])').forEach((field) => {
        typed[key + '|name:' + field.name] = typedFieldValue(field);
      });
      // A rich editor holds what was written as nodes rather than as a value,
      // so the nodes themselves are kept: reading them back as markup would
      // mean parsing the page's own text as HTML again.
      form.querySelectorAll('[data-rich-editor]').forEach((editor, index) => {
        typed[key + '|rich:' + index] = editor.cloneNode(true);
      });
    });
    return typed;
  }
  function restoreTyped(typed) {
    if (!typed) return;
    Object.keys(typed).forEach((key) => {
      if (key.startsWith('#')) {
        const field = document.getElementById(key.slice(1));
        if (!field || !restoreTypedField(field, typed[key])) return;
        const form = field.closest('form');
        if (form) form.dataset.dirty = 'true';
        return;
      }
      const [formPart, fieldPart] = key.split('|');
      const form = Array.from(document.querySelectorAll('#issue-root form')).find((candidate) => formKey(candidate) === formPart);
      if (!form) return;
      if (fieldPart.startsWith('name:')) {
        const field = form.querySelector(`[name="${fieldPart.slice('name:'.length)}"]:not([id])`);
        if (!field || !restoreTypedField(field, typed[key])) return;
        form.dataset.dirty = 'true';
        return;
      }
      const editors = form.querySelectorAll('[data-rich-editor]');
      const editor = editors[Number(fieldPart.slice('rich:'.length))];
      const kept = typed[key];
      // Comparing what each holds, so a form is only called dirty again when
      // the swap really did lose something. Reading the markup is safe; it is
      // writing it back that would mean parsing the page's text as HTML.
      if (!editor || !kept || editor.innerHTML === kept.innerHTML) return;
      // A fresh clone each time, so the same snapshot can be put back twice.
      editor.replaceChildren(...kept.cloneNode(true).childNodes);
      form.dataset.dirty = 'true';
    });
  }

  let sectionsBeforeSwap = null;
  document.body.addEventListener('htmx:beforeSwap', (event) => {
    const detail = event.detail;
    const target = detail.target;
    if (target?.id === 'modal-root' && !modalIsOpen()) {
      detail.shouldSwap = false;
      return;
    }
    // A form that refuses what was typed answers 400 with the form again and
    // the reason. htmx drops error responses, so say that an HTML-bodied 400
    // is an answer to show: without this the refusal is silence, and somebody
    // presses the button again expecting something to happen. A plain-text
    // 400 is still an error, and is still left alone.
    const xhr = detail.xhr;
    if (xhr && xhr.status === 400 && (xhr.getResponseHeader('Content-Type') || '').startsWith('text/html')) {
      detail.shouldSwap = true;
      detail.isError = false;
    }
    const holder = target && (target.id === 'issue-view-holder' || target.id === 'issue-root');
    const view = holder ? document.getElementById('issue-root') : null;
    typedBeforeSwap = view ? typedValues(view) : null;
    sectionsBeforeSwap = holder ? issueSections() : null;
  });
  document.body.addEventListener('htmx:afterSwap', (event) => {
    const swapped = event.detail && event.detail.target;
    if (swapped && (swapped.id === 'issue-root' || swapped.id === 'issue-view-holder' || swapped.querySelector && swapped.querySelector('#issue-root'))) {
      rootRenderCount++;
      // A render held back while somebody was typing is a picture of the work
      // item taken before the save that just landed. It is not a later view
      // of anything: drop it rather than letting it undo what was saved.
      pendingRootHtml = null;
    }
    restoreTyped(typedBeforeSwap);
    typedBeforeSwap = null;
    if (!sectionsBeforeSwap) return;
    restoreIssueSections(sectionsBeforeSwap);
    sectionsBeforeSwap = null;
  });

  function applyRootHtml(html) {
    const root = document.getElementById('issue-root');
    if (!root) return;
    const active = document.activeElement;
    const editing = active && root.contains(active) &&
      (active.closest('[contenteditable]') ||
       ['INPUT', 'TEXTAREA', 'SELECT'].includes(active.tagName));
    // A sync can arrive between filling a field and clicking its submit
    // button. Focus has moved by then, but replacing the root would still
    // erase the user's command before HTMX can send it.
    const dirtyForm = root.querySelector('form[data-dirty="true"]');
    // Also defer if the create/edit dialog is open (the user is mid-edit)
    const modalOpen = root.style.display === 'block' ||
      (document.getElementById('modal-root') && document.getElementById('modal-root').style.display === 'block');
    if (editing || dirtyForm || modalOpen || mutationAwaitingSync || pointerHeld) { pendingRootHtml = html; return; }
    if (root.outerHTML === html) { pendingRootHtml = null; return; } // no-op render
    const incomingSeq = seqOf(html);
    if (incomingSeq > 0 && incomingSeq < seqOfDom()) {
      pendingRootHtml = null;
      return; // stale replica render: the DOM already has newer data
    }
    const typed = typedValues(root);
    replaceIssueRoot(root, html);
    restoreTyped(typed);
    pendingRootHtml = null;
    hydrate(document.getElementById('issue-root'));
  }

  // A press in progress is somebody pressing a button. Replacing the view
  // under their finger takes the button away before the press finishes, and
  // the thing they asked for never happens.
  let pointerHeld = false;
  document.addEventListener('pointerdown', () => { pointerHeld = true; }, true);
  ['pointerup', 'pointercancel'].forEach((event) => document.addEventListener(event, () => {
    pointerHeld = false;
    if (!pendingRootHtml) return;
    const held = pendingRootHtml;
    // After the click the press turns into, so a held render never lands
    // between the two.
    setTimeout(() => {
      if (pendingRootHtml === held) applyRootHtml(held);
    }, 0);
  }, true));
  // Focus leaving a field is not the same as somebody having finished: it is
  // also what happens on the way to the next one. A held render waits until
  // the focus has settled away from the work item view, and any landing back
  // inside it calls the render off, because replacing the view under somebody
  // moving through it takes what they are typing with it.
  let settleTimer = 0;
  document.addEventListener('focusin', (event) => {
    const root = document.getElementById('issue-root');
    if (settleTimer && root && event.target instanceof Node && root.contains(event.target)) {
      clearTimeout(settleTimer);
      settleTimer = 0;
    }
  });
  document.addEventListener('focusout', () => {
    if (!pendingRootHtml || pointerHeld) return;
    const held = pendingRootHtml;
    if (settleTimer) clearTimeout(settleTimer);
    settleTimer = setTimeout(() => {
      settleTimer = 0;
      if (pendingRootHtml !== held) return;
      applyRootHtml(held);
    }, 250);
  });

  document.addEventListener('input', (event) => {
    const target = event.target;
    if (!target || !target.closest) return;
    const root = target.closest('#issue-root');
    const form = target.closest('form');
    if (root && form) form.dataset.dirty = 'true';
  }, true);

  // An idle sync reuses the same checkpoint. Keep the existing board and
  // coalesce changes that arrive while a newer fragment is loading.
  let boardSequence = -1;
  let requestedBoardSequence = -1;
  let boardRefreshPending = false;
  async function refreshBoardRegion(sequence) {
    const boardID = document.body.dataset.board;
    if (!boardID || !Number.isFinite(sequence)) return;
    requestedBoardSequence = Math.max(requestedBoardSequence, sequence);
    const board = document.getElementById('board');
    if (boardRefreshPending || requestedBoardSequence <= boardSequence || !navigator.onLine ||
        !board || board.dataset.movePending || board.contains(document.activeElement) || board.querySelector('.is-grabbed, .sortable-chosen')) return;
    boardRefreshPending = true;
    const requested = requestedBoardSequence;
    try {
      const response = await fetch(`/board/${encodeURIComponent(boardID)}/fragment${window.location.search}`, { redirect: 'error' });
      if (!response.ok) return;
      const html = await response.text();
      if (board.isConnected && !board.dataset.movePending && !board.contains(document.activeElement) && !board.querySelector('.is-grabbed, .sortable-chosen')) {
        board.outerHTML = html;
        initBoard(document);
        const filter = document.querySelector('[data-board-filter]');
        if (filter?.value) filter.dispatchEvent(new Event('input'));
        boardSequence = requested;
      }
    } catch (_) {
      // The next sync can retry a request that failed during a disconnect.
    } finally {
      boardRefreshPending = false;
      if (boardSequence === requested && requestedBoardSequence > requested) {
        refreshBoardRegion(requestedBoardSequence);
      }
    }
  }

  function pushView() {
    const issue = document.querySelector('.issue-view');
    if (!issue) return;
    const issueId = issue.getAttribute('data-issue-id');
    if (!issueId) return;
    // Seed the worker with the SSR issue before its first network sync. This
    // is the explicit hand-off that makes an immediate offline edit possible.
    postWorker({
      type: 'seed-view',
      issue: {
        id: issueId,
        key: issue.getAttribute('data-issue-key') || '',
        summary: (issue.querySelector('.issue-summary') || {}).textContent || '',
        description: (issue.querySelector('.issue-description') || {}).textContent || '',
      },
    });
    postWorker({ type: 'view', issueId });
  }
  document.addEventListener('DOMContentLoaded', pushView);
  document.body.addEventListener('htmx:afterSettle', pushView);
  // Bind focus containment as soon as the dialog is visible; keyboard input
  // can arrive before HTMX's delayed settle event.
  document.body.addEventListener('htmx:afterSwap', () => initModals(document));

  // ---- Outbox: intercept command forms when offline ----
  const KIND_BY_PATH = [
    [/\/comments$/, 'comment'],
    [/\/transition$/, 'transition'],
    [/\/edit$/, 'edit'],
  ];

  function outboxKind(path) {
    for (const [re, kind] of KIND_BY_PATH) {
      if (re.test(path)) return kind;
    }
    return null;
  }

  function queueOfflineForm(form) {
    const path = form.getAttribute('data-outbox-path') || form.getAttribute('hx-post') || form.getAttribute('hx-delete');
    const kind = outboxKind(path || '');
    if (!kind) return false;
    if (form.hasAttribute('data-offline-pending')) return false;
    if (!form.reportValidity()) return false;
    if (!workerReady) {
      offlineFormError(form, 'Offline saving is not ready yet. Wait a moment, then try again.');
      return false;
    }
    form.querySelector('[data-offline-save-error]')?.remove();
    const body = new URLSearchParams(new FormData(form)).toString();
    const requestId = crypto.randomUUID();
    const controls = Array.from(form.querySelectorAll('input, select, textarea, button')).filter(control => !control.disabled);
    controls.forEach(control => { control.disabled = true; });
    form.setAttribute('data-offline-pending', requestId);
    form.setAttribute('aria-busy', 'true');
    pendingOfflineForms.set(requestId, { form, controls });
    postWorker({ type: 'enqueue', requestId, method: 'POST', path, body, kind });
    return true;
  }

  function offlineFormError(form, message) {
    let error = form.querySelector('[data-offline-save-error]');
    if (!error) {
      error = document.createElement('p');
      error.className = 'error';
      error.setAttribute('data-offline-save-error', '');
      error.setAttribute('role', 'alert');
      form.append(error);
    }
    error.textContent = message;
  }

  function finishOfflineForm(requestId, error) {
    const pending = pendingOfflineForms.get(requestId);
    if (!pending) return;
    pendingOfflineForms.delete(requestId);
    const { form, controls } = pending;
    controls.forEach(control => { control.disabled = false; });
    form.removeAttribute('data-offline-pending');
    form.removeAttribute('aria-busy');
    if (!form.isConnected) return;
    if (error) {
      offlineFormError(form, error);
    } else if (form.closest('[role="dialog"]')) {
      window.zzira.closeModal();
      pushView();
    }
  }

  // Catch native submits as well as HTMX requests. This is important during
  // first-load offline transitions, when a dialog can exist before HTMX has
  // had a chance to process its dynamically inserted form.
  document.addEventListener('submit', (evt) => {
    const form = evt.target;
    if (!(form instanceof HTMLFormElement) || (!offlineMode && navigator.onLine)) return;
    const path = form.getAttribute('data-outbox-path') || form.getAttribute('hx-post') || form.getAttribute('hx-delete');
    if (!outboxKind(path || '')) return;
    evt.preventDefault();
    evt.stopPropagation();
    queueOfflineForm(form);
  }, true);

  document.body.addEventListener('htmx:beforeRequest', (evt) => {
    const elt = evt.detail.elt;
    if (!elt || elt.tagName !== 'FORM') return;
    if (!offlineMode && navigator.onLine) {
      mutationAwaitingSync = true;
      // An initial sync may already be in flight. Its acknowledgement must
      // not be mistaken for acknowledgement of the command about to commit.
      mutationMinSeq = Number.MAX_SAFE_INTEGER;
      return; // online: let htmx do its thing
    }
    const path = elt.getAttribute('data-outbox-path') || elt.getAttribute('hx-post') || elt.getAttribute('hx-delete');
    if (!outboxKind(path || '')) return; // reads fail naturally offline
    evt.preventDefault();
    evt.stopPropagation();
    queueOfflineForm(elt);
  }, true);

  window.addEventListener('online', () => {
    offlineMode = false;
    refreshNotificationBadge();
    if (!worker) {
      setSyncRail('online', 'Ready', 'Connected');
      return;
    }
    announce('back online \u2014 syncing\u2026', 2000);
    setSyncRail('syncing', 'Back online', 'Syncing changes');
    // Reconnection is a protocol event, not an opportunity to wait for the
    // next maintenance tick. This message follows buffered offline commands.
    postWorker({ type: 'network-state', online: true });
    postWorker({ type: 'sync-now' });
    showOutboxState();
  });
  window.addEventListener('offline', () => {
    offlineMode = true;
    postWorker({ type: 'network-state', online: false });
    setSyncRail('offline', 'Offline', 'Showing local copy');
    showOutboxState();
  });

  // ---- Modal helpers ----
  const pendingUIActions = Array.isArray(window.zzira?._pending)
    ? window.zzira._pending.slice()
    : [];
  window.zzira = {
    loadIssuePreview,
    setModalHTML,
    openModal(trigger) {
      const root = document.getElementById('modal-root');
      modalReturnFocus = trigger instanceof HTMLElement ? trigger : document.activeElement;
      modalReturnFocusSelector = modalReturnFocus instanceof HTMLElement && modalReturnFocus.id
        ? '#' + CSS.escape(modalReturnFocus.id) : '';
      if (root) root.style.display = 'block';
    },
    closeModal() {
      if (document.querySelector('#modal-root form[data-offline-pending]')) {
        announce('Saving your change offline…', 2000);
        return;
      }
      if (editRequest) { editRequest.abort(); editRequest = null; }
      const root = document.getElementById('modal-root');
      if (root) { root.style.display = 'none'; root.innerHTML = ''; }
      setBackgroundInert(false);
      const returnReference = modalReturnFocus;
      const returnSelector = modalReturnFocusSelector;
      const restoreFocus = () => {
        const target = returnReference instanceof HTMLElement && returnReference.isConnected
          ? returnReference
          : (returnSelector ? document.querySelector(returnSelector) : null);
        if (target instanceof HTMLElement) target.focus();
      };
      restoreFocus();
      // A deferred replica render may replace the issue fragment as the
      // dialog closes. Restore against its stable trigger once that swap has
      // had a chance to complete as well.
      setTimeout(restoreFocus, 0);
      modalReturnFocus = null;
      modalReturnFocusSelector = '';
    },
    openEdit(key, trigger) {
      const root = document.getElementById('modal-root');
      if (!root) return;
      if (editRequest) editRequest.abort();
      modalReturnFocus = trigger instanceof HTMLElement ? trigger : document.activeElement;
      modalReturnFocusSelector = '#edit-issue-button';
      // Mark the modal region as active before the asynchronous renderer
      // responds so a replica refresh cannot replace the return-focus target.
      root.style.display = 'block';
      // The replica owns offline commands. Request its locally rendered dialog
      // instead of relying on an SSR-only template that a replica render can
      // replace.
      if (!navigator.onLine) {
        const issueId = currentIssueId();
        if (!worker || !issueId) {
          root.style.display = 'none';
          announce('offline editing is unavailable for this view', 4000);
          return;
        }
        postWorker({ type: 'edit-dialog', issueId });
        return;
      }
      setModalHTML(`<div class="modal-backdrop" data-modal-backdrop aria-hidden="true"></div>
        <div class="modal" role="dialog" aria-modal="true" aria-labelledby="edit-loading-title" tabindex="-1">
          <div class="modal-header"><h2 id="edit-loading-title">Loading issue editor</h2>
            <button type="button" class="icon-button modal-close" onclick="window.zzira.closeModal()" aria-label="Close dialog">×</button></div>
          <p data-edit-loading-status role="status">Loading the issue fields…</p>
          <div class="project-form-actions"><button class="btn" type="button" onclick="window.zzira.closeModal()">Cancel</button></div>
        </div>`);
      const request = new AbortController();
      editRequest = request;
      let timedOut = false;
      const deadline = setTimeout(() => { timedOut = true; request.abort(); }, 15000);
      fetch(`/issues/${encodeURIComponent(key)}/edit`, { signal: request.signal, redirect: 'error' }).then(async response => {
        if (!response.ok) throw new Error('HTTP ' + response.status);
        const html = await response.text();
        const fragment = new DOMParser().parseFromString(html, 'text/html');
        const dialog = fragment.querySelector('.modal[role="dialog"]');
        const form = dialog?.querySelector('form');
        if (form?.getAttribute('hx-post') !== `/issues/${encodeURIComponent(key)}/edit`) throw new Error('Invalid editor');
        return html;
      }).then(html => {
        if (editRequest !== request) return;
        editRequest = null;
        setModalHTML(html);
      }).catch(() => {
        if (editRequest !== request) return;
        editRequest = null;
        const status = root.querySelector('[data-edit-loading-status]');
        if (!status) return;
        root.querySelector('#edit-loading-title').textContent = 'Could not open issue editor';
        status.setAttribute('role', 'alert');
        status.setAttribute('tabindex', '-1');
        status.className = 'form-error';
        status.textContent = timedOut
          ? 'Loading took too long. Try again or cancel to return to the issue.'
          : 'Could not load the issue fields. Check your connection or sign in again, then retry.';
        const retry = document.createElement('button');
        retry.type = 'button';
        retry.className = 'btn btn-primary';
        retry.textContent = 'Retry';
        retry.addEventListener('click', () => window.zzira.openEdit(key, modalReturnFocus));
        root.querySelector('.project-form-actions').prepend(retry);
        status.focus();
      }).finally(() => clearTimeout(deadline));
    }
  };
  pendingUIActions.forEach(([name, args]) => {
    const trigger = args[args.length - 1];
    if (trigger instanceof HTMLElement && !trigger.isConnected) return;
    if (name === 'activate') {
      if (trigger instanceof HTMLElement) trigger.click();
      return;
    }
    const handler = window.zzira[name];
    if (typeof handler === 'function') handler(...args);
  });

  // ---- Rich editor: contenteditable + DOM → ADF ----
  function adfText(text, marks) {
    if (!text) return null;
    const node = { type: 'text', text };
    if (marks && marks.length) node.marks = marks;
    return node;
  }

  function marksFromNode(el, inherited) {
    const marks = (inherited || []).slice();
    const tag = el.tagName;
    if (tag === 'STRONG' || tag === 'B') marks.push({ type: 'strong' });
    if (tag === 'EM' || tag === 'I') marks.push({ type: 'em' });
    if (tag === 'U') marks.push({ type: 'underline' });
    if (tag === 'S' || tag === 'STRIKE' || tag === 'DEL') marks.push({ type: 'strike' });
    if (tag === 'CODE') marks.push({ type: 'code' });
    if (tag === 'A') marks.push({ type: 'link', attrs: { href: el.getAttribute('href') || '#' } });
    return marks;
  }

  function serializeInline(nodes, marks, out) {
    nodes.forEach((n) => {
      if (n.nodeType === Node.TEXT_NODE) {
        const t = adfText(n.textContent, marks);
        if (t) out.push(t);
      } else if (n.nodeType === Node.ELEMENT_NODE) {
        if (n.tagName === 'BR') { out.push({ type: 'hardBreak' }); return; }
        if (n.dataset.mentionId) { out.push({ type: 'mention', attrs: { id: n.dataset.mentionId, text: n.textContent } }); return; }
        serializeInline(n.childNodes, marksFromNode(n, marks), out);
      }
    });
  }

  function serializeBlock(el) {
    const tag = el.tagName;
    if (/^H[1-6]$/.test(tag)) {
      const content = [];
      serializeInline(el.childNodes, [], content);
      return { type: 'heading', attrs: { level: Number(tag[1]) }, content };
    }
    if (tag === 'UL' || tag === 'OL') {
      const items = [];
      el.querySelectorAll(':scope > li').forEach((li) => {
        const content = [];
        // nested lists become sibling blocks inside the list item
        const nested = [];
        li.childNodes.forEach((c) => {
          if (c.nodeType === Node.ELEMENT_NODE && (c.tagName === 'UL' || c.tagName === 'OL')) {
            nested.push(serializeBlock(c));
          } else {
            serializeInline([c], [], content);
          }
        });
        items.push({ type: 'listItem', content: [{ type: 'paragraph', content }, ...nested] });
      });
      return { type: tag === 'UL' ? 'bulletList' : 'orderedList', content: items };
    }
    if (tag === 'PRE') {
      return { type: 'codeBlock', content: [{ type: 'text', text: el.textContent }] };
    }
    if (tag === 'BLOCKQUOTE') {
      const content = [];
      el.querySelectorAll(':scope > p, :scope > div').forEach((p) => content.push(serializeBlock(p)));
      return { type: 'blockquote', content: content.length ? content : [{ type: 'paragraph' }] };
    }
    const content = [];
    serializeInline(el.childNodes, [], content);
    return { type: 'paragraph', content };
  }

  // Blocks are the editor's direct children that are block elements; runs of
  // text and inline elements between them (typed text, bold, a mention) form
  // one paragraph. Chromium types straight into the editor as bare text nodes.
  const blockTags = /^(P|DIV|UL|OL|H[1-6]|PRE|BLOCKQUOTE)$/;
  function domToADF(root) {
    const blocks = [];
    let inline = [];
    const flush = () => {
      if (inline.some((node) => node.nodeType === Node.ELEMENT_NODE || node.textContent.trim())) {
        const content = [];
        serializeInline(inline, [], content);
        blocks.push({ type: 'paragraph', content });
      }
      inline = [];
    };
    root.childNodes.forEach((node) => {
      if (node.nodeType === Node.TEXT_NODE || (node.nodeType === Node.ELEMENT_NODE && !blockTags.test(node.tagName))) {
        inline.push(node);
        return;
      }
      flush();
      if (node.nodeType !== Node.ELEMENT_NODE) return;
      const el = node;
      if (el.tagName === 'DIV' && !el.querySelector('p,div,ul,ol,h1,h2,h3,h4,h5,h6,pre,blockquote')) {
        // contenteditable often produces bare divs — treat as paragraphs
        const content = [];
        serializeInline(el.childNodes, [], content);
        blocks.push({ type: 'paragraph', content });
      } else {
        blocks.push(serializeBlock(el));
      }
    });
    flush();
    if (!blocks.length) blocks.push({ type: 'paragraph' });
    return { type: 'doc', version: 1, content: blocks };
  }

  // Typing @ in a comment offers the site's people; choosing one inserts a
  // mention, which notifies that person when the comment is saved.
  const mentionQuery = /(^|\s)@([^\s@]{0,40})$/;
  function attachMentionPicker(editor, people) {
    const list = document.createElement('ul');
    list.id = `${editor.id}-mentions`;
    list.className = 'issue-mention-list';
    list.setAttribute('role', 'listbox');
    list.setAttribute('aria-label', 'People to mention');
    list.hidden = true;
    editor.after(list);
    editor.setAttribute('aria-autocomplete', 'list');
    editor.setAttribute('aria-controls', list.id);
    let matches = [];
    let active = 0;
    let composing = false;
    const close = () => {
      list.hidden = true;
      editor.removeAttribute('aria-activedescendant');
    };
    const caretQuery = () => {
      const selection = document.getSelection();
      if (!selection.rangeCount || !selection.isCollapsed || !editor.contains(selection.anchorNode) || selection.anchorNode.nodeType !== Node.TEXT_NODE) return null;
      const match = mentionQuery.exec(selection.anchorNode.textContent.slice(0, selection.anchorOffset));
      return match ? match[2] : null;
    };
    const highlight = (index) => {
      active = index;
      [...list.children].forEach((option, i) => option.setAttribute('aria-selected', String(i === index)));
      editor.setAttribute('aria-activedescendant', `${list.id}-${index}`);
    };
    const choose = (index) => {
      const person = matches[index];
      const selection = document.getSelection();
      if (!person || !selection.rangeCount) return;
      const text = selection.anchorNode;
      const caret = selection.anchorOffset;
      const range = document.createRange();
      range.setStart(text, text.textContent.lastIndexOf('@', caret - 1));
      range.setEnd(text, caret);
      range.deleteContents();
      const mention = document.createElement('span');
      mention.className = 'mention';
      mention.contentEditable = 'false';
      mention.dataset.mentionId = person.id;
      mention.textContent = `@${person.name}`;
      const space = document.createTextNode('\u00a0');
      range.insertNode(space);
      range.insertNode(mention);
      selection.collapse(space, 1);
      close();
      editor.dispatchEvent(new Event('input', { bubbles: true }));
    };
    const update = () => {
      if (composing) { close(); return; }
      const query = caretQuery();
      if (query === null) { close(); return; }
      const needle = query.toLowerCase();
      matches = people.filter((person) => person.name.toLowerCase().includes(needle)).slice(0, 8);
      if (!matches.length) { close(); return; }
      list.replaceChildren(...matches.map((person, index) => {
        const option = document.createElement('li');
        option.id = `${list.id}-${index}`;
        option.setAttribute('role', 'option');
        option.textContent = person.name;
        option.addEventListener('mousedown', (event) => {
          event.preventDefault();
          choose(index);
        });
        return option;
      }));
      list.hidden = false;
      highlight(0);
    };
    editor.addEventListener('input', event => {
      if (event.isComposing) close();
      else update();
    });
    editor.addEventListener('compositionstart', () => { composing = true; close(); });
    editor.addEventListener('compositionend', () => { composing = false; update(); });
    editor.addEventListener('blur', () => { composing = false; close(); });
    editor.addEventListener('keydown', (event) => {
      if (composing || event.isComposing) { event.stopPropagation(); return; }
      if (list.hidden) return;
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault();
        highlight((active + (event.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length);
      } else if (event.key === 'Enter' || event.key === 'Tab') {
        event.preventDefault();
        choose(active);
      } else if (event.key === 'Escape') {
        event.preventDefault();
        close();
      }
    });
  }

  function initRichEditors(scope) {
    (scope || document).querySelectorAll('[data-rich-editor]').forEach((editor) => {
      if (editor.dataset.ready) return;
      editor.dataset.ready = '1';
      const form = editor.closest('form');
      // toolbar
      const toolbar = form && form.querySelector('[data-editor-toolbar]');
      if (toolbar) {
        toolbar.querySelectorAll('button[data-cmd]').forEach((btn) => {
          btn.addEventListener('mousedown', (e) => e.preventDefault()); // keep selection
          btn.addEventListener('click', () => {
            editor.focus();
            document.execCommand(btn.dataset.cmd, false, null);
          });
        });
      }
      const people = form && form.querySelector('template[data-mention-people]');
      if (people) attachMentionPicker(editor, [...people.content.querySelectorAll('option')].map((option) => ({ id: option.value, name: option.textContent })));
      // paste normalization: plain text only
      editor.addEventListener('paste', (e) => {
        e.preventDefault();
        const text = (e.clipboardData || window.clipboardData).getData('text/plain');
        document.execCommand('insertText', false, text);
      });
      // live-sync: htmx snapshots parameters at trigger time, so the hidden
      // input must be current on every keystroke
      if (form) {
        const sync = () => {
          const hidden = form.querySelector('input[name=adf]');
          if (hidden) hidden.value = JSON.stringify(domToADF(editor));
        };
        editor.addEventListener('input', sync);
        sync();
      }
    });
  }
  window.zzira.initRichEditors = initRichEditors;
  document.addEventListener('DOMContentLoaded', () => initRichEditors(document));
  document.body.addEventListener('htmx:afterSettle', () => initRichEditors(document));

  // After a successful form POST the server has committed: pull the new
  // actions immediately so the replica can't clobber the fresh fragment.
  document.body.addEventListener('htmx:afterRequest', (evt) => {
    const elt = evt.detail.elt;
    const status = evt.detail.xhr?.status || 0;
    if (evt.detail.successful && status >= 200 && status < 300 && elt && elt.tagName === 'FORM') {
      // The server response is newer than any replica render deferred while
      // this form was dirty; never let that stale render win after the swap.
      pendingRootHtml = null;
      mutationMinSeq = seqOf((evt.detail.xhr && evt.detail.xhr.responseText) || '');
      postWorker({ type: 'sync-now' });
      const path = elt.getAttribute('hx-post') || '';
      if (path.includes('/edit')) zzira.closeModal();
    } else if (elt && elt.tagName === 'FORM') {
      mutationAwaitingSync = false;
      mutationMinSeq = 0;
    }
  });

  // Context refreshes replace the complete create form. Pause input after
  // HTMX collects the draft so typing cannot race with that replacement.
  const createRefreshes = new WeakMap();
  document.body.addEventListener('htmx:beforeRequest', (event) => {
    const detail = event.detail;
    const element = detail.elt;
    if (!(element instanceof Element) || !element.matches('#create-project, #create-issuetype')) return;
    const form = element.closest('form');
    if (!form) return;
    if (form.hasAttribute('data-create-refreshing')) { event.preventDefault(); return; }
    const controls = Array.from(form.querySelectorAll('input, select, textarea, button')).filter(control => !control.disabled);
    const status = document.createElement('p');
    status.setAttribute('role', 'status');
    status.dataset.createRefreshStatus = 'true';
    status.textContent = 'Updating fields…';
    form.querySelector('.create-form-body').append(status);
    form.setAttribute('aria-busy', 'true');
    form.setAttribute('data-create-refreshing', 'true');
    controls.forEach(control => { control.disabled = true; });
    createRefreshes.set(detail.xhr, { form, controls, status });
  });
  document.body.addEventListener('htmx:afterRequest', (event) => {
    const detail = event.detail;
    const refresh = createRefreshes.get(detail.xhr);
    if (!refresh) return;
    createRefreshes.delete(detail.xhr);
    const { form, controls, status } = refresh;
    controls.forEach(control => { control.disabled = false; });
    status.remove();
    form.removeAttribute('aria-busy');
    form.removeAttribute('data-create-refreshing');
    if (!form.isConnected || detail.successful) return;
    // The retained form still describes the previous context. Restore its
    // selection before allowing a retry or submission with those fields.
    form.elements.namedItem('project').value = form.dataset.metadataProject;
    form.elements.namedItem('issuetype').value = form.dataset.metadataIssueType;
  });

  // HTMX does not swap plain-text rejections or network errors. Keep the
  // entered fields and give the person a visible explanation next to them.
  document.body.addEventListener('htmx:afterRequest', (event) => {
    const detail = event.detail;
    if (detail.successful) return;
    const element = detail.elt;
    const form = element instanceof Element ? element.closest('form') : null;
    const xhr = detail.xhr;
    const status = xhr?.status || 0;
    let message = status === 0
      ? 'Could not reach the server. Check your connection and try again.'
      : 'Could not complete this action. Try again.';
    if (status >= 400 && status < 500 && (xhr.getResponseHeader('Content-Type') || '').startsWith('text/plain')) {
      message = xhr.responseText.trim() || message;
    }
    if (!form || !form.isConnected) {
      if (detail.target?.id === 'modal-root') window.zzira.closeModal();
      announce(message, 5000);
      return;
    }
    form.dataset.dirty = 'true';
    let alert = form.querySelector('[data-request-error]');
    if (!alert) {
      alert = document.createElement('p');
      alert.className = 'error';
      alert.dataset.requestError = 'true';
      alert.setAttribute('role', 'alert');
      alert.tabIndex = -1;
      (form.querySelector('.edit-form-body, .create-form-body') || form).append(alert);
    }
    alert.textContent = message;
    alert.focus();
    alert.scrollIntoView({ block: 'nearest' });
  });
  document.body.addEventListener('htmx:beforeRequest', (event) => {
    const form = event.detail.elt instanceof Element ? event.detail.elt.closest('form') : null;
    if (form) form.querySelectorAll('[data-request-error]').forEach((alert) => alert.remove());
  });

  // ---- Board drag & drop: rank (+ transition) commands ----
  function initBoard(scope) {
    const board = (scope || document).querySelector('#board');
    if (!board || board.dataset.ready) return;
    board.dataset.ready = '1';
    const boardID = document.body.getAttribute('data-board') || '';
    let grabbedCard = null;

    const headers = new Map(Array.from(board.querySelectorAll('.board-column-head[data-status]'),
      header => [header.dataset.status, header]));
    const visibleCards = (column, exclude) => Array.from(column.children)
      .filter(card => card.matches('.board-card:not([hidden])') && card !== exclude);

    function updateColumnCounts(from, to) {
      const counts = new Map();
      board.querySelectorAll('.board-column[data-status]').forEach((column) => {
        const status = column.dataset.status;
        const visible = visibleCards(column.querySelector('[data-column]')).length;
        counts.set(status, (counts.get(status) || 0) + visible);
      });
      for (const [status, header] of headers) {
        header.querySelector('.column-count').textContent = String(counts.get(status) || 0);
        const change = Number(status === to) - Number(status === from);
        const total = Math.max(0, Number(header.dataset.total) + change);
        header.dataset.total = String(total);
        const totalLabel = header.querySelector('.column-total');
        if (totalLabel) totalLabel.textContent = 'of ' + total;
        const limitLabel = header.querySelector('.column-limit');
        if (limitLabel) {
          const limit = Number(header.dataset.limit);
          const over = total > limit;
          header.classList.toggle('is-over-limit', over);
          if (over) header.setAttribute('aria-describedby', limitLabel.id);
          else header.removeAttribute('aria-describedby');
          limitLabel.querySelector('[aria-hidden]').textContent = total + ' / ' + limit;
          limitLabel.querySelector('.sr-only').textContent = total + ' of ' + limit + ' work item limit' + (over ? '; limit exceeded' : '');
        }
      }
    }

    async function persistMove(card, originalColumn, originalIndex, refocus) {
      const parent = card.parentElement;
      const column = parent.closest('.board-column');
      const status = column.dataset.status;
      const originalStatus = originalColumn.closest('.board-column').dataset.status;
      const cards = visibleCards(parent);
      const index = cards.indexOf(card);
      const before = cards[index + 1]?.dataset.issue || '';
      const after = cards[index - 1]?.dataset.issue || '';
      const key = card.dataset.key || 'issue';
      const name = headers.get(status)?.querySelector('.lozenge-column').textContent.trim() || 'column';
      board.dataset.movePending = 'true';
      updateColumnCounts(originalStatus, status);
      const handle = card.querySelector('[data-card-drag]');
      if (refocus) handle?.focus();

      let saved;
      try {
        saved = await sendBoardMove('/board/' + boardID + '/rank', new URLSearchParams({
          issue: card.dataset.issue, status, before, after,
        }).toString());
      } catch (error) {
        const focused = card.contains(document.activeElement);
        const originalCards = Array.from(originalColumn.children).filter(item => item !== card);
        originalColumn.insertBefore(card, originalCards[originalIndex] || null);
        updateColumnCounts(status, originalStatus);
        if (focused) handle?.focus();
        announce('Could not move ' + key + '. ' + error.message, 5000);
      } finally {
        delete board.dataset.movePending;
      }
      if (saved) {
        announce('Moved ' + key + ' to ' + name, 2500);
        const preview = document.querySelector('#board-preview [data-preview-key]');
        const trigger = card.querySelector('[data-issue-preview]');
        if (!staticDemo && trigger && preview?.dataset.previewKey === key && !preview.contains(document.activeElement)) {
          loadIssuePreview(trigger);
        }
      }
    }

    function moveCardInDirection(card, direction) {
      if (board.dataset.movePending) return;
      const source = card.parentElement;
      const sourceColumn = source.closest('.board-column');
      const originalIndex = Array.from(source.children).indexOf(card);
      let target = source;
      let index = visibleCards(source).indexOf(card);
      if (direction === 'up' || direction === 'down') {
        index += direction === 'up' ? -1 : 1;
        if (index < 0 || index >= visibleCards(source).length) return;
      } else {
        const columns = Array.from(sourceColumn.closest('[data-board-row]').querySelectorAll('.board-column[data-status]:not([data-status=""])'));
        const targetColumn = columns[columns.indexOf(sourceColumn) + (direction === 'left' ? -1 : 1)];
        if (!targetColumn) return;
        target = targetColumn.querySelector('[data-column]');
        index = visibleCards(target).length;
      }
      target.insertBefore(card, visibleCards(target, card)[index] || null);
      persistMove(card, source, originalIndex, true);
    }

    function exitMoveMode() {
      if (!grabbedCard) return;
      grabbedCard.classList.remove('is-grabbed');
      grabbedCard.querySelector('[data-card-drag]').setAttribute('aria-pressed', 'false');
      grabbedCard = null;
    }

    function bindBoardCard(card) {
      const handle = card.querySelector('[data-card-drag]');
      if (!handle) return;
      handle.addEventListener('click', () => {
        const wasGrabbed = grabbedCard === card;
        exitMoveMode();
        if (wasGrabbed) return;
        grabbedCard = card;
        card.classList.add('is-grabbed');
        handle.setAttribute('aria-pressed', 'true');
        announce('Use the arrow keys to move ' + (card.dataset.key || 'this issue') + '. Press Escape or the move button to exit.', 3000);
      });
      const directions = { ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right' };
      handle.addEventListener('keydown', (event) => {
        if (grabbedCard !== card) return;
        if (event.key === 'Escape') {
          event.preventDefault();
          exitMoveMode();
          return;
        }
        const direction = directions[event.key];
        if (!direction) return;
        event.preventDefault();
        moveCardInDirection(card, direction);
      });

      card.querySelectorAll('[data-card-move]').forEach((button) => {
        button.addEventListener('click', () => {
          moveCardInDirection(card, button.dataset.cardMove);
          const details = button.closest('details');
          if (details) details.open = false;
          handle.focus();
        });
      });
    }

    board.querySelectorAll('.board-card').forEach(bindBoardCard);
    board.addEventListener('zzira:card-added', event => bindBoardCard(event.detail));

    board.querySelectorAll('.board-column[data-status]:not([data-status=""]) [data-column]').forEach((col) => {
      const row = col.closest('[data-board-row]');
      new Sortable(col, {
        group: 'board-' + (row ? row.getAttribute('data-lane') : 'all'),
        draggable: '.board-card:not([hidden])',
        handle: '[data-card-drag]',
        animation: 150,
        onMove: () => !board.dataset.movePending,
        onEnd: (event) => {
          if (event.from === event.to && event.oldIndex === event.newIndex) return;
          persistMove(event.item, event.from, event.oldIndex, false);
        },
      });
    });
  }
  window.zzira.initBoard = initBoard;
  document.addEventListener('DOMContentLoaded', () => initBoard(document));
  document.body.addEventListener('htmx:afterSettle', () => initBoard(document));

  async function sendBoardMove(path, body) {
    const queue = (message) => {
      if (!worker) throw new Error('Try again when the connection is available.');
      postWorker({ type: 'enqueue', method: 'POST', path, body, kind: 'rank' });
      announce(message, 4000);
      return false;
    };
    if (!staticDemo && (offlineMode || !navigator.onLine)) return queue('Offline. Move queued.');
    let response;
    try {
      response = await fetch(path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body,
        signal: AbortSignal.timeout(15000),
      });
    } catch {
      return queue('Connection unavailable. Move queued.');
    }
    if (response.redirected) throw new Error('Sign in again to move cards.');
    if (response.ok) return true;
    if ([408, 425, 429].includes(response.status) || response.status >= 500) {
      return queue('Server unavailable. Move queued.');
    }
    const reason = response.headers.get('Content-Type')?.startsWith('text/plain')
      ? (await response.text().catch(() => '')).trim().slice(0, 300) : '';
    throw new Error(reason || 'The board rejected the move.');
  }

  // ---- Service worker for offline page shells ----
  if ('serviceWorker' in navigator && !staticDemo) {
    navigator.serviceWorker.register('/sw.js').then((registration) => {
      if (authPage) {
        const target = navigator.serviceWorker.controller || registration.active;
        if (target) target.postMessage({ type: 'CLEAR_PRIVATE_CACHE' });
      }
    }).catch((err) => console.error('sw registration failed:', err));
  }
})();
