// sw-v2: API-only service worker (no navigate interception)
/* Pock Drive Standalone In-Browser Server (Service Worker)
 * Runs the real Go `drive-api` chi router + SQLite WASM (`sql.js`) + IndexedDB
 * persistence directly inside the browser — zero backend server required.
 */
importScripts('/app/sql-wasm.js', '/app/wasm_exec.js');

const IDB_NAME = 'pock-drive-wasm-v1';
const IDB_VER = 1;
const STORE_META = 'meta';
const STORE_BLOBS = 'blobs';

let idbPromise = null;
let bootPromise = null;
let sqlDb = null;
let dbDirty = false;
let cookieJar = {};
let cookiesDirty = false;
const pendingBlobOps = [];

function openIDB() {
  if (idbPromise) return idbPromise;
  idbPromise = new Promise((resolve, reject) => {
    const req = indexedDB.open(IDB_NAME, IDB_VER);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(STORE_META)) db.createObjectStore(STORE_META);
      if (!db.objectStoreNames.contains(STORE_BLOBS)) db.createObjectStore(STORE_BLOBS);
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  return idbPromise;
}

async function idbGet(store, key) {
  const db = await openIDB();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, 'readonly');
    const req = tx.objectStore(store).get(key);
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

async function idbGetAllBlobs() {
  const db = await openIDB();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE_BLOBS, 'readonly');
    const os = tx.objectStore(STORE_BLOBS);
    const out = [];
    const req = os.openCursor();
    req.onsuccess = () => {
      const cur = req.result;
      if (!cur) return resolve(out);
      const val = cur.value instanceof Uint8Array ? cur.value : new Uint8Array(cur.value);
      out.push({ key: String(cur.key), data: val });
      cur.continue();
    };
    req.onerror = () => reject(req.error);
  });
}

async function flushPersistence() {
  const needDb = dbDirty && sqlDb;
  const needCookies = cookiesDirty;
  const blobOps = pendingBlobOps.splice(0, pendingBlobOps.length);
  if (!needDb && !needCookies && blobOps.length === 0) return;

  let exported = null;
  if (needDb) {
    exported = sqlDb.export();
    // sql.js export() closes and reopens the underlying SQLite handle, wiping
    // all registered custom functions and pragmas — re-attach them immediately!
    if (globalThis.__pockReattachSqlFuncs) globalThis.__pockReattachSqlFuncs();
    dbDirty = false;
  }
  const cookiesCopy = needCookies ? { ...cookieJar } : null;
  if (needCookies) cookiesDirty = false;

  const db = await openIDB();
  await new Promise((resolve, reject) => {
    const stores = [];
    if (exported || cookiesCopy) stores.push(STORE_META);
    if (blobOps.length > 0) stores.push(STORE_BLOBS);
    const tx = db.transaction(stores, 'readwrite');
    if (exported) tx.objectStore(STORE_META).put(exported, 'sqlite_db');
    if (cookiesCopy) tx.objectStore(STORE_META).put(cookiesCopy, 'cookies');
    if (blobOps.length > 0) {
      const bs = tx.objectStore(STORE_BLOBS);
      for (const op of blobOps) {
        if (op.type === 'put') bs.put(op.data, op.key);
        else if (op.type === 'del') bs.delete(op.key);
      }
    }
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });
}

