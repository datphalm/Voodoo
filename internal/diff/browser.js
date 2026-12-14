async function (scope, target) {
  const origin = globalThis.location?.origin;
  const page = {origin: origin && origin !== "null" ? origin : globalThis.location?.href || "local"};
  if (target && page.origin !== target.page.origin) throw Error("browser origin changed");
  const state = {page};
  const limit = 12000;
  let budget = limit;
  function charge(n) {
    if ((budget -= n) < 0) throw Error("browser snapshot exceeds Eval budget");
  }
  function put(layer, key, value) {
    charge(key.length);
    (state[layer] ??= Object.create(null))[key] = value;
  }

  // Structured clone supports more than JSON. Refuse lossy snapshots before
  // any restore can silently turn a Date, typed array, getter or cycle into {}.
  const seen = new WeakSet();
  function check(v, depth = 0) {
    charge(1);
    if (typeof v === "string") return charge(v.length);
    if (typeof v === "boolean" || v === null) return;
    if (typeof v === "number" && Number.isFinite(v) && !Object.is(v, -0)) return;
    if (depth >= 32 || typeof v !== "object" || seen.has(v)) throw Error("non-JSON watch value");
    seen.add(v);
    const array = Array.isArray(v);
    if (!array && Object.getPrototypeOf(v) !== Object.prototype) throw Error("non-plain watch value");
    if (array && v.length > budget) throw Error("array exceeds Eval budget");
    const keys = Reflect.ownKeys(v);
    if (array && keys.length !== v.length + 1) throw Error("sparse array");
    for (const key of keys) {
      if (array && key === "length") continue;
      const d = Object.getOwnPropertyDescriptor(v, key);
      if (typeof key !== "string" || !d.enumerable || !d.writable || !d.configurable || !("value" in d) ||
          (array && (!/^(0|[1-9][0-9]*)$/.test(key) || Number(key) >= v.length))) throw Error("unsupported property");
      charge(key.length);
      check(d.value, depth+1);
    }
  }

  function locate(path) {
    const segments = path.split(".");
    if (segments.some(k => !k || k === "__proto__" || k === "constructor" || k === "prototype")) throw Error("invalid global path");
    const key = segments.pop();
    let obj = globalThis;
    for (const k of segments) {
      obj = Object.getOwnPropertyDescriptor(obj, k)?.value;
      if (!obj || typeof obj !== "object") throw Error("missing global owner");
    }
    const d = Object.getOwnPropertyDescriptor(obj, key);
    if (d && !("value" in d)) throw Error("accessor watches are unsupported");
    return {obj, key, d};
  }
  const apply = [];
  for (const path of scope.globals || []) {
    const {obj, key, d} = locate(path);
    if (!target) {
      if (d) {
        check(d.value);
        put("globals", path, d);
      }
    } else {
      const next = Object.hasOwn(target.globals || {}, path) && target.globals[path];
      if (next) {
        if (!Object.hasOwn(next, "value") || Object.hasOwn(next, "get") || Object.hasOwn(next, "set")) throw Error("invalid global descriptor");
        if (!next.configurable && (!d || d.configurable || !next.writable && d.writable)) throw Error("irreversible descriptor change");
        apply.push(() => Object.defineProperty(obj, key, next));
      } else if (d) {
        if (!d.configurable) throw Error("cannot remove non-configurable global");
        apply.push(() => { if (!Reflect.deleteProperty(obj,key)) throw Error("global removal failed"); });
      }
    }
  }

  const stores = new Set(scope.localStorage || []);
  let storage = null;
  if (scope.allLocalStorage || stores.size) {
    try { storage = typeof localStorage !== "undefined" ? localStorage : null; } catch { storage = null; }
  }
  if (storage) {
    if (scope.allLocalStorage) {
      if (storage.length > 1024) throw Error("too many localStorage keys");
      for (let i = 0; i < storage.length; i++) stores.add(storage.key(i));
      if (target) for (const key of Object.keys(target.localStorage || {})) stores.add(key);
    }
    for (const key of stores) {
      if (!target) {
        const value = storage.getItem(key);
        if (value !== null) { charge(value.length); put("localStorage",key,value); }
      } else if (Object.hasOwn(target.localStorage || {}, key)) {
        const value = target.localStorage[key];
        if (typeof value !== "string") throw Error("invalid localStorage value");
        apply.push(() => storage.setItem(key, value));
      } else {
        apply.push(() => storage.removeItem(key));
      }
    }
  }

  for (const {memory, offset, length} of scope.wasm || []) {
    const mem = locate(memory).d?.value;
    if (!(mem instanceof WebAssembly.Memory) || offset + length > mem.buffer.byteLength) throw Error("invalid WASM memory range");
    const name = JSON.stringify([memory, offset, length]);
    if (!target) {
      const value = btoa(String.fromCharCode(...new Uint8Array(mem.buffer, offset, length)));
      charge(value.length);
      put("wasm", name, value);
    } else {
      const bytes = Uint8Array.from(atob(target.wasm[name]), c => c.charCodeAt(0));
      if (bytes.length !== length) throw Error("invalid WASM watch length");
      apply.push(() => new Uint8Array(mem.buffer, offset, length).set(bytes));
    }
  }

  async function watchStore(database, store) {
    const name = JSON.stringify([database,store]);
    const db = await new Promise((resolve,reject) => {
      const req = indexedDB.open(database);
      // Opening a misspelled name must not leave a new database behind.
      let timedOut = false;
      const timer = setTimeout(() => { timedOut = true; reject(Error("IndexedDB open timed out")); }, 3000);
      req.onupgradeneeded = () => req.transaction.abort();
      req.onsuccess = () => {
        clearTimeout(timer);
        if (timedOut) req.result.close();
        else resolve(req.result);
      };
      req.onerror = () => { clearTimeout(timer); reject(req.error); };
    });
    try {
      await new Promise((resolve,reject) => {
        const tx = db.transaction(store, target ? "readwrite" : "readonly");
        const os = tx.objectStore(store);
        const timer = setTimeout(() => { try { tx.abort(); } catch {} }, 3000);
        tx.onabort = () => { clearTimeout(timer); reject(tx.error || Error("IndexedDB transaction aborted")); };
        tx.oncomplete = () => { clearTimeout(timer); resolve(); };
        const schema = JSON.stringify([db.version, os.keyPath, os.autoIncrement]);
        const next = target?.indexedDB?.[name];
        const pending = new Map();
        const records = [];
        if (target) {
          if (next?.schema !== schema || !Array.isArray(next.records)) {
            tx.abort();
            reject(Error("IndexedDB schema changed"));
            return;
          }
          for (const pair of next.records) pending.set(JSON.stringify(pair[0]), pair);
        } else put("indexedDB", name, {schema, records});
        const req = os.openCursor();
        req.onsuccess = () => {
          const c = req.result;
          try {
            if (!c) {
              for (const [key,val] of pending.values()) {
                if (os.keyPath === null) os.add(val, key);
                else os.add(val);
              }
              return;
            }
            check(c.key);
            check(c.value);
            if (target) {
              const key = JSON.stringify(c.key);
              const pair = pending.get(key);
              if (!pair) c.delete();
              else if (JSON.stringify(pair[1]) !== JSON.stringify(c.value)) c.update(pair[1]);
              pending.delete(key);
            } else records.push([c.key, c.value]);
            c.continue();
          } catch (err) { tx.abort(); reject(err); }
        };
      });
    } finally { db.close(); }
  }
  for (const {database,store} of scope.indexedDB || []) await watchStore(database,store);
  if (target) {
    for (const op of apply) op();
    return true;
  }
  const data = new TextEncoder().encode(JSON.stringify(state));
  if (data.length > limit) throw Error("browser snapshot exceeds Eval budget");
  return btoa(String.fromCharCode(...data)).match(/.{1,1500}/g);
}
