key => {
  if (window !== top) { delete window[key]; return; }
  if (typeof window[key] !== "function") return;
  const slot = Symbol.for(key);
  if (window[slot]) return window[slot](true);
  const controller = new AbortController();
  const options = {capture:true, passive:true, signal:controller.signal};
  const identify = el => {
    if (!(el instanceof Element) || el.closest('input[type=password],[autocomplete*=password]')) return "";
    for (const attr of ["data-testid", "id"]) {
      const value = el.getAttribute(attr);
      if (value && /^[\w.:-]{1,100}$/.test(value)) return "[" + attr + '="' + value + '"]';
    }
    return el.localName;
  };
  const emit = (topic, target) => {
    const selector = identify(target);
    if (selector && typeof window[key] === "function") window[key](JSON.stringify({topic, selector}));
  };
  for (const type of ["click", "change", "submit"]) {
    document.addEventListener(type, event => emit("input." + type, event.target), options);
  }
  let frame, timer, target;
  const observer = new MutationObserver(records => {
    if (frame) return;
    const node = records[0].target;
    target = node instanceof Element ? node : node.parentElement;
    frame = requestAnimationFrame(() => {
      frame = 0;
      emit("dom.changed", target);
      target = null;
    });
  });
  observer.observe(document, {subtree:true, childList:true, characterData:true, attributes:true,
    attributeFilter:["hidden","disabled","aria-checked","aria-expanded","aria-selected"]});
  function lease(renew) {
    clearTimeout(timer);
    if (renew) {
      timer = setTimeout(lease, 30000);
      return;
    }
    controller.abort();
    observer.disconnect();
    cancelAnimationFrame(frame);
    delete window[slot];
    delete window[key];
  }
  Object.defineProperty(window, slot, {value:lease, configurable:true});
  lease(true);
}