function setupSqlBridge(db) {
  sqlDb = db;
  globalThis.__pockSqlDb = db;
  globalThis.__pockSqlDirty = () => { dbDirty = true; };

  // sql.js passes wrapper.length as SQLite's nArg (-1 = variadic) and wipes
  // registered functions on every export(). Keep a registry to re-attach after export().
  const registeredFuncs = [];
  const attachOne = ({ name, nArgs, fn }) => {
    const wrapper = function(...args) { return fn(...args); };
    Object.defineProperty(wrapper, 'length', { value: nArgs });
    db.create_function(name, wrapper);
  };
  globalThis.__pockRegisterSqlFunc = (name, nArgs, fn) => {
    const entry = { name, nArgs, fn };
    registeredFuncs.push(entry);
    attachOne(entry);
  };
  globalThis.__pockReattachSqlFuncs = () => {
    for (const entry of registeredFuncs) attachOne(entry);
    try { db.exec('PRAGMA foreign_keys = ON;'); } catch (_) {}
  };

  // Bind Postgres-style $1, $2, ... by explicit parameter name so out-of-order
  // placeholders (e.g. SET x = $2 WHERE id = $1) bind to the exact right slot.
  const packArgs = (query, args) => {
    if (!args || args.length === 0) return null;
    if (/\$\d+/.test(query)) {
      const obj = {};
      for (let i = 0; i < args.length; i++) obj['$' + (i + 1)] = args[i];
      return obj;
    }
    return args;
  };

  globalThis.__pockSqlExec = (query, args) => {
    try {
      const bound = packArgs(query, args);
      if (!bound) {
        db.exec(query);
      } else {
        db.run(query, bound);
      }
      return { error: '' };
    } catch (err) {
      return { error: String(err && err.message ? err.message : err) };
    }
  };

  globalThis.__pockSqlQuery = (query, args) => {
    let stmt = null;
    try {
      stmt = db.prepare(query);
      const bound = packArgs(query, args);
      if (bound) {
        stmt.bind(bound);
      }
      const rows = [];
      let columns = [];
      while (stmt.step()) {
        if (columns.length === 0) columns = stmt.getColumnNames();
        rows.push(stmt.get());
      }
      if (columns.length === 0) {
        try { columns = stmt.getColumnNames(); } catch (_) { columns = []; }
      }
      const modified = db.getRowsModified() > 0;
      stmt.free();
      stmt = null;
      return { columns, rows, modified, error: '' };
    } catch (err) {
      if (stmt) {
        try { stmt.free(); } catch (_) {}
      }
      return { columns: [], rows: [], modified: false, error: String(err && err.message ? err.message : err) };
    }
  };
}

function applySetCookie(headerValue) {
  const parts = headerValue.split(';').map((s) => s.trim());
  if (!parts[0]) return;
  const eq = parts[0].indexOf('=');
  if (eq <= 0) return;
  const name = parts[0].slice(0, eq).trim();
  const val = parts[0].slice(eq + 1).trim();
  let expired = val === '';
  for (let i = 1; i < parts.length; i++) {
    const low = parts[i].toLowerCase();
    if (low.startsWith('max-age=')) {
      const n = parseInt(low.slice(8), 10);
      if (!Number.isNaN(n) && n <= 0) expired = true;
    }
  }
  if (expired) {
    if (name in cookieJar) {
      delete cookieJar[name];
      cookiesDirty = true;
    }
  } else if (cookieJar[name] !== val) {
    cookieJar[name] = val;
    cookiesDirty = true;
  }
}

function buildCookieHeader() {
  const pairs = [];
  for (const [k, v] of Object.entries(cookieJar)) {
    pairs.push(`${k}=${v}`);
  }
  return pairs.join('; ');
}

