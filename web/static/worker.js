// ZZIRA worker bootstrap: loads sqlite3-wasm (OPFS SAH pool) and the Go worker
// (sync loop + local renderer), then hands control to Go main().

// Loud failure: forward every worker-level error to the page before anything else.
self.onerror = (msg, src, line) => {
  try { self.postMessage({ type: 'error', message: 'worker: ' + msg + ' (' + src + ':' + line + ')' }); } catch (_) {}
};
self.addEventListener('unhandledrejection', (e) => {
  try { self.postMessage({ type: 'error', message: 'worker rejection: ' + String(e.reason) }); } catch (_) {}
});

const boot = (msg) => { try { self.postMessage({ type: 'info', message: msg }); } catch (_) {} };

async function requiredModule(path, label) {
  let lastError;
  for (let attempt = 1; attempt <= 5; attempt++) {
    const controller = new AbortController();
    const deadline = setTimeout(() => controller.abort(), 8_000);
    try {
      const response = await fetch(path, { signal: controller.signal });
      if (!response.ok) throw new Error('HTTP ' + response.status);
      if (typeof WebAssembly.compileStreaming === 'function' &&
          response.headers.get('Content-Type') === 'application/wasm') {
        return await WebAssembly.compileStreaming(response);
      }
      return await WebAssembly.compile(await response.arrayBuffer());
    } catch (error) {
      lastError = error;
      if (error instanceof WebAssembly.CompileError || attempt === 5) break;
      const delay = 250 * (2 ** (attempt - 1));
      boot(`${label} retry ${attempt} in ${delay}ms (${error?.message ?? error})`);
      await new Promise(resolve => setTimeout(resolve, delay));
    } finally {
      clearTimeout(deadline);
    }
  }
  throw new Error(`${label} unavailable: ${lastError?.message ?? lastError}`);
}

importScripts('/static/sqlite/sqlite3.js?v=3', '/static/replica-storage.js?v=1', '/static/wasm/wasm_exec.js?go=1.27.4&v=59');

async function loadSQLite() {
  const module = await requiredModule('/static/sqlite/sqlite3.wasm', 'sqlite3 wasm');
  const sqlite3 = await sqlite3InitModule({
    instantiateWasm(imports, receive) {
      const instance = new WebAssembly.Instance(module, imports);
      receive(instance, module);
      return instance.exports;
    },
  });
  boot('boot: sqlite3 module ready');
  return sqlite3;
}

async function startReplica(replica) {
  const [goModule, sqlite3] = await Promise.all([
    requiredModule('/static/zzira-worker.wasm?v=59', 'go worker wasm'),
    loadSQLite(),
  ]);
  const go = new Go();
  const instance = await WebAssembly.instantiate(goModule, go.importObject);
  const pool = await self.zziraReplicaStorage(sqlite3, replica, boot);
  sqlite3.oo1.OpfsSAHDb = pool.OpfsSAHPoolDb;
  self.sqlite3 = sqlite3;
  boot('boot: OPFS SAH pool installed');
  // Keep the exclusive Web Lock for the lifetime of the Go runtime.
  await go.run(instance);
}

(async () => {
  try {
    const replica = new URL(self.location.href).searchParams.get('replica');
    if (!replica || !/^[a-f0-9-]{36}$/.test(replica)) throw new Error('replica id is missing or invalid');
    if (self.navigator.locks) {
      boot('boot: waiting for replica lock');
      await self.navigator.locks.request('zzira-opfs-' + replica, { mode: 'exclusive' }, () => startReplica(replica));
    } else {
      await startReplica(replica);
    }
  } catch (err) {
    self.postMessage({ type: 'error', message: String(err) });
  }
})();
