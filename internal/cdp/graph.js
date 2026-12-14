(key, op, arg) => {
  const symbol = Symbol.for(key);
  let g = window[symbol];
  if (op === "close") {
    if (!g) return;
    g.observer.disconnect();
    clearTimeout(g.timer);
    let failure;
    for (const id of Array.from(g.undo.keys()).reverse()) {
      try { g.restore(id); } catch (err) { failure ??= err; }
    }
    if (failure) throw failure;
    delete window[symbol];
    return;
  }
  if (!g) {
    const ids = new WeakMap(), nodes = new Map(), undo = new Map();
    const epoch = String(performance.timeOrigin) + "-";
    let next = 0;
    const id = el => {
      if (!el) return "";
      if (!ids.has(el)) ids.set(el, epoch + (++next));
      return ids.get(el);
    };
    const read = (el, name) => {
      if (name === "hidden") return el.hasAttribute("hidden");
      if (name === "text" && el.childNodes.length === 1 && el.firstChild.nodeType === 3 &&
          el.firstChild.length <= 1024 && !el.closest("script,style,noscript,textarea,[contenteditable]")) {
        return el.firstChild.data;
      }
      throw Error("Unavailable state cell");
    };
    const put = (el, name, value) => {
      if (name === "hidden") {
        if (value === null) el.removeAttribute("hidden");
        else el.setAttribute("hidden", value);
      } else el.firstChild.data = value;
    };
    const restore = token => {
      const entry = undo.get(token);
      if (!entry) throw Error("Unknown graph rollback");
      const {el, name, before, after} = entry;
      let successor;
      for (const e of undo.values()) {
        if (e === entry) successor = null;
        else if (successor === null && e.el === el && e.name === name) { successor = e; break; }
      }
      if (successor) successor.before = before;
      else if (el.isConnected) {
        if (read(el, name) !== after) throw Error("State changed outside the mod stack");
        put(el, name, before);
      }
      undo.delete(token);
    };
    const observer = new MutationObserver(() => {
      if (g.timer) return;
      g.timer = setTimeout(() => {
        g.timer = 0;
        if (typeof window[key] === "function") window[key]("");
      }, 140);
    });
    observer.observe(document, {childList:true,subtree:true,characterData:true,attributes:true,
      attributeFilter:["id","class","role","aria-label","hidden","disabled","aria-checked","title","data-testid"]});
    g = {id,nodes,undo,restore,read,put,observer,revision:1,serial:0};
    Object.defineProperty(window, symbol, {value:g, configurable:true});
  }
  const {id,nodes,undo,read,put} = g;
  if (op === "query") {
    const out = [], seen = new Set();
    const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_ELEMENT, {
      acceptNode: el => /^(HEAD|STYLE|SCRIPT|NOSCRIPT|TEMPLATE|TEXTAREA)$/.test(el.tagName) ?
        NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT
    });
    let el = walker.currentNode;
    for (; el && out.length < 1024; el = walker.nextNode()) {
      const attrs = { tag: el.localName };
      for (const k of ["id","class","role","title","aria-label","aria-checked","disabled","data-testid"]) {
        const val = el.getAttribute(k);
        if (val !== null) attrs[k] = val.slice(0,192);
      }
      const nodeID = id(el), before = nodes.get(nodeID);
      const cells = [{name:"hidden", value:read(el,"hidden"), writable:true}];
      const actions = [{name:"hide",reversible:true},{name:"show",reversible:true}];
      let text = "";
      try {
        text = read(el,"text");
        cells.push({name:"text",value:text,writable:true});
        actions.push({name:"setText",reversible:true});
      } catch {}
      const signature = JSON.stringify([id(el.parentElement),attrs,cells]);
      const revision = before?.signature === signature ? before.revision : ++g.revision;
      nodes.set(nodeID,{el,signature,revision,text,hidden:cells[0].value});
      seen.add(nodeID);
      for (const cell of cells) cell.revision = revision;
      out.push({id:nodeID,parent:id(el.parentElement),provider:"cdp",kind:"cdp",
        role:attrs.role || (attrs.tag === "html" ? "document" : attrs.tag),
        name:(attrs["aria-label"] || attrs.title || text.trim() || attrs.id || "").slice(0,192),
        attributes:attrs,actions,cells,revision});
    }
    for (const old of nodes.keys()) if (!seen.has(old)) nodes.delete(old);
    return out;
  }
  if (op === "undo") { g.restore(arg); return true; }
  const entry = nodes.get(arg.cell.node);
  if (!entry?.el?.isConnected) throw Error("Unknown or detached graph node");
  const el = entry.el, name = arg.cell.name, value = arg.value;
  const current = read(el,name);
  if (current !== entry[name]) {
    entry[name] = current;
    entry.revision = ++g.revision;
  }
  if (op === "read") return {name,value:current,writable:true,revision:entry.revision};
  if (arg.expected !== undefined && arg.expected !== entry.revision) throw Error("State revision conflict");
  if (typeof value !== typeof current || (typeof value === "string" && value.length > 1024)) throw Error("Invalid state value");
  if (undo.size >= 4096) throw Error("Graph rollback limit reached");
  const token = id(el) + ":" + (++g.serial);
  const before = name === "hidden" ? el.getAttribute(name) : current;
  put(el,name,name === "hidden" ? (value ? "" : null) : value);
  undo.set(token,{el,name,before,after:value});
  entry[name] = value;
  entry.revision = ++g.revision;
  return {value,undoId:token};
}
