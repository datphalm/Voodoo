(anchors, search) => {
  const nodes = [], ids = new Map(), selectors = Object.create(null), names = Object.create(null);
  const functions = Object.create(null);
  const add = el => {
    if (!el || nodes.length >= 2048) return "";
    if (ids.has(el)) return ids.get(el);
    const id = String(nodes.length + 1);
    ids.set(el, id);
    const attributes = {tag:el.localName};
    for (const k of ["aria-label","data-testid","title","type","placeholder"]) {
      const val = el.getAttribute(k);
      if (val) attributes[k] = val.slice(0,128);
    }
    const name = attributes["aria-label"] || attributes.title ||
      (el.childNodes.length === 1 && el.firstChild.nodeType === 3 ? el.firstChild.data.trim().slice(0,128) : "");
    nodes.push({id,kind:"cdp",role:el.getAttribute("role")?.slice(0,64) || el.localName,name,attributes});
    return id;
  };
  for (const selector of anchors.selectors || []) {
    try {
      const matches = document.querySelectorAll(selector);
      if (matches.length !== 1) continue;
      let el = matches[0];
      selectors[selector] = add(el);
      for (let k = 0; el && k < 3; k++) add(el = el.parentElement);
    } catch {}
  }
  if (search && anchors.selectors?.length && document.body) {
    const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_ELEMENT);
    for (let el = walk.currentNode; el && nodes.length < 2048; el = walk.nextNode()) {
      if (!el.matches("script,style,noscript,textarea,template")) add(el);
    }
  }
  for (const [el,id] of ids) {
    nodes[Number(id)-1].parent = ids.get(el.parentElement) || "";
    if (!search) continue;
    if (el.id && el.id.length <= 128) names[id] = "#" + CSS.escape(el.id);
    else {
      const path = [];
      for (let cur = el; cur && path.length < 12; cur = cur.parentElement) {
        if (cur.id && cur.id.length <= 128) { path.unshift("#" + CSS.escape(cur.id)); break; }
        let n = 1;
        for (let x = cur.previousElementSibling; x && n < 2049; x = x.previousElementSibling) n++;
        path.unshift(CSS.escape(cur.localName) + ":nth-child(" + n + ")");
      }
      names[id] = path.join(" > ");
    }
  }
  let remaining = 131072;
  const seen = new Set();
  for (const path of [...(anchors.globals || []), ...(anchors.bridges || [])]) {
    const parts = path.split("."), leaf = parts.pop(), prefix = parts.length ? parts.join(".") + "." : "";
    if (search && seen.has(prefix)) continue;
    seen.add(prefix);
    try {
      let parent = window;
      for (const key of parts) parent = Object.getOwnPropertyDescriptor(parent,key)?.value;
      if (parent == null) continue;
      for (const key of search ? Object.getOwnPropertyNames(parent).slice(0,4096) : [leaf]) {
        if (remaining <= 0) break;
        if (!/^[a-zA-Z_$][\w$]{0,127}$/.test(key)) continue;
        const value = Object.getOwnPropertyDescriptor(parent,key)?.value;
        if (typeof value !== "function") continue;
        const src = Function.prototype.toString.call(value);
        if (src.length > Math.min(remaining,16384) || src.includes("[native code]")) continue;
        functions[prefix + key] = src;
        remaining -= src.length;
      }
    } catch {}
  }
  return {nodes, selectors, names, functions};
}
