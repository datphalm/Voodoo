(async function (opts, evalFn) {
  function clamp(n, min, max, fallback) {
    if (typeof n !== "number" || !isFinite(n)) return fallback;
    return Math.max(min, Math.min(max, Math.floor(n)));
  }

  function trimText(s, max) {
    const clean = String(s || "").replace(/\s+/g, " ").trim();
    if (clean.length <= max) return clean;
    return clean.slice(0, max - 3) + "...";
  }

  function safeGet(obj, key) {
    try {
      return { ok: true, value: obj[key] };
    } catch (err) {
      return { ok: false, error: err && err.message ? err.message : String(err) };
    }
  }

  function isNodeLike(v) {
    return typeof Node !== "undefined" && v instanceof Node;
  }

  function summarizeNodeRef(v) {
    if (typeof Element !== "undefined" && v instanceof Element) {
      let s = "<" + v.tagName.toLowerCase();
      if (v.id) s += "#" + v.id;
      if (v.classList && v.classList.length > 0) {
        s += "." + Array.prototype.slice.call(v.classList, 0, 3).join(".");
      }
      return s + ">";
    }
    return "[" + String(v && v.nodeName ? v.nodeName : "Node") + "]";
  }

  function normalizeEvalValue(root) {
    const seen = new WeakSet();
    const MAX_DEPTH = 5;
    const MAX_ITEMS = 50;
    const MAX_STR = 2000;
    let remaining = 2048, truncated = false;

    function walk(v, depth) {
      if (--remaining < 0) { truncated = true; return "..."; }
      if (v === undefined) return "[undefined]";
      if (v === null || typeof v === "boolean") return v;
      if (typeof v === "number") return isFinite(v) ? v : String(v);
      if (typeof v === "bigint") return v.toString() + "n";
      if (typeof v === "string") {
        if (v.length <= MAX_STR) return v;
        truncated = true;
        return v.slice(0, MAX_STR - 3) + "...";
      }
      if (typeof v === "symbol") return String(v);
      if (typeof v === "function") return "[Function " + (v.name || "anonymous") + "]";
      if (v instanceof Error) {
        return { name: v.name || "Error", message: v.message || "", stack: trimText(v.stack || "", 400) };
      }
      if (v instanceof Date) return isNaN(v.getTime()) ? "Invalid Date" : v.toISOString();
      if (v instanceof RegExp) return String(v);
      if (isNodeLike(v)) return summarizeNodeRef(v);
      if (typeof v !== "object") return String(v);

      if (seen.has(v)) return "[Circular]";
      if (depth >= MAX_DEPTH) {
        truncated = true;
        return Array.isArray(v) ? "[Array(" + v.length + ")]" : "[Object]";
      }
      seen.add(v);

      try {
        if (Array.isArray(v)) {
          const out = [];
          const len = Math.min(v.length, MAX_ITEMS);
          for (let i = 0; i < len; i++) out.push(walk(v[i], depth + 1));
          if (v.length > len) {
            truncated = true;
            out.push("...+" + (v.length - len) + " more");
          }
          return out;
        }
        if (v instanceof Map) {
          const out = { __type: "Map", size: v.size, entries: [] };
          let n = 0;
          for (const pair of v.entries()) {
            if (n++ >= MAX_ITEMS || remaining <= 0) { truncated = true; break; }
            out.entries.push([walk(pair[0], depth + 1), walk(pair[1], depth + 1)]);
          }
          return out;
        }
        if (v instanceof Set) {
          const out = { __type: "Set", size: v.size, values: [] };
          let n = 0;
          for (const item of v.values()) {
            if (n++ >= MAX_ITEMS || remaining <= 0) { truncated = true; break; }
            out.values.push(walk(item, depth + 1));
          }
          return out;
        }
        const out = Object.create(null);
        const keys = Object.keys(v);
        const limit = Math.min(keys.length, MAX_ITEMS);
        for (let i = 0; i < limit; i++) {
          const k = keys[i];
          if (k.length > MAX_STR || remaining <= 0) { truncated = true; continue; }
          const got = safeGet(v, k);
          out[k] = got.ok ? walk(got.value, depth + 1) : "[Threw: " + got.error + "]";
        }
        if (keys.length > limit) {
          truncated = true;
          out.__moreKeys = keys.length - limit;
        }
        return out;
      } finally {
        seen.delete(v);
      }
    }

    if (root === undefined) return { type: "undefined" };
    if (root === null) return { type: "null", value: null };
    const t = Array.isArray(root) ? "array" : (isNodeLike(root) ? "node" : typeof root);
    return { type: t, value: walk(root, 0), truncated };
  }

  if (typeof evalFn === "function") {
    const val = await evalFn();
    return normalizeEvalValue(val);
  }

  const result = {};

  if (opts && opts.dom) {
    const selector = (opts.selector && String(opts.selector).trim()) || "body";
    const maxDepth = clamp(opts.depth, 1, 10, 4);
    const maxNodes = 180;
    const maxChildren = 25;
    const skipTags = { SCRIPT: true, STYLE: true, NOSCRIPT: true, TEMPLATE: true };
    const attrKeys = [
      "role", "aria-label", "aria-expanded", "aria-selected",
      "data-testid", "data-list-id", "name", "type", "placeholder", "href"
    ];

    let rootEl = null;
    try {
      rootEl = document.querySelector(selector);
    } catch (err) {
      throw new Error("invalid CSS selector " + JSON.stringify(selector) + ": " + (err && err.message ? err.message : String(err)));
    }
    if (!rootEl && !opts.selector) rootEl = document.documentElement;

    let emitted = 0;
    let truncated = 0;

    function directText(el) {
      if (!el.childNodes || el.childNodes.length === 0) return "";
      let buf = "";
      for (let i = 0; i < el.childNodes.length; i++) {
        const cn = el.childNodes[i];
        if (cn.nodeType === 3 && cn.nodeValue) {
          buf += " " + cn.nodeValue;
          if (buf.length >= 160) break;
        }
      }
      return trimText(buf, 60);
    }

    function walkDOM(el, depth) {
      if (!el || emitted >= maxNodes) {
        truncated++;
        return null;
      }
      const tag = el.tagName ? el.tagName.toLowerCase() : "node";
      emitted++;

      const node = { tag: tag };
      if (el.id) node.id = String(el.id);

      if (el.classList && el.classList.length > 0) {
        const cls = [];
        let chars = 0;
        for (let i = 0; i < el.classList.length && cls.length < 4; i++) {
          const c = String(el.classList[i]);
          if (chars + c.length > 80 && cls.length > 0) break;
          cls.push(c);
          chars += c.length;
        }
        if (cls.length > 0) node.classes = cls;
      }

      let attrs = null;
      for (let i = 0; i < attrKeys.length; i++) {
        const k = attrKeys[i];
        const v = el.getAttribute ? el.getAttribute(k) : null;
        if (v !== null && v !== "") {
          if (!attrs) attrs = {};
          attrs[k] = trimText(v, 80);
        }
      }
      if (el.hasAttribute && el.hasAttribute("data-voodoo")) {
        if (!attrs) attrs = {};
        attrs["data-voodoo"] = "true";
      }
      if (attrs) node.attrs = attrs;

      if (typeof el.getBoundingClientRect === "function") {
        const r = el.getBoundingClientRect();
        if (r.width === 0 && r.height === 0) {
          node.rect = "hidden";
        } else {
          node.rect = Math.round(r.width) + "x" + Math.round(r.height) + "@" + Math.round(r.left) + "," + Math.round(r.top);
        }
      }

      const text = directText(el);
      if (text) node.text = text;

      if (tag === "svg") return node;

      const rawChildren = el.children || [];
      let visibleCount = 0;
      for (let i = 0; i < rawChildren.length; i++) {
        if (!skipTags[rawChildren[i].tagName]) visibleCount++;
      }
      if (visibleCount === 0) return node;

      if (depth >= maxDepth) {
        node.moreChildren = visibleCount;
        truncated += visibleCount;
        return node;
      }

      const children = [];
      let overflow = 0;
      for (let i = 0; i < rawChildren.length; i++) {
        const child = rawChildren[i];
        if (skipTags[child.tagName]) continue;
        if (children.length >= maxChildren || emitted >= maxNodes) {
          overflow++;
          truncated++;
          continue;
        }
        const built = walkDOM(child, depth + 1);
        if (built) children.push(built);
      }
      if (children.length > 0) node.children = children;
      if (overflow > 0) node.moreChildren = overflow;
      return node;
    }

    const domSummary = {
      title: String(document.title || ""),
      url: String(location.href || ""),
      readyState: String(document.readyState || ""),
      viewport: String(window.innerWidth || 0) + "x" + String(window.innerHeight || 0),
      totalElements: document.getElementsByTagName("*").length,
      selector: selector,
      matched: !!rootEl,
      emittedNodes: 0
    };
    if (rootEl) {
      domSummary.root = walkDOM(rootEl, 1);
      domSummary.emittedNodes = emitted;
      if (truncated > 0) domSummary.truncatedNodes = truncated;
    }
    result.dom = domSummary;
  }

  if (opts && (opts.globals || opts.modules)) {
    const baseline = new Set([
      "window", "self", "document", "name", "location", "customElements", "history",
      "navigation", "locationbar", "menubar", "personalbar", "scrollbars", "statusbar",
      "toolbar", "status", "closed", "frames", "length", "top", "opener", "parent",
      "frameElement", "navigator", "clientInformation", "origin", "external", "screen",
      "innerWidth", "innerHeight", "scrollX", "pageXOffset", "scrollY", "pageYOffset",
      "visualViewport", "screenX", "screenY", "outerWidth", "outerHeight", "devicePixelRatio",
      "screenLeft", "screenTop", "styleMedia", "performance", "crypto", "indexedDB",
      "sessionStorage", "localStorage", "caches", "cookieStore", "speechSynthesis",
      "trustedTypes", "crossOriginIsolated", "isSecureContext", "originAgentCluster",
      "scheduler", "chrome", "alert", "confirm", "prompt", "print", "postMessage",
      "atob", "btoa", "setTimeout", "clearTimeout", "setInterval", "clearInterval",
      "queueMicrotask", "structuredClone", "fetch", "requestAnimationFrame",
      "cancelAnimationFrame", "requestIdleCallback", "cancelIdleCallback",
      "getComputedStyle", "matchMedia", "open", "close", "focus", "blur",
      "scroll", "scrollTo", "scrollBy", "getSelection", "reportError", "createImageBitmap",
      "undefined", "NaN", "Infinity", "eval", "isFinite", "isNaN", "parseFloat", "parseInt",
      "decodeURI", "decodeURIComponent", "encodeURI", "encodeURIComponent", "escape", "unescape"
    ]);

    let iframe = null;
    let usedIframe = false;
    try {
      if (document.documentElement) {
        iframe = document.createElement("iframe");
        iframe.style.display = "none";
        document.documentElement.appendChild(iframe);
        if (iframe.contentWindow) {
          const names = Object.getOwnPropertyNames(iframe.contentWindow);
          for (let i = 0; i < names.length; i++) baseline.add(names[i]);
          usedIframe = true;
        }
      }
    } catch (_) {
    } finally {
      if (iframe && iframe.parentNode) {
        try { iframe.parentNode.removeChild(iframe); } catch (_) {}
      }
    }

    const ownNames = Object.getOwnPropertyNames(window);
    const customNames = [];
    for (let i = 0; i < ownNames.length; i++) {
      const k = ownNames[i];
      if (baseline.has(k) || /^\d+$/.test(k)) continue;
      const g = safeGet(window, k);
      if (g.ok && g.value && typeof g.value === "object" && g.value.window === g.value) continue;
      if (!usedIframe && (k.startsWith("on") || k.startsWith("webkit") || /^[A-Z].*/.test(k))) {
        if (g.ok && typeof g.value === "function" && String(g.value).includes("[native code]")) continue;
      }
      customNames.push(k);
    }

    const rt = {
      nodeIntegration: typeof window.require === "function" || !!(window.process && window.process.versions && window.process.versions.electron)
    };

    if (window.__voodoo && typeof window.__voodoo === "object") {
      rt.voodoo = {
        active: !!window.__voodoo.active,
        script: String(window.__voodoo.script || ""),
        rev: String(window.__voodoo.rev || "")
      };
      if (window.__voodoo.sidecar && window.__voodoo.sidecar.url) {
        rt.voodoo.sidecarUrl = String(window.__voodoo.sidecar.url);
      }
    }

    function previewVal(v) {
      if (v === null) return "null";
      if (v === undefined) return "undefined";
      const t = typeof v;
      if (t === "string") return JSON.stringify(trimText(v, 50));
      if (t === "number" || t === "boolean" || t === "bigint") return String(v);
      if (t === "function") return "fn " + (v.name || "anon") + "(" + v.length + ")";
      if (Array.isArray(v)) return "Array(" + v.length + ")";
      if (isNodeLike(v)) return summarizeNodeRef(v);
      if (t === "object") {
        try {
          const ks = Object.keys(v);
          return "{" + ks.slice(0, 4).join(", ") + (ks.length > 4 ? ", ..." : "") + "}";
        } catch (_) {
          return "[Object]";
        }
      }
      return t;
    }

    const bridges = [];
    for (let i = 0; i < customNames.length && bridges.length < 16; i++) {
      const k = customNames[i];
      if (k === "__voodoo" || k.startsWith("webpackChunk") || k.startsWith("webpackJsonp") || k.startsWith("__REACT") || k.startsWith("__REDUX")) {
        continue;
      }
      const got = safeGet(window, k);
      if (!got.ok || !got.value || typeof got.value !== "object" || Array.isArray(got.value) || isNodeLike(got.value) || got.value === window) {
        continue;
      }
      let keys = [];
      try { keys = Object.keys(got.value); } catch (_) { continue; }
      const frozen = Object.isFrozen(got.value);
      const nameMatch = /^(DiscordNative|electron|electronAPI|ipcRenderer|vscode|__ELECTRON)/i.test(k) || /(Native|Bridge|IPC|Preload)$/i.test(k);
      if (!nameMatch && !(frozen && keys.length >= 1)) continue;
      const formatted = [];
      for (let j = 0; j < keys.length && formatted.length < 24; j++) {
        const subKey = keys[j];
        const sub = safeGet(got.value, subKey);
        if (!sub.ok) {
          formatted.push(subKey);
          continue;
        }
        if (typeof sub.value === "function") {
          formatted.push(subKey + "()");
        } else if (sub.value && typeof sub.value === "object" && !Array.isArray(sub.value)) {
          let subKeys = [];
          try { subKeys = Object.keys(sub.value); } catch (_) {}
          if (subKeys.length > 0) {
            formatted.push(subKey + ":{" + subKeys.slice(0, 4).join(",") + (subKeys.length > 4 ? ",..." : "") + "}");
          } else {
            formatted.push(subKey);
          }
        } else {
          formatted.push(subKey);
        }
      }
      bridges.push({ name: k, frozen: frozen, keys: formatted });
    }
    if (bridges.length > 0) rt.bridges = bridges;

    if (opts.modules) {
      const bundlers = [];
      for (let i = 0; i < ownNames.length; i++) {
        const k = ownNames[i];
        if (k.startsWith("webpackChunk") || k.startsWith("webpackJsonp")) {
          const got = safeGet(window, k);
          if (!got.ok || !Array.isArray(got.value)) continue;
          const arr = got.value;
          let modCount = 0;
          for (let c = 0; c < arr.length; c++) {
            const entry = arr[c];
            if (Array.isArray(entry) && entry[1] && typeof entry[1] === "object") {
              try { modCount += Object.keys(entry[1]).length; } catch (_) {}
            }
          }
          bundlers.push({
            kind: "webpack",
            global: k,
            chunks: arr.length,
            modules: modCount,
            detail: typeof arr.push === "function" && arr.push !== Array.prototype.push ? "active chunk loader" : "array"
          });
        }
      }
      if (typeof window.__webpack_require__ === "function" && bundlers.every(function (b) { return b.kind !== "webpack"; })) {
        let modCount = 0;
        try {
          if (window.__webpack_require__.m && typeof window.__webpack_require__.m === "object") {
            modCount = Object.keys(window.__webpack_require__.m).length;
          }
        } catch (_) {}
        bundlers.push({ kind: "webpack", global: "__webpack_require__", modules: modCount });
      }

      const candidates = [];
      ["#app-mount", "#root", "#app", "#__next"].forEach(function (sel) {
        const el = document.querySelector(sel);
        if (el) candidates.push({ sel: sel, el: el });
      });
      if (document.body && document.body.children) {
        for (let i = 0; i < document.body.children.length && i < 8; i++) {
          const el = document.body.children[i];
          const sel = el.id ? "#" + el.id : el.tagName.toLowerCase();
          if (candidates.every(function (c) { return c.el !== el; })) {
            candidates.push({ sel: sel, el: el });
          }
        }
      }

      let reactRecorded = false;
      for (let i = 0; i < candidates.length && !reactRecorded; i++) {
        const c = candidates[i];
        let keys = [];
        try { keys = Object.keys(c.el); } catch (_) { continue; }
        const rk = keys.find(function (k) {
          return k.startsWith("__reactContainer$") || k.startsWith("__reactFiber$") || k === "_reactRootContainer";
        });
        if (!rk) continue;
        let f = c.el[rk];
        if (f && f.current) f = f.current;
        if (f && f._internalRoot && f._internalRoot.current) f = f._internalRoot.current;
        const comps = [];
        const seenComps = new Set();
        const stack = f ? [f] : [];
        let steps = 0;
        while (stack.length > 0 && steps < 80 && comps.length < 12) {
          const cur = stack.pop();
          steps++;
          if (!cur || typeof cur !== "object") continue;
          const tp = cur.type;
          let cname = "";
          if (typeof tp === "function") {
            cname = tp.displayName || tp.name || "";
          } else if (tp && typeof tp === "object") {
            cname = tp.displayName ||
              (tp.render && (tp.render.displayName || tp.render.name)) ||
              (tp.type && (tp.type.displayName || tp.type.name)) || "";
          }
          if (cname && !seenComps.has(cname)) {
            seenComps.add(cname);
            comps.push(cname);
          }
          if (cur.sibling) stack.push(cur.sibling);
          if (cur.child) stack.push(cur.child);
        }
        bundlers.push({
          kind: "react",
          root: c.sel,
          components: comps,
          detail: window.__REACT_DEVTOOLS_GLOBAL_HOOK__ ? "devtools hook + fiber root" : "fiber root mounted"
        });
        reactRecorded = true;
      }
      if (!reactRecorded && window.__REACT_DEVTOOLS_GLOBAL_HOOK__) {
        bundlers.push({ kind: "react", global: "__REACT_DEVTOOLS_GLOBAL_HOOK__", detail: "devtools hook" });
      }
      if (window.__vite_plugin_react_preamble_installed__ || document.querySelector('script[src*="/@vite/"]')) {
        bundlers.push({ kind: "vite", detail: "vite runtime detected" });
      }
      if (window.__NEXT_DATA__) bundlers.push({ kind: "nextjs", global: "__NEXT_DATA__" });
      if (window.__VUE__ || window.__VUE_DEVTOOLS_GLOBAL_HOOK__) bundlers.push({ kind: "vue", detail: "vue runtime" });
      if (window.__REDUX_DEVTOOLS_EXTENSION__) bundlers.push({ kind: "redux", global: "__REDUX_DEVTOOLS_EXTENSION__" });
      if (window.__PINIA__) bundlers.push({ kind: "pinia", global: "__PINIA__" });
      if (window.__MOBX_DEVTOOLS_GLOBAL_HOOK__) bundlers.push({ kind: "mobx", global: "__MOBX_DEVTOOLS_GLOBAL_HOOK__" });

      if (bundlers.length > 0) rt.bundlers = bundlers;
    }

    if (opts.globals) {
      const globals = [];
      let totalCustom = 0;
      for (let i = 0; i < customNames.length; i++) {
        const k = customNames[i];
        if (k === "__voodoo") continue;
        totalCustom++;
        if (globals.length >= 60) continue;
        const got = safeGet(window, k);
        if (!got.ok) {
          globals.push({ name: k, type: "getter-error", preview: trimText(got.error, 60) });
          continue;
        }
        const t = Array.isArray(got.value) ? "array" : (got.value === null ? "null" : typeof got.value);
        globals.push({ name: k, type: t, preview: previewVal(got.value) });
      }
      rt.totalCustomGlobals = totalCustom;
      if (globals.length > 0) rt.globals = globals;
    }

    result.runtime = rt;
  }

  return result;
})
