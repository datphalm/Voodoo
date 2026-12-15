"use strict";

function matchesMod(item, query, target, capability) {
  return (!target || item.targets.includes(target)) &&
    (!capability || item.caps.includes(capability)) &&
    query.trim().toLowerCase().split(/\s+/).every(word => item.text.includes(word));
}

function startGallery() {
  const byId = id => document.getElementById(id);
  const search = byId("search"), target = byId("target"), cap = byId("capability");
  const cards = [...byId("catalog").children].map(el => ({
    el, text: [el.id, el.querySelector("h2").textContent, el.querySelector("p").textContent,
      el.querySelector(".mono").textContent, el.dataset.targets, el.dataset.caps].join(" ").toLowerCase(),
    targets: el.dataset.targets.split(" "), caps: el.dataset.caps.split(" ")
  }));
  for (const {el} of cards) {
    const dialog = el.querySelector("dialog");
    const open = el.querySelector("[aria-haspopup=dialog]");
    open.addEventListener("click", () => {
      dialog.showModal();
      dialog.scrollTop = 0;
    });
    dialog.querySelector("button").addEventListener("click", () => dialog.close());
  }
  function options(select, key) {
    const values = new Set(cards.flatMap(card => card[key]));
    const names = new Map([["*", "Wildcard"], ["code", "VS Code"]]);
    for (const value of [...values].sort()) {
      const label = key === "caps" ? value : names.get(value) || value[0].toUpperCase() + value.slice(1);
      select.add(new Option(label, value));
    }
  }
  options(target, "targets");
  options(cap, "caps");
  function filter() {
    let count = 0;
    for (const item of cards) {
      item.el.hidden = !matchesMod(item, search.value, target.value, cap.value);
      if (!item.el.hidden) count++;
    }
    byId("count").textContent = count + " of " + cards.length + " mods";
    byId("empty").hidden = count !== 0;
    byId("clear").disabled = !(search.value || target.value || cap.value);
  }
  function clear() {
    search.value = target.value = cap.value = "";
    filter();
  }
  search.oninput = target.onchange = cap.onchange = filter;
  byId("clear").onclick = () => { clear(); search.focus(); };
  document.querySelector(".filters").hidden = false;
  function reveal() {
    const selected = cards.find(item => "#" + item.el.id === location.hash);
    if (!selected) return;
    if (selected.el.hidden) clear();
    selected.el.scrollIntoView({block:"center"});
  }
  addEventListener("hashchange", reveal);
  filter();
  reveal();
}

if (typeof module !== "undefined") module.exports = {matchesMod};
else startGallery();
