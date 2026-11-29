// Composer identifiers are decoded logical names. Escape them only when
// constructing a transport URL, so an authored %2520 still fetches literal %20.
export function assetFetchUrl(identifier) {
  const match = /^([A-Za-z][A-Za-z0-9+.-]*:\/\/[^/?#]*)([^?#]*)(.*)$/.exec(identifier);
  const encodePath = path => path.split("/").map(encodeURIComponent).join("/");
  return match ? match[1] + encodePath(match[2]) + match[3] : encodePath(identifier);
}

/** Root URL ingress only. Dependency identifiers have already been decoded. */
export function decodeRootUrl(identifier) {
  const end = identifier.search(/[?#]/);
  const path = end < 0 ? identifier : identifier.slice(0, end);
  const decoded = path.split("/").map(segment => {
    const decoded = segment.replace(/(?:%[0-9a-f]{2})+/gi, run => decodeURIComponent(run));
    if ((decoded !== segment && (decoded === "." || decoded === "..")) || /[/\\\0]/.test(decoded)) throw new TypeError("URL segment escapes its namespace");
    return decoded;
  }).join("/");
  return decoded + (end < 0 ? "" : identifier.slice(end));
}

// Optional bounded host I/O concurrency. Results enter the files map in request
// order, independent of callback completion order; engine inputs stay stable.

/** Default host lookup only: callbacks and files-map keys retain the decoded URL identity.
 * Match the core's scheme+host precedence and chained host redirects. */
export function redirectSceneUrl(url, aliases = {}, fileBase) {
  const seen = new Set();
  for (;;) {
    const match = /^([A-Za-z][A-Za-z0-9+.-]*):\/\/([^/?#]*)(.*)$/.exec(url);
    if (!match) return url;
    const [, scheme, host, tail] = match;
    const key = `${scheme}://${host}`;
    const target = Object.hasOwn(aliases, key) ? aliases[key] : Object.hasOwn(aliases, host) ? aliases[host] : undefined;
    if (target === undefined) return url;
    if (typeof target !== "string") throw new TypeError("urlHosts values must be strings");
    if (seen.has(key)) throw new TypeError("urlHosts contains a cyclic URL host mapping");
    seen.add(key);
    if (target.startsWith("/") || target.startsWith("./")) {
      if (!fileBase || new URL(fileBase).protocol !== "file:") throw new TypeError("urlHosts local prefixes require a file URL source or the openFile inputRoot API");
      if (/[?#]/.test(tail)) throw new TypeError("urlHosts local prefixes cannot resolve URL queries or fragments; supply a resolve callback");
      const segments = [];
      for (const segment of tail.split("/")) {
        if (!segment || segment === ".") continue;
        if (segment === "..") { segments.pop(); continue; }
        const decoded = segment;
        if (decoded === "." || decoded === ".." || /[/\\\0]/.test(decoded)) throw new TypeError("urlHosts URL path segment would escape its local namespace");
        segments.push(decoded);
      }
      const prefix = target.replace(/^\/+/, "").replace(/^(?:\.\/)+/, "").replace(/\/+$/, "");
      const path = [...(prefix ? prefix.split("/") : []), ...segments].map(encodeURIComponent).join("/");
      const resolved = new URL(`./${path}`, fileBase);
      if (!resolved.href.startsWith(new URL(fileBase).href)) throw new TypeError("urlHosts local prefix escapes the file source directory");
      return resolved.href;
    }
    if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(target)) url = target.replace(/\/+$/, "") + tail;
    else if (!/[/\\:?#]/.test(target)) url = `${scheme}://${target}${tail}`;
    else throw new TypeError("urlHosts aliases must be hosts, URL prefixes, or local prefixes starting / or ./");
  }
}

export function resolverConcurrency(value = 1) {
  if (!Number.isInteger(value) || value < 1 || value > 16) throw new RangeError("resolveConcurrency must be an integer between 1 and 16");
  return value;
}
export async function resolveSceneFiles(paths, { files, attempted, resolve, concurrency = 1, check, onDependency, onDeclined, accept }) {
  concurrency = resolverConcurrency(concurrency);
  if (!resolve) return false;
  const todo = paths.filter(path => {
    if (files.has(path) || attempted.has(path)) return false;
    attempted.add(path); return true;
  });
  const results = new Array(todo.length);
  let next = 0, failed = false;
  await Promise.all(Array.from({ length: Math.min(concurrency, todo.length) }, async () => {
    try {
      while (!failed && next < todo.length) {
        const index = next++, path = todo[index];
        check(); onDependency(path);
        const value = await resolve(path);
        // A seekable store consumes each callback result immediately. Keep
        // only success markers while other concurrent requests finish.
        if (accept && value != null) {
          await accept(path, value);
          results[index] = true;
        } else results[index] = value;
        check();
      }
    } catch (error) { failed = true; throw error; }
  }));
  let supplied = false;
  for (let i = 0; i < todo.length; i++) {
    const value = results[i];
    if (value == null) onDeclined?.(todo[i]);
    else { files.set(todo[i], accept ? null : value instanceof Uint8Array ? value : new Uint8Array(value)); supplied = true; }
  }
  return supplied;
}
