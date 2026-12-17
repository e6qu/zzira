(() => {
  const snapshot = JSON.parse(document.getElementById('demo-snapshot').textContent);
  const notice = document.getElementById('demo-notice');
  let noticeTimer;
  const showNotice = (message = 'This action is outside the scripted demo. Choose another step to keep exploring.') => {
    notice.hidden = false;
    notice.textContent = message;
    clearTimeout(noticeTimer);
    noticeTimer = setTimeout(() => { notice.hidden = true; }, 5000);
  };

  // Give the shipped UI the same response shapes it expects from the server.
  window.fetch = async (input, options) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href);
    const method = options?.method || (input instanceof Request ? input.method : 'GET');
    if (url.origin !== location.origin) return new Response(null, { status: 404 });
    const workResponse = window.zziraDemoWork.fetch(url, method, options?.body);
    if (workResponse) return workResponse;
    if (method === 'GET' && Object.hasOwn(snapshot.fragments, url.pathname)) {
      return new Response(snapshot.fragments[url.pathname], { headers: { 'Content-Type': 'text/html' } });
    }
    if (method === 'POST' && snapshot.whiteboardSaves.includes(url.pathname)) {
      return new Response(null, { status: 204 });
    }
    if (method === 'GET' && url.pathname === '/rest/zzira/1/notifications/badge') {
      return Response.json({ unreadCount: 0 });
    }
    if (url.pathname !== '/rest/zzira/1/product-activity') showNotice();
    return new Response(null, { status: 409 });
  };

  document.addEventListener('submit', event => {
    event.preventDefault();
    event.stopImmediatePropagation();
    if (event.target.matches('[data-demo-issue-form]')) window.zziraDemoWork.submit(event.target, showNotice);
    else if (event.target.matches('[data-demo-work-type]')) window.zziraDemoWork.saveType(event.target, showNotice);
    else if (!window.zziraDemoWork.filter(event.target)) showNotice();
  }, true);
  document.addEventListener('click', event => {
    const action = event.target.closest('[data-demo-create], [data-demo-edit], [data-demo-close]');
    if (action) {
      event.preventDefault();
      if (action.matches('[data-demo-create]')) window.zziraDemoWork.create(action);
      else if (action.matches('[data-demo-edit]')) window.zziraDemoWork.edit(action.dataset.demoEdit, action);
      else window.zzira.closeModal();
      return;
    }
    const preview = event.target.closest('[data-issue-preview]');
    if (preview) window.zzira.loadIssuePreview(preview);
    if (!event.target.closest('[data-demo-unavailable]')) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    showNotice();
  }, true);
})();
