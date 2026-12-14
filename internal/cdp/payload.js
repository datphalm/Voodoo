(async function (REV, SCRIPT_NAME, modFn, CFG) {
  if (typeof window === "undefined" || window !== window.top) {
    return { ok: true, skipped: "subframe" };
  }

  const cfg = CFG && typeof CFG === "object" ? CFG : {};
  const appId = String(cfg.app || "");
  const rawSc = cfg.sidecar;
  const sc = rawSc && rawSc.url && rawSc.token
    ? { url: String(rawSc.url), wsUrl: String(rawSc.wsUrl || String(rawSc.url).replace(/^http/i, "ws")), token: String(rawSc.token) }
    : null;
  // Do not expose the page credential on the window or serialize it
  // when a mod logs its configuration. Keep API access for trusted mods.
  if (sc) {
    Object.defineProperty(sc, "token", { enumerable: false });
    Object.freeze(sc);
  }
  // A change detector for hot reload, never an authentication check.
  const scSig = sc ? sc.url + "|" + Array.from(sc.token).reduce((h, c) => Math.imul(h ^ c.charCodeAt(0), 16777619), 2166136261) : "";

  const modID = cfg.mod || "";
  let root = window.__voodoo;
  if (modID && (!root?.mods || root.owner !== cfg.owner)) {
    root?.teardown?.();
    root = {
      owner: cfg.owner, mods: new Map(), chains: new WeakMap(), doc: document, app: appId, active: true,
      fetch: window.fetch?.bind(window), ws: window.WebSocket,
      teardown() {
        for (const mod of [...this.mods.values()].reverse()) mod.teardown();
        this.active = false;
        if (window.__voodoo === this) delete window.__voodoo;
      },
      refresh() {
        const last = [...this.mods.values()].at(-1);
        for (const key of ["rev", "script", "sidecar", "sidecarSig"]) this[key] = last?.[key];
      }
    };
    window.__voodoo = root;
  }
  const prev = modID ? root.mods.get(modID) : root;
  if (prev && prev.active && prev.owner === cfg.owner && prev.rev === REV && prev.sidecarSig === scSig && prev.doc === document) {
    return { ok: true, dedup: true, rev: REV };
  }
  if (prev && typeof prev.teardown === "function") prev.teardown();

  const NativeFetch = modID ? root.fetch : window.fetch?.bind(window);
  const NativeWS = modID ? root.ws : window.WebSocket;
  const chains = modID ? root.chains : new WeakMap();

  function compose(chain) {
    let value = chain.original;
    for (const patch of chain.entries) {
      if (!("output" in patch) || patch.input !== value) {
        const next = patch.wrapper(value);
        patch.input = value;
        patch.output = next;
      }
      value = patch.output;
    }
    if (chain.entries.length) {
      if (!Reflect.set(chain.obj, chain.key, value) || chain.obj[chain.key] !== value) throw Error("Cannot patch " + String(chain.key));
    } else {
      if (chain.descriptor) Object.defineProperty(chain.obj, chain.key, chain.descriptor);
      else delete chain.obj[chain.key];
      chains.get(chain.obj).delete(chain.key);
    }
  }
  const ac = new AbortController();
  const nodes = new Set();
  const cleanups = [];
  const intervals = new Set();
  const timeouts = new Set();
  const observers = new Set();
  const sockets = new Set();
  const patches = [];

  const state = {
    owner: cfg.owner,
    rev: REV,
    script: SCRIPT_NAME,
    app: appId,
    sidecarSig: scSig,
    sidecar: sc && { url: sc.url, wsUrl: sc.wsUrl },
    doc: document,
    active: true,
    onCancelDeferred: null,
    teardown: function () {
      state.active = false;
      if (typeof state.onCancelDeferred === "function") {
        try { state.onCancelDeferred(); } catch (_) {}
        state.onCancelDeferred = null;
      }
      try { ac.abort(); } catch (_) {}
      for (const ws of sockets) { try { ws.close(1000, "voodoo"); } catch (_) {} }
      sockets.clear();
      for (const id of intervals) clearInterval(id);
      intervals.clear();
      for (const id of timeouts) clearTimeout(id);
      timeouts.clear();
      for (const obs of observers) { try { obs.disconnect(); } catch (_) {} }
      observers.clear();
      while (patches.length) {
        const patch = patches.pop();
        removeArrayItem(patch.chain.entries, patch);
        try { compose(patch.chain); } catch (err) { console.error(err); }
      }
      if (!modID && typeof window.__voodooCleanup === "function") {
        const fn = window.__voodooCleanup;
        delete window.__voodooCleanup;
        try { fn(); } catch (_) {}
      }
      while (cleanups.length > 0) {
        try { cleanups.pop()(); } catch (_) {}
      }
      for (const el of nodes) { try { el.remove(); } catch (_) {} }
      nodes.clear();
      if (modID) {
        if (root.mods.get(modID) === state) root.mods.delete(modID);
        root.refresh();
      } else if (window.__voodoo === state) delete window.__voodoo;
    }
  };
  if (modID) {
    root.mods.set(modID, state);
    root.refresh();
  } else window.__voodoo = state;

  function requireSidecar() {
    if (!sc) throw new Error("voodoo sidecar is not active — run 'voodoo sidecar start' or inject with '--sidecar'");
    return sc;
  }

  function addToSetMap(map, key, val) {
    let set = map.get(key);
    if (!set) { set = new Set(); map.set(key, set); }
    set.add(val);
    return set;
  }

  function removeArrayItem(arr, item) {
    const idx = arr.indexOf(item);
    if (idx >= 0) arr.splice(idx, 1);
  }

  function matchGlob(pattern, text) {
    if (pattern === "*") return true;
    let pi = 0, ti = 0, star = -1, match = 0;
    while (ti < text.length) {
      if (pi < pattern.length && pattern.charCodeAt(pi) === text.charCodeAt(ti)) { pi++; ti++; }
      else if (pi < pattern.length && pattern.charCodeAt(pi) === 42) { star = pi++; match = ti; }
      else if (star !== -1) { pi = star + 1; ti = ++match; }
      else return false;
    }
    while (pi < pattern.length && pattern.charCodeAt(pi) === 42) pi++;
    return pi === pattern.length;
  }

  function matchRule(matcher, url, extra) {
    if (typeof matcher === "function") return !!matcher(url, extra);
    if (matcher instanceof RegExp) {
      if (matcher.global) matcher.lastIndex = 0;
      return matcher.test(url);
    }
    const s = String(matcher || "");
    return s ? (s.indexOf("*") !== -1 ? matchGlob(s, url) : url.indexOf(s) !== -1) : false;
  }

  function decodeBase64Bytes(b64) {
    const bin = atob(b64);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  function headersToObj(h) {
    const out = {};
    if (!h) return out;
    if (typeof Headers !== "undefined" && h instanceof Headers) {
      h.forEach(function (v, k) { out[k] = v; });
    } else if (Array.isArray(h)) {
      for (const pair of h) if (pair && pair.length >= 2) out[String(pair[0])] = String(pair[1]);
    } else if (typeof h === "object") {
      for (const k of Object.keys(h)) out[k] = String(h[k]);
    }
    return out;
  }

  let busWS = null;
  const busHandlers = new Map();
  const busQueue = [];

  function ensureBus() {
    const info = requireSidecar();
    if (!NativeWS) throw new Error("WebSocket unavailable");
    if (busWS && busWS.readyState <= 1) return busWS;

    const ws = new NativeWS(info.wsUrl + "/ws/bus?app=" + encodeURIComponent(appId), ["voodoo.v1", "token." + info.token]);
    busWS = ws;
    sockets.add(ws);

    ws.addEventListener("open", function () {
      for (const topic of busHandlers.keys()) {
        if (ws.readyState === 1) ws.send(JSON.stringify({ type: "subscribe", topic: topic }));
      }
      while (busQueue.length > 0 && ws.readyState === 1) ws.send(busQueue.shift());
    });
    ws.addEventListener("message", function (ev) {
      let msg;
      try { msg = JSON.parse(ev.data); } catch (_) { return; }
      if (!msg || msg.type !== "event") return;
      const topic = String(msg.topic || "");
      for (const pair of Array.from(busHandlers.entries())) {
        if (!matchGlob(pair[0], topic)) continue;
        for (const fn of Array.from(pair[1])) { try { fn(msg.data, msg); } catch (_) {} }
      }
    });
    ws.addEventListener("close", function () {
      sockets.delete(ws);
      if (busWS === ws) busWS = null;
    });
    return ws;
  }

  async function stateReq(method, suffix, body, allow404) {
    const info = requireSidecar();
    if (!NativeFetch) throw new Error("fetch unavailable");
    const init = {
      method: method,
      redirect: "error", credentials: "omit", referrerPolicy: "no-referrer",
      headers: { "X-Voodoo-Token": info.token, "Content-Type": "application/json" },
      signal: ac.signal
    };
    if (body !== undefined) init.body = JSON.stringify(body);
    const resp = await NativeFetch(info.url + "/api/state/" + encodeURIComponent(appId || "default") + suffix, init);
    if (allow404 && resp.status === 404) return null;
    const data = await resp.json().catch(function () { return {}; });
    if (!resp.ok) throw new Error((data && data.error) || ("state error " + resp.status));
    return data;
  }

  const fetchHooks = [];
  let fetchPatched = false;
  const wsHooks = [];
  let wsPatched = false;

  const api = {
    rev: REV,
    script: SCRIPT_NAME,
    app: appId,
    sidecar: sc,
    signal: ac.signal,
    onCleanup: function (fn) {
      if (typeof fn === "function") cleanups.push(fn);
      return fn;
    },
    style: function (cssText) {
      const el = document.createElement("style");
      el.setAttribute("data-voodoo", "");
      el.textContent = String(cssText || "");
      (document.head || document.documentElement).appendChild(el);
      nodes.add(el);
      return el;
    },
    mount: function (el, parent) {
      if (el && typeof el.setAttribute === "function") el.setAttribute("data-voodoo", "");
      (parent || document.body || document.documentElement).appendChild(el);
      nodes.add(el);
      return el;
    },
    listen: function (target, eventName, handler, opts) {
      const o = typeof opts === "boolean" ? { capture: opts } : Object.assign({}, opts);
      o.signal = ac.signal;
      target.addEventListener(eventName, handler, o);
      return function () { target.removeEventListener(eventName, handler, o); };
    },
    interval: function (fn, ms) {
      const args = Array.prototype.slice.call(arguments, 2);
      const id = setInterval.apply(null, [fn, ms].concat(args));
      intervals.add(id);
      return id;
    },
    timeout: function (fn, ms) {
      const args = Array.prototype.slice.call(arguments, 2);
      let id;
      id = setTimeout.apply(null, [function () { timeouts.delete(id); fn.apply(this, arguments); }, ms].concat(args));
      timeouts.add(id);
      return id;
    },
    observe: function (observer, target, opts) {
      observer.observe(target, opts);
      observers.add(observer);
      return observer;
    },
    patch: function (obj, key, wrapper) {
      if (!state.active) throw Error("Mod is stopping");
      let table = chains.get(obj);
      if (!table) chains.set(obj, table = new Map());
      let chain = table.get(key);
      if (!chain) {
        const descriptor = Object.getOwnPropertyDescriptor(obj, key);
        if (descriptor && !("value" in descriptor)) throw Error("Accessor patches require an explicit cleanup");
        chain = {obj, key, descriptor, original: obj[key], entries: []};
        table.set(key, chain);
      }
      const orig = obj[key];
      const patch = {chain, wrapper, modID, priority: cfg.priority || 0};
      chain.entries.push(patch);
      chain.entries.sort((a,b) => a.priority-b.priority || (a.modID < b.modID ? -1 : a.modID > b.modID ? 1 : 0));
      try { compose(chain); } catch (err) { removeArrayItem(chain.entries, patch); compose(chain); throw err; }
      patches.push(patch);
      return orig;
    },
    room: function (roomId, opts) {
      const info = requireSidecar();
      if (!NativeWS) throw new Error("WebSocket unavailable");
      const o = opts && typeof opts === "object" ? opts : {};
      const qs = ["app=" + encodeURIComponent(String(o.app || appId || ""))];
      if (o.name) qs.push("name=" + encodeURIComponent(String(o.name)));
      if (o.peer) qs.push("peer=" + encodeURIComponent(String(o.peer)));

      const ws = new NativeWS(info.wsUrl + "/ws/room/" + encodeURIComponent(String(roomId || "")) + "?" + qs.join("&"), ["voodoo.v1", "token." + info.token]);
      sockets.add(ws);

      const peersMap = new Map();
      const handlers = new Map();
      const pending = [];
      let selfPeer = null;
      let resolveReady;
      const ready = new Promise(function (resolve) { resolveReady = resolve; });

      function emitLocal(ev, payload, rawMsg) {
        const set = handlers.get(ev);
        if (!set) return;
        for (const fn of Array.from(set)) { try { fn(payload, rawMsg); } catch (_) {} }
      }
      function sendRaw(obj) {
        if (!state.active || ws.readyState > 1) return false;
        const raw = JSON.stringify(obj);
        if (ws.readyState === 0) { if (pending.length < 128) pending.push(raw); return true; }
        ws.send(raw);
        return true;
      }

      ws.addEventListener("open", function () {
        while (pending.length > 0 && ws.readyState === 1) ws.send(pending.shift());
        if (o.meta !== undefined) sendRaw({ type: "meta", meta: o.meta });
        emitLocal("open", selfPeer);
      });
      ws.addEventListener("message", function (ev) {
        let msg;
        try { msg = JSON.parse(ev.data); } catch (_) { return; }
        if (!msg || typeof msg !== "object") return;
        if (msg.type === "msg") {
          emitLocal("message", msg.data, msg);
          if (msg.event) emitLocal(msg.event, msg.data, msg);
          return;
        }
        if (msg.type === "welcome") {
          selfPeer = msg.self || null;
          peersMap.clear();
          if (Array.isArray(msg.peers)) for (const p of msg.peers) if (p && p.id) peersMap.set(p.id, p);
          resolveReady(selfPeer);
          emitLocal("peers", Array.from(peersMap.values()), msg);
        } else if (msg.type === "join" || msg.type === "peer_meta" || msg.type === "leave") {
          if (msg.type === "leave") peersMap.delete(msg.peerId);
          else if (msg.peer && msg.peer.id) peersMap.set(msg.peer.id, msg.peer);
          emitLocal(msg.type, msg.type === "leave" ? msg.peerId : msg.peer, msg);
          emitLocal("peers", Array.from(peersMap.values()), msg);
        }
      });
      ws.addEventListener("error", function () { resolveReady(selfPeer); });
      ws.addEventListener("close", function () { sockets.delete(ws); emitLocal("close"); resolveReady(selfPeer); });

      return {
        ready: ready,
        get self() { return selfPeer; },
        peers: function () { return Array.from(peersMap.values()); },
        send: function (data, sendOpts) {
          const so = sendOpts && typeof sendOpts === "object" ? sendOpts : {};
          return sendRaw({ type: "msg", to: so.to ? String(so.to) : "", event: so.event ? String(so.event) : "", data: data === undefined ? null : data });
        },
        setMeta: function (meta) { return sendRaw({ type: "meta", meta: meta === undefined ? null : meta }); },
        on: function (event, fn) {
          if (typeof event === "function") { fn = event; event = "message"; }
          if (typeof fn !== "function") return function () {};
          const set = addToSetMap(handlers, String(event || "message"), fn);
          return function () { set.delete(fn); };
        },
        close: function () { sockets.delete(ws); try { ws.close(1000, "closed"); } catch (_) {} }
      };
    },
    bus: {
      emit: function (topic, data) {
        const ws = ensureBus();
        const frame = JSON.stringify({ type: "publish", topic: String(topic || ""), data: data === undefined ? null : data });
        if (ws.readyState === 1) { ws.send(frame); return true; }
        if (ws.readyState === 0 && busQueue.length < 256) { busQueue.push(frame); return true; }
        return false;
      },
      on: function (topic, fn) {
        if (typeof fn !== "function") return function () {};
        const pat = String(topic || "");
        const isNew = !busHandlers.has(pat);
        const set = addToSetMap(busHandlers, pat, fn);
        const ws = ensureBus();
        if (isNew && ws.readyState === 1) ws.send(JSON.stringify({ type: "subscribe", topic: pat }));
        return function () {
          set.delete(fn);
          if (set.size === 0) {
            busHandlers.delete(pat);
            if (busWS && busWS.readyState === 1) busWS.send(JSON.stringify({ type: "unsubscribe", topic: pat }));
          }
        };
      },
      close: function () {
        busHandlers.clear();
        busQueue.length = 0;
        if (busWS) {
          const ws = busWS;
          busWS = null;
          sockets.delete(ws);
          try { ws.close(1000, "closed"); } catch (_) {}
        }
      }
    },
    state: {
      save: function (slot, data, meta) {
        const body = { data: data === undefined ? null : data };
        if (meta !== undefined) body.meta = meta;
        return stateReq("PUT", "/" + encodeURIComponent(String(slot || "")), body);
      },
      load: async function (slot, revOrOpts) {
        const isObj = revOrOpts && typeof revOrOpts === "object";
        const rev = typeof revOrOpts === "string" ? revOrOpts : (isObj ? String(revOrOpts.rev || "") : "");
        const q = rev ? "?rev=" + encodeURIComponent(rev) : "";
        const snap = await stateReq("GET", "/" + encodeURIComponent(String(slot || "")) + q, undefined, true);
        if (!snap) return null;
        return (isObj && revOrOpts.full) ? snap : snap.data;
      },
      list: async function (slot) {
        if (slot) {
          const idx = await stateReq("GET", "/" + encodeURIComponent(String(slot)) + "?history=1", undefined, true);
          return idx ? (idx.revisions || []) : [];
        }
        return (await stateReq("GET", "")).slots || [];
      },
      branch: function (slot, name, rev) {
        return stateReq("POST", "/" + encodeURIComponent(String(slot || "")) + "/branch", { name: String(name || ""), rev: rev ? String(rev) : "" });
      },
      delete: function (slot) { return stateReq("DELETE", "/" + encodeURIComponent(String(slot || ""))); }
    },
    net: {
      relay: async function (input, init) {
        const info = requireSidecar();
        if (!NativeFetch) throw new Error("fetch unavailable");
        const isReq = typeof Request !== "undefined" && input instanceof Request;
        const absUrl = new URL(isReq ? input.url : String(input || ""), location.href).href;
        const method = ((init && init.method) || (isReq && input.method) || "GET").toUpperCase();
        const hdrs = headersToObj((init && init.headers) || (isReq ? input.headers : null));

        let bodyText = "", bodyBase64 = "";
        const rawBody = init && init.body !== undefined ? init.body : (isReq && method !== "GET" && method !== "HEAD" ? await input.clone().text() : undefined);
        if (typeof rawBody === "string") bodyText = rawBody;
        else if (rawBody instanceof ArrayBuffer || ArrayBuffer.isView(rawBody)) {
          const view = rawBody instanceof ArrayBuffer ? new Uint8Array(rawBody) : new Uint8Array(rawBody.buffer, rawBody.byteOffset, rawBody.byteLength);
          let bin = "";
          for (let i = 0; i < view.length; i++) bin += String.fromCharCode(view[i]);
          bodyBase64 = btoa(bin);
        } else if (rawBody != null) bodyText = String(rawBody);

        const resp = await NativeFetch(info.url + "/api/relay", {
          method: "POST",
          redirect: "error", credentials: "omit", referrerPolicy: "no-referrer",
          headers: { "X-Voodoo-Token": info.token, "Content-Type": "application/json" },
          body: JSON.stringify({ url: absUrl, method: method, headers: hdrs, body: bodyText, bodyBase64: bodyBase64 }),
          signal: (init && init.signal) || ac.signal
        });
        const data = await resp.json().catch(function () { return {}; });
        if (!resp.ok) throw new Error((data && data.error) || ("relay error " + resp.status));

        const st = Number(data.status) || 200;
        const payload = (st === 204 || st === 205 || st === 304) ? null : (data.bodyBase64 ? decodeBase64Bytes(data.bodyBase64) : (data.body || ""));
        return new Response(payload, { status: st, statusText: data.statusText || "", headers: data.headers || {} });
      },
      interceptFetch: function (matcher, handler) {
        if (typeof handler !== "function") return function () {};
        const hook = { matcher: matcher, handler: handler };
        fetchHooks.push(hook);
        if (!fetchPatched && NativeFetch) {
          fetchPatched = true;
          api.patch(window, "fetch", function (origFetch) {
            return function voodooFetch(input, init) {
              const isReq = typeof Request !== "undefined" && input instanceof Request;
              const reqUrl = isReq ? input.url : String(input || "");
              const reqMethod = ((init && init.method) || (isReq && input.method) || "GET").toUpperCase();
              const matched = fetchHooks.filter(function (h) { return matchRule(h.matcher, reqUrl, init); });
              if (matched.length === 0) return origFetch.call(window, input, init);

              function dispatch(idx, curIn, curInit) {
                if (idx >= matched.length) return origFetch.call(window, curIn, curInit);
                const cUrl = (typeof Request !== "undefined" && curIn instanceof Request) ? curIn.url : String(curIn || "");
                const cMethod = ((curInit && curInit.method) || (curIn && curIn.method) || reqMethod).toUpperCase();
                let nextCalled = false;
                const ctx = {
                  url: cUrl, method: cMethod, input: curIn, init: curInit,
                  proceed: function (nIn, nInit) {
                    nextCalled = true;
                    return dispatch(idx + 1, nIn !== undefined ? nIn : curIn, nInit !== undefined ? nInit : curInit);
                  },
                  respond: function (body, respInit) { return new Response(body, respInit); },
                  respondJson: function (obj, status, hdrs) {
                    return new Response(JSON.stringify(obj), { status: status || 200, headers: Object.assign({ "Content-Type": "application/json" }, hdrs) });
                  },
                  relay: function (nIn, nInit) { return api.net.relay(nIn !== undefined ? nIn : curIn, nInit !== undefined ? nInit : curInit); }
                };
                return Promise.resolve(matched[idx].handler(ctx)).then(function (res) {
                  if ((typeof Response !== "undefined" && res instanceof Response) || nextCalled) return res;
                  if (res && typeof res === "object") {
                    const nextInit = Object.assign({}, curInit || {});
                    if (res.method !== undefined) nextInit.method = res.method;
                    if (res.headers !== undefined) nextInit.headers = res.headers;
                    if (res.body !== undefined) nextInit.body = res.body;
                    return dispatch(idx + 1, res.url !== undefined ? res.url : curIn, nextInit);
                  }
                  return dispatch(idx + 1, curIn, curInit);
                });
              }
              return dispatch(0, input, init);
            };
          });
        }
        return function () { removeArrayItem(fetchHooks, hook); };
      },
      interceptWS: function (matcher, handler) {
        if (typeof handler !== "function") return function () {};
        const hook = { matcher: matcher, handler: handler };
        wsHooks.push(hook);
        if (!wsPatched && NativeWS) {
          wsPatched = true;
          api.patch(window, "WebSocket", function (OrigWS) {
            function VoodooWebSocket(url, protocols) {
              let curURL = String(url || ""), curProto = protocols;
              const sendHooks = [], byEv = { message: [], open: [], close: [] };
              for (const h of wsHooks) {
                if (!matchRule(h.matcher, curURL, curProto)) continue;
                const res = h.handler({ url: curURL, protocols: curProto });
                if (!res || typeof res !== "object") continue;
                if (res.url !== undefined) curURL = String(res.url);
                if (res.protocols !== undefined) curProto = res.protocols;
                if (typeof res.onSend === "function") sendHooks.push(res.onSend);
                if (typeof res.onMessage === "function") byEv.message.push(res.onMessage);
                if (typeof res.onOpen === "function") byEv.open.push(res.onOpen);
                if (typeof res.onClose === "function") byEv.close.push(res.onClose);
              }
              const sock = curProto !== undefined ? new OrigWS(curURL, curProto) : new OrigWS(curURL);
              if (sendHooks.length > 0) {
                const origSend = sock.send.bind(sock);
                sock.send = function (data) {
                  let payload = data;
                  for (const fn of sendHooks) {
                    const out = fn(payload, origSend);
                    if (out === false) return;
                    if (out !== undefined) payload = out;
                  }
                  return origSend(payload);
                };
                cleanups.push(function () { try { delete sock.send; } catch (_) {} });
              }
              for (const evName of ["message", "open", "close"]) {
                if (byEv[evName].length === 0) continue;
                sock.addEventListener(evName, function (ev) {
                  for (const fn of byEv[evName]) try { fn(ev, sock); } catch (_) {}
                }, { signal: ac.signal });
              }
              return sock;
            }
            VoodooWebSocket.prototype = OrigWS.prototype;
            Object.setPrototypeOf(VoodooWebSocket, OrigWS);
            for (const c of ["CONNECTING", "OPEN", "CLOSING", "CLOSED"]) VoodooWebSocket[c] = OrigWS[c];
            return VoodooWebSocket;
          });
        }
        return function () { removeArrayItem(wsHooks, hook); };
      }
    }
  };

  // Web tabs never receive a Sidecar capability. Storage follows the document
  // origin and tab, while BroadcastChannel only reaches same-origin peers.
  if (cfg.browser) {
    const prefix = "voodoo." + appId + "." + cfg.tab + ".";
    const history = slot => JSON.parse(sessionStorage.getItem(prefix + slot) || "[]");
    api.state = {
      async save(slot, data, meta) {
        const rows = history(slot).slice(-31);
        const seq = (rows.at(-1)?.seq || 0) + 1;
        const rec = { app: appId, slot, seq, rev: String(seq), createdAt: new Date().toISOString(), data, meta };
        sessionStorage.setItem(prefix + slot, JSON.stringify([...rows, rec]));
        return rec;
      },
      async load(slot, options) {
        const rev = typeof options === "string" ? options : options?.rev;
        const rows = history(slot);
        const rec = rev ? rows.find(x => x.rev === rev) : rows.at(-1);
        return (options?.full ? rec : rec?.data) ?? null;
      },
      async list(slot) {
        if (slot) return history(slot).map(({ data, ...meta }) => meta);
        return Object.keys(sessionStorage).filter(k => k.startsWith(prefix)).map(k => ({ app: appId, slot: k.slice(prefix.length) }));
      },
      async branch(slot, name, rev) {
        const rec = await this.load(slot, { full: true, rev });
        if (!rec) throw new Error("Missing revision");
        return this.save(name, rec.data, rec.meta);
      },
      async delete(slot) { sessionStorage.removeItem(prefix + slot); }
    };
    function channel(name) {
      const ch = new BroadcastChannel("voodoo." + appId + "." + name);
      cleanups.push(() => ch.close());
      return ch;
    }
    let bus;
    function tabBus() {
      if (!bus) {
        bus = channel("bus");
        bus.onmessage = ({ data: msg }) => {
          for (const [pattern, fns] of busHandlers) {
            if (matchGlob(pattern, String(msg?.topic))) for (const fn of fns) fn(msg.data, msg);
          }
        };
      }
      return bus;
    }
    api.bus = {
      emit(topic, data) { tabBus().postMessage({ topic, data }); return true; },
      on(topic, fn) { tabBus(); const set = addToSetMap(busHandlers, topic, fn); return () => set.delete(fn); },
      close() { bus?.close(); bus = null; busHandlers.clear(); }
    };
    api.room = (id, opts = {}) => {
      const ch = channel("room." + id);
      const self = { id: cfg.tab, app: appId, name: opts.name, meta: opts.meta };
      const peers = new Map([[self.id, self]]), handlers = new Map();
      function emit(event, data, msg) { for (const fn of handlers.get(event) || []) fn(data, msg); }
      function send(type, extra) { ch.postMessage({ type, from: self.id, peer: self, ...extra }); return true; }
      ch.onmessage = ({ data: msg }) => {
        if (!msg?.peer?.id || (msg.to && msg.to !== self.id)) return;
        if (msg.type === "msg") {
          emit("message", msg.data, msg);
          if (msg.event) emit(msg.event, msg.data, msg);
          return;
        }
        if (msg.type === "leave") peers.delete(msg.from);
        else if (peers.size < 128) peers.set(msg.from, msg.peer);
        if (msg.type === "join") send("peer_meta", { to: msg.from });
        emit(msg.type, msg.type === "leave" ? msg.from : msg.peer, msg);
        emit("peers", Array.from(peers.values()), msg);
      };
      send("join");
      let closed = false;
      function close() { if (!closed) { closed = true; send("leave"); ch.close(); } }
      cleanups.push(close);
      return {
        self, ready: Promise.resolve(self), peers: () => Array.from(peers.values()), close,
        send(data, options = {}) { return !closed && send("msg", { data, event: options.event, to: options.to }); },
        setMeta(meta) { self.meta = meta; return send("peer_meta"); },
        on(event, fn) {
          if (typeof event === "function") { fn = event; event = "message"; }
          const set = addToSetMap(handlers, event, fn);
          return () => set.delete(fn);
        }
      };
    };
  }

  if (cfg.schema === 3) {
    const caps = new Set(cfg.capabilities);
    if (!caps.has("bus")) delete api.bus;
    else if (modID) state.receive = (topic, data) => {
      if (!state.active) return;
      for (const [pattern, fns] of busHandlers) {
        if (matchGlob(pattern, topic)) for (const fn of fns) fn(data, { topic, data });
      }
    };
    if (!caps.has("state")) delete api.state;
    if (!caps.has("room")) delete api.room;
    delete api.sidecar;
    delete api.net;
  }

  if (document.readyState === "loading" && !document.body) {
    await new Promise(function (resolve) {
      const done = function () {
        document.removeEventListener("DOMContentLoaded", done);
        state.onCancelDeferred = null;
        resolve();
      };
      state.onCancelDeferred = done;
      document.addEventListener("DOMContentLoaded", done, { once: true });
    });
    if (!state.active) return { ok: true, cancelled: true, rev: REV };
  }

  try {
    const ret = await modFn(api);
    if (typeof ret === "function") {
      if (state.active) cleanups.push(ret);
      else try { ret(); } catch (_) {}
    }
    if (!state.active) {
      state.teardown();
      return { ok: true, cancelled: true, rev: REV };
    }
    return { ok: true, rev: REV };
  } catch (err) {
    try { state.teardown(); } catch (_) {}
    return { ok: false, error: err && err.stack ? String(err.stack) : String(err) };
  }
})