function ensureBooted() {
  if (bootPromise) return bootPromise;
  bootPromise = (async () => {
    const [SQL, savedDbBytes, savedCookies, savedBlobs] = await Promise.all([
      initSqlJs({ locateFile: (file) => '/app/' + file }),
      idbGet(STORE_META, 'sqlite_db').catch(() => null),
      idbGet(STORE_META, 'cookies').catch(() => null),
      idbGetAllBlobs().catch(() => []),
    ]);

    if (savedCookies && typeof savedCookies === 'object') {
      cookieJar = { ...savedCookies };
    }

    const db = savedDbBytes
      ? new SQL.Database(savedDbBytes instanceof Uint8Array ? savedDbBytes : new Uint8Array(savedDbBytes))
      : new SQL.Database();
    setupSqlBridge(db);

    globalThis.__pockOrigin = self.location.origin;
    globalThis.__pockInitialBlobs = savedBlobs;
    globalThis.__pockBlobPut = (key, data) => {
      pendingBlobOps.push({ type: 'put', key, data: new Uint8Array(data) });
    };
    globalThis.__pockBlobDelete = (key) => {
      pendingBlobOps.push({ type: 'del', key });
    };

    const ready = new Promise((resolve, reject) => {
      globalThis.__pockDriveReady = () => resolve();
      globalThis.__pockDriveError = (msg) => reject(new Error(msg));
    });

    const go = new Go();
    const gzResp = await fetch('/app/drive_api.wasm.gz');
    if (!gzResp.ok) throw new Error('Failed to fetch /app/drive_api.wasm.gz: ' + gzResp.status);
    const wasmStream = gzResp.body.pipeThrough(new DecompressionStream('gzip'));
    const wasmResp = new Response(wasmStream, { headers: { 'Content-Type': 'application/wasm' } });
    let inst;
    if (WebAssembly.instantiateStreaming) {
      try {
        inst = (await WebAssembly.instantiateStreaming(wasmResp.clone(), go.importObject)).instance;
      } catch (_) {
        const buf = await wasmResp.arrayBuffer();
        inst = (await WebAssembly.instantiate(buf, go.importObject)).instance;
      }
    } else {
      const buf = await wasmResp.arrayBuffer();
      inst = (await WebAssembly.instantiate(buf, go.importObject)).instance;
    }

    // Start Go main() without awaiting (it parks on `select {}` to serve requests).
    go.run(inst).catch((err) => console.error('[pock-sw] Go runtime exited:', err));
    await ready;
    // Flush initial schema + bootstrap admin + starter workspace to IndexedDB.
    await flushPersistence();
  })().catch((err) => {
    bootPromise = null;
    throw err;
  });
  return bootPromise;
}

function isApiPath(pathname) {
  return (
    pathname.startsWith('/api/') ||
    pathname.startsWith('/auth/') ||
    pathname.startsWith('/_blob/') ||
    pathname === '/healthz' ||
    pathname === '/readyz'
  );
}

function isSpaRoute(pathname) {
  if (pathname === '/app' || pathname.startsWith('/app/') || pathname.startsWith('/f/') || pathname.startsWith('/s/') || pathname.startsWith('/settings')) {
    return true;
  }
  return ['/recent', '/shared', '/trash', '/search', '/tags', '/transfers', '/activity', '/photos'].includes(pathname);
}

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (url.origin !== self.location.origin) return;

  if (isApiPath(url.pathname)) {
    event.respondWith(handleApiRequest(event.request));
    return;
  }

  // Navigation routes are served directly by Cloudflare Worker (v2).
});

async function handleApiRequest(request) {
  try {
    await ensureBooted();

    const headers = [];
    for (const [k, v] of request.headers.entries()) {
      headers.push([k, v]);
    }
    const cookieStr = buildCookieHeader();
    if (cookieStr) {
      headers.push(['Cookie', cookieStr]);
    }

    let body = new Uint8Array(0);
    if (request.method !== 'GET' && request.method !== 'HEAD') {
      const ab = await request.arrayBuffer();
      if (ab.byteLength > 0) body = new Uint8Array(ab);
    }

    const res = await globalThis.__pockDriveHandle({
      method: request.method,
      url: request.url,
      headers,
      body,
    });

    const outHeaders = new Headers();
    for (const [k, v] of res.headers) {
      if (k.toLowerCase() === 'set-cookie') {
        applySetCookie(v);
      } else {
        outHeaders.append(k, v);
      }
    }

    await flushPersistence();

    const nullBody = res.status === 204 || res.status === 205 || res.status === 304;
    return new Response(nullBody ? null : res.body, {
      status: res.status,
      headers: outHeaders,
    });
  } catch (err) {
    console.error('[pock-sw] request failed:', request.method, request.url, err);
    return new Response(JSON.stringify({ error: String(err && err.message ? err.message : err) }), {
      status: 500,
      headers: { 'Content-Type': 'application/json' },
    });
  }
}
