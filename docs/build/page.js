"use strict";
const make = (tag, props, ...inside) => {
  const e = Object.assign(document.createElement(tag), props);
  e.append(...inside);
  return e;
};

/* The stack: which chapter is being read, and how much of the window each one fills. */
{
  const rows = [...document.querySelectorAll(".pool a")];
  const chapters = rows.map(row => document.getElementById(row.hash.slice(1)));
  const still = matchMedia("(prefers-reduced-motion: reduce)");
  let waiting = false;
  function share() {
    waiting = false;
    const height = innerHeight, boxes = chapters.map(c => c.getBoundingClientRect());
    const end = scrollY + height >= document.documentElement.scrollHeight - 2;
    const reading = end ? rows.length - 1 : Math.max(boxes.findLastIndex(b => b.top <= height * .3), 0);
    rows.forEach((row, i) => {
      const seen = Math.max(Math.min(boxes[i].bottom, height) - Math.max(boxes[i].top, 0), 0) / height;
      row.style.flexGrow = still.matches ? "" : 1 + 3 * seen;
      if (i === reading) row.setAttribute("aria-current", "true"); else row.removeAttribute("aria-current");
    });
  }
  const soon = () => { if (!waiting) waiting = requestAnimationFrame(share); };
  addEventListener("scroll", soon, { passive: true });
  addEventListener("resize", soon);
  still.addEventListener("change", soon);
  rows.forEach((row, i) => row.addEventListener("keydown", e => {
    const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: rows.length - 1 }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    rows[(to + rows.length) % rows.length].focus({ preventScroll: true });
  }));
  share();
}

/* The pool, to try: limits() of runtime/pool.go, for a driver that takes whole cores. */
function limits(orbs, cores, mib) {
  const spare = 512, busy = orbs.filter(o => o.cores > .5).length;
  const sum = orbs.reduce((s, o) => ({ cores: s.cores + o.cores, mib: s.mib + o.mib }), { cores: 0, mib: 0 });
  const free = Math.max(mib - spare - sum.mib, spare);
  return orbs.map(o => {
    const share = cores / (busy + (o.cores <= .5 ? 1 : 0));
    const c = Math.min(Math.max(share, cores - (sum.cores - o.cores)), cores);
    return {
      cores: Math.max(1, Math.floor(c + .25)),
      mib: orbs.length > 1 ? Math.floor((o.mib + free) / 256) * 256 : 0,
    };
  });
}
{
  const demo = document.getElementById("try"), rows = demo.querySelector(".rows"), app = demo.querySelector("input");
  const add = demo.querySelector(".add"), names = ["api", "web", "docs", "tests", "fix"], total = 10, memory = 16384;
  let orbs = [{ name: "api", busy: true }, { name: "web", busy: false }], timer;
  const gb = mib => (mib / 1024).toFixed(1);
  const cores = () => app.checked ? 6 : total;
  function look() {
    for (const o of orbs) {
      o.cores = o.busy ? Math.min(o.may?.cores ?? total, cores()) : 0;
      o.mib = o.busy ? 3072 : 400;
    }
    limits(orbs, cores(), memory).forEach((l, i) => orbs[i].may = l);
  }
  function draw() {
    const had = document.activeElement?.dataset?.key;
    for (const row of [...rows.children]) if (!orbs.some(o => o.row === row)) row.remove();
    for (const o of orbs) {
      if (!o.row) {
        o.uses = make("i", { className: "uses" }); o.max = make("i", { className: "may" }); o.text = make("span");
        o.toggle = make("button", { type: "button", onclick() { o.busy = !o.busy; run(); } });
        const gone = make("button", { type: "button", textContent: "Destroy", onclick() { orbs = orbs.filter(x => x !== o); add.focus(); run(); } });
        gone.setAttribute("aria-label", "Destroy " + o.name);
        o.row = make("div", { className: "orb" }, make("b", { textContent: o.name }), make("div", { className: "meter" }, o.max, o.uses), make("div", {}, o.toggle, gone), o.text);
        rows.append(o.row);
      }
      o.uses.style.width = o.cores / total * 100 + "%";
      o.max.style.width = o.may.cores / total * 100 + "%";
      o.toggle.textContent = o.busy ? "Rest" : "Work";
      o.toggle.setAttribute("aria-label", (o.busy ? "Let " + o.name + " rest" : "Give " + o.name + " work"));
      o.text.textContent = `uses ${o.cores} of ${o.may.cores} cores it may use, ${gb(o.mib)} of ${gb(o.may.mib || memory)} GB`;
    }
    add.disabled = orbs.length >= names.length;
  }
  function run() {
    clearInterval(timer);
    let left = 4;
    look(); draw();
    timer = setInterval(() => { look(); draw(); if (!--left) clearInterval(timer); }, 700);
  }
  add.onclick = () => { orbs.push({ name: names.find(n => !orbs.some(o => o.name === n)), busy: true }); run(); };
  app.onchange = run;
  demo.hidden = false;
  run();
}
