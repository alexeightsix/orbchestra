/*
  Tabs. A choice counts for every group with the same data-set, and is remembered. A closed
  variant is hidden "until found": find in page and links to an anchor in it open it.
*/
{
  const groups = [...document.querySelectorAll(".tabs")], chosen = {};
  const variants = group => [...group.children].filter(e => e.matches(".tab"));
  try { Object.assign(chosen, JSON.parse(localStorage.getItem("orbs-tabs"))); } catch {}
  chosen.os ??= /Linux|X11/.test(navigator.platform + navigator.userAgent) && !/Android/.test(navigator.userAgent) ? "linux" : "mac";

  function show(group) {
    const all = variants(group), open = all.find(t => t.dataset.key === chosen[group.dataset.set]) || all[0];
    for (const tab of all) {
      if (tab === open) tab.removeAttribute("hidden"); else tab.setAttribute("hidden", "until-found");
      tab.button.setAttribute("aria-selected", tab === open);
      tab.button.tabIndex = tab === open ? 0 : -1;
    }
  }
  // `still` keeps its place on the screen, whatever changes above it.
  function choose(tab, still) {
    const set = tab.parentElement.dataset.set, before = still?.getBoundingClientRect().top;
    if (chosen[set] === tab.dataset.key && !tab.hidden) return;
    chosen[set] = tab.dataset.key;
    try { localStorage.setItem("orbs-tabs", JSON.stringify(chosen)); } catch {}
    groups.filter(g => g.dataset.set === set).forEach(show);
    if (still) scrollBy({ top: still.getBoundingClientRect().top - before, behavior: "instant" });
    dispatchEvent(new Event("layout"));
  }
  function reveal(element) {
    for (let tab = element?.closest(".tab"); tab; tab = tab.parentElement.closest(".tab")) choose(tab);
  }
  function follow() {
    const to = document.getElementById(decodeURIComponent(location.hash.slice(1))), tab = to?.closest(".tab");
    if (!tab) return;
    reveal(tab);
    // A variant itself has its label in the row above it.
    (to === tab ? tab.parentElement : to).scrollIntoView();
  }

  for (const group of groups) {
    const row = make("div", { className: "row" }), all = variants(group);
    row.setAttribute("role", "tablist");
    row.setAttribute("aria-label", group.dataset.label);
    all.forEach((tab, i) => {
      const button = tab.button = make("button", { type: "button", id: "tab-" + tab.id, textContent: tab.querySelector("h4").textContent });
      button.setAttribute("role", "tab");
      button.setAttribute("aria-controls", tab.id);
      button.onclick = () => {
        choose(tab, row);
        history.replaceState(null, "", "#" + tab.id);
      };
      button.onkeydown = e => {
        const to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: all.length - 1 }[e.key];
        if (to === undefined) return;
        e.preventDefault();
        const next = all[(to + all.length) % all.length];
        next.button.click();
        next.button.focus({ preventScroll: true });
        next.button.scrollIntoView({ block: "nearest", inline: "nearest" });
      };
      tab.setAttribute("role", "tabpanel");
      tab.setAttribute("aria-labelledby", button.id);
      tab.addEventListener("beforematch", () => reveal(tab));
      row.append(button);
    });
    group.prepend(row);
    group.classList.add("live");
    show(group);
  }
  addEventListener("hashchange", follow);
  // Also a link to the anchor that is already in the address.
  addEventListener("click", e => { if (e.target.closest?.('a[href^="#"]')) setTimeout(follow); });
  follow();
}

/* Calls and types of the API: open in the page, closed by this, and opened by a link. */
{
  const target = () => document.getElementById(decodeURIComponent(location.hash.slice(1)))?.closest("details");
  for (const call of document.querySelectorAll(".call")) if (call !== target()) call.open = false;
  const follow = () => { const call = target(); if (call && !call.open) { call.open = true; call.scrollIntoView(); } };
  addEventListener("hashchange", follow);
  addEventListener("click", e => { if (e.target.closest?.('a[href^="#"]')) setTimeout(follow); });
  addEventListener("beforeprint", () => { for (const call of document.querySelectorAll(".call")) call.open = true; });
}
