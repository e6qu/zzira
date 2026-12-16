(() => {
  const snapshot = JSON.parse(document.getElementById('demo-snapshot').textContent);
  const notice = document.getElementById('demo-notice');
  const showNotice = () => {
    notice.hidden = false;
    notice.textContent = 'This action is outside the scripted demo. Choose another step to keep exploring.';
  };

  // Give the shipped UI the same response shapes it expects from the server.
  window.fetch = async (input, options) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href);
    const method = options?.method || (input instanceof Request ? input.method : 'GET');
    if (url.origin !== location.origin) return new Response(null, { status: 404 });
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
    showNotice();
  }, true);
  document.addEventListener('click', event => {
    const preview = event.target.closest('[data-issue-preview]');
    if (preview) window.zzira.loadIssuePreview(preview);
    if (!event.target.closest('[data-demo-unavailable]')) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    showNotice();
  }, true);
})();
