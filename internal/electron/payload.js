(async function (REV, SCRIPT_NAME, modFn) {
  if (typeof window === "undefined" || window !== window.top) {
    return { ok: true, skipped: "subframe" };
  }

  const prev = window.__voodoo;
  if (prev && prev.active && prev.rev === REV && prev.doc === document) {
    return { ok: true, dedup: true, rev: REV };
  }
  if (prev && typeof prev.teardown === "function") {
    try { prev.teardown(); } catch (_) {}
  }

  const ac = new AbortController();
  const nodes = new Set();
  const cleanups = [];
  const intervals = new Set();
  const timeouts = new Set();
  const observers = new Set();
  const patches = [];

  const state = {
    rev: REV,
    script: SCRIPT_NAME,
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
      for (const id of intervals) clearInterval(id);
      intervals.clear();
      for (const id of timeouts) clearTimeout(id);
      timeouts.clear();
      for (const obs of observers) {
        try { obs.disconnect(); } catch (_) {}
      }
      observers.clear();
      while (patches.length > 0) {
        const p = patches.pop();
        try {
          if (p.hadOwn) p.obj[p.key] = p.orig;
          else delete p.obj[p.key];
        } catch (_) {}
      }
      if (typeof window.__voodooCleanup === "function") {
        const fn = window.__voodooCleanup;
        delete window.__voodooCleanup;
        try { fn(); } catch (_) {}
      }
      while (cleanups.length > 0) {
        const fn = cleanups.pop();
        try { fn(); } catch (_) {}
      }
      for (const el of nodes) {
        try { el.remove(); } catch (_) {}
      }
      nodes.clear();
      try {
        document.querySelectorAll("[data-voodoo]").forEach(function (el) { el.remove(); });
      } catch (_) {}
      if (window.__voodoo === state) {
        delete window.__voodoo;
      }
    }
  };

  window.__voodoo = state;

  const api = {
    rev: REV,
    script: SCRIPT_NAME,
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
      if (el && typeof el.setAttribute === "function") {
        el.setAttribute("data-voodoo", "");
      }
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
      id = setTimeout.apply(null, [function () {
        timeouts.delete(id);
        fn.apply(this, arguments);
      }, ms].concat(args));
      timeouts.add(id);
      return id;
    },
    observe: function (observer, target, opts) {
      observer.observe(target, opts);
      observers.add(observer);
      return observer;
    },
    patch: function (obj, key, wrapper) {
      const hadOwn = Object.prototype.hasOwnProperty.call(obj, key);
      const orig = obj[key];
      patches.push({ obj: obj, key: key, hadOwn: hadOwn, orig: orig });
      obj[key] = wrapper(orig);
      return orig;
    }
  };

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
    if (!state.active) {
      return { ok: true, cancelled: true, rev: REV };
    }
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
