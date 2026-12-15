(() => {
  // An object on the canvas is dragged where it belongs, and the move is
  // saved the moment it is let go. Focus an object to move it with arrow
  // keys, or use the coordinate form below the canvas.
  const canvas = document.querySelector('[data-whiteboard-canvas]');
  if (!canvas) return;
  const viewport = canvas.closest('.wiki-whiteboard-viewport');
  const viewControls = document.querySelector('[data-whiteboard-controls]');
  const zoomLabel = viewControls.querySelector('[data-whiteboard-zoom]');
  const panButton = viewControls.querySelector('[data-whiteboard-pan]');
  const { width, height } = canvas.viewBox.baseVal;
  const baseCanvasWidth = Number(canvas.dataset.baseWidth);
  const maxCoordinate = Number(canvas.dataset.maxCoordinate);
  let zoom = 1;
  let fit = false;
  let dragging = null;
  let panEnabled = false;
  let panning = null;
  const normalWidth = () => Math.max(700, viewport.clientWidth) * width / baseCanvasWidth;

  function drawView() {
    const baseWidth = normalWidth();
    const factor = fit ? Math.min(1, viewport.clientWidth / baseWidth, window.innerHeight * 0.63 * width / height / baseWidth) : zoom;
    canvas.style.minWidth = '0';
    canvas.style.width = `${baseWidth * factor}px`;
    zoomLabel.textContent = `${Math.round(factor * 100)}%`;
    viewControls.querySelector('[data-zoom="out"]').disabled = factor <= 0.25;
    viewControls.querySelector('[data-zoom="in"]').disabled = factor >= 3;
  }

  function changeView(action) {
    if (dragging || panning) return;
    const before = canvas.getBoundingClientRect();
    const middleX = viewport.clientWidth / 2;
    const middleY = viewport.clientHeight / 2;
    const anchorX = (viewport.scrollLeft + middleX) / before.width;
    const anchorY = (viewport.scrollTop + middleY) / before.height;
    const shown = before.width / normalWidth();
    fit = action === 'fit';
    zoom = action === 'reset' ? 1 : Math.max(0.25, Math.min(3, Math.round(shown * 4 + (action === 'in' ? 1 : -1)) / 4));
    drawView();
    const after = canvas.getBoundingClientRect();
    viewport.scrollLeft = fit || action === 'reset' ? 0 : anchorX * after.width - middleX;
    viewport.scrollTop = fit || action === 'reset' ? 0 : anchorY * after.height - middleY;
  }

  viewControls.hidden = false;
  drawView();
  viewControls.addEventListener('click', event => {
    const action = event.target.closest('[data-zoom]')?.dataset.zoom;
    if (action) changeView(action);
  });
  panButton.addEventListener('click', () => {
    panEnabled = !panEnabled;
    panButton.setAttribute('aria-pressed', String(panEnabled));
    viewport.classList.toggle('wiki-whiteboard-pan', panEnabled);
  });
  viewport.addEventListener('pointerdown', event => {
    if (!panEnabled || panning || !event.isPrimary || event.button !== 0 || !canvas.contains(event.target)) return;
    panning = {
      pointerId: event.pointerId,
      x: event.clientX + viewport.scrollLeft,
      y: event.clientY + viewport.scrollTop,
    };
    viewport.setPointerCapture(event.pointerId);
    viewport.classList.add('wiki-whiteboard-panning');
    viewport.focus({ preventScroll: true });
    event.preventDefault();
  });
  viewport.addEventListener('pointermove', event => {
    if (event.pointerId !== panning?.pointerId) return;
    viewport.scrollLeft = panning.x - event.clientX;
    viewport.scrollTop = panning.y - event.clientY;
  });
  viewport.addEventListener('lostpointercapture', event => {
    if (event.pointerId !== panning?.pointerId) return;
    panning = null;
    viewport.classList.remove('wiki-whiteboard-panning');
  });
  viewport.addEventListener('keydown', event => {
    if (event.ctrlKey || event.metaKey) {
      const action = event.shiftKey && event.code === 'Digit1' ? 'fit'
        : { '+': 'in', '=': 'in', '-': 'out', '0': 'reset' }[event.key];
      if (action) {
        event.preventDefault();
        changeView(action);
      }
    }
  });
  const resize = new ResizeObserver(drawView);
  resize.observe(viewport);
  window.addEventListener('resize', drawView);
  if (!canvas.dataset.save || !window.PointerEvent) return;

  const status = document.querySelector('[data-whiteboard-status]');
  const say = message => { if (status) status.textContent = message; };
  let saving = false;
  const edges = new Map();
  canvas.querySelectorAll('line[data-from][data-to]').forEach(line => {
    for (const [object, end] of [[line.dataset.from, '1'], [line.dataset.to, '2']]) {
      if (!edges.has(object)) edges.set(object, []);
      edges.get(object).push({ line, end });
    }
  });

  // canvasPoint reads where a pointer is in the canvas's own coordinates,
  // whatever size the viewport draws it at.
  const canvasPoint = event => {
    const box = canvas.getBoundingClientRect();
    return {
      x: ((event.clientX - box.left) / box.width) * width,
      y: ((event.clientY - box.top) / box.height) * height,
    };
  };

  const place = (group, x, y) => {
    group.dataset.x = String(x);
    group.dataset.y = String(y);
    for (const child of group.querySelectorAll('rect, foreignObject')) {
      child.setAttribute('x', String(x));
      child.setAttribute('y', String(y));
    }
    // A connector drawn to this object follows it while it moves.
    for (const { line, end } of edges.get(group.dataset.whiteboardObject) || []) {
      line.setAttribute('x' + end, String(x + Number(group.dataset.width) / 2));
      line.setAttribute('y' + end, String(y + Number(group.dataset.height) / 2));
    }
  };

  const save = async group => {
    const body = new URLSearchParams({
      type: group.dataset.type,
      title: group.dataset.title,
      body: group.dataset.body,
      color: group.dataset.color,
      x: group.dataset.x,
      y: group.dataset.y,
      width: group.dataset.width,
      height: group.dataset.height,
    });
    const path = `${canvas.dataset.save}/${encodeURIComponent(group.dataset.whiteboardObject)}`;
    const form = Array.from(document.querySelectorAll('.wiki-whiteboard-object-list form'))
      .find(form => new URL(form.action).pathname === path);
    const controls = form ? Array.from(form.closest('article').querySelectorAll('input, select, textarea, button'))
      .filter(control => !control.disabled) : [];
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 15000);
    // Editing or deleting this object must wait for its pending move.
    controls.forEach(control => { control.disabled = true; });
    saving = true;
    canvas.setAttribute('aria-busy', 'true');
    say(`Saving ${group.dataset.title || 'object'}…`);
    try {
      const response = await fetch(path, {
        method: 'POST',
        redirect: 'error',
        signal: controller.signal,
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-Requested-With': 'zzira' },
        body: body.toString(),
      });
      // A successful mutation acknowledges the save without fetching a page.
      // A sign-in page must never be mistaken for a saved move.
      if (response.status !== 204) throw new Error('Move not acknowledged');
      if (form) {
        form.elements.namedItem('x').value = group.dataset.x;
        form.elements.namedItem('y').value = group.dataset.y;
      }
      say(`${group.dataset.title || 'Object'} moved to ${group.dataset.x}, ${group.dataset.y}.`);
      return true;
    } catch (_) {
      say('That move could not be saved. Check your connection or access, then try again.');
      return false;
    } finally {
      clearTimeout(timeout);
      controls.forEach(control => { control.disabled = false; });
      saving = false;
      canvas.removeAttribute('aria-busy');
    }
  };

  canvas.addEventListener('pointerdown', event => {
    if (event.button !== 0 || !event.isPrimary || dragging || panEnabled) return;
    const group = event.target.closest('[data-whiteboard-object]');
    if (!group) return;
    // A second drag could otherwise race the save and its rollback.
    if (saving) return;
    group.focus({ preventScroll: true });
    const point = canvasPoint(event);
    dragging = {
      group,
      pointerId: event.pointerId,
      offsetX: point.x - Number(group.dataset.x),
      offsetY: point.y - Number(group.dataset.y),
      from: { x: Number(group.dataset.x), y: Number(group.dataset.y) },
    };
    group.classList.add('wiki-canvas-object-dragging');
    canvas.setPointerCapture(event.pointerId);
    event.preventDefault();
  });

  canvas.addEventListener('pointermove', event => {
    if (!dragging || event.pointerId !== dragging.pointerId) return;
    const point = canvasPoint(event);
    const objectWidth = Number(dragging.group.dataset.width);
    const objectHeight = Number(dragging.group.dataset.height);
    const x = Math.round(Math.min(Math.max(point.x - dragging.offsetX, 0), maxCoordinate, width - objectWidth));
    const y = Math.round(Math.min(Math.max(point.y - dragging.offsetY, 0), maxCoordinate, height - objectHeight));
    place(dragging.group, x, y);
  });

  const release = async (event, canceled = false) => {
    if (!dragging || event.pointerId !== dragging.pointerId) return;
    const { group, from } = dragging;
    dragging = null;
    group.classList.remove('wiki-canvas-object-dragging');
    if (canvas.hasPointerCapture(event.pointerId)) canvas.releasePointerCapture(event.pointerId);
    if (canceled) {
      place(group, from.x, from.y);
      say('Move canceled.');
      return;
    }
    if (group.dataset.x === String(from.x) && group.dataset.y === String(from.y)) return;
    if (!(await save(group))) place(group, from.x, from.y);
  };
  canvas.addEventListener('pointerup', release);
  canvas.addEventListener('pointercancel', event => release(event, true));
  canvas.addEventListener('lostpointercapture', event => release(event, true));

  canvas.addEventListener('keydown', async event => {
    if (event.key === 'Escape' && dragging) {
      event.preventDefault();
      event.stopPropagation();
      await release({ pointerId: dragging.pointerId }, true);
      return;
    }
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const direction = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[event.key];
    const group = event.target.closest('[data-whiteboard-object]');
    if (!direction || !group) return;
    event.preventDefault();
    // Keyboard and pointer moves share the same save and rollback lock.
    if (saving || dragging) return;
    const from = { x: Number(group.dataset.x), y: Number(group.dataset.y) };
    const step = event.shiftKey ? 10 : 1;
    const x = Math.min(Math.max(from.x + direction[0] * step, 0), maxCoordinate, width - Number(group.dataset.width));
    const y = Math.min(Math.max(from.y + direction[1] * step, 0), maxCoordinate, height - Number(group.dataset.height));
    if (x === from.x && y === from.y) return;
    place(group, x, y);
    if (!(await save(group))) place(group, from.x, from.y);
  });
})();
