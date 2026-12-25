/*
  The orb. Each thing to read has a place for it, and between two places is a curve that no
  text or box touches. It has one coordinate, `at`: 3.5 is halfway from place 3 to place 4.
  A spring pulls that to the place being read, so what it overshoots is a small hop, and
  scrolling back takes it back. Its size differs at each place, like an orb's share.
*/
{
  const main = document.querySelector("main"), still = matchMedia("(prefers-reduced-motion: reduce)");
  const ball = make("div", { className: "ball", hidden: true });
  ball.setAttribute("aria-hidden", "true");
  main.append(ball);
  let places = [], curves = [], top = 0, at = 0, speed = 0, squash = 0, squashing = 0, last = 0, frame = 0, small = false;

  const point = (c, t) => {
    const u = 1 - t, a = u * u * u, b = 3 * u * u * t, d = 3 * u * t * t, e = t * t * t;
    return [a * c[0] + b * c[2] + d * c[4] + e * c[6], a * c[1] + b * c[3] + d * c[5] + e * c[7]];
  };

  function measure() {
    const from = main.getBoundingClientRect(), blocks = new Map(), step = 200;
    top = from.top + scrollY;
    const box = (b, by = 0, left = by) => ({ l: b.left - from.left - left, r: b.right - from.left + by, t: b.top - from.top - by, b: b.bottom - from.top + by });
    const block = b => {
      for (let i = Math.floor(b.t / step); i <= Math.floor(b.b / step); i++) {
        if (!blocks.has(i)) blocks.set(i, []);
        blocks.get(i).push(b);
      }
    };
    const shown = what => [...main.querySelectorAll(what)].filter(e => !e.closest("[hidden], details:not([open]) > .more"));
    const lines = e => {
      const range = document.createRange(), all = [], texts = document.createTreeWalker(e, NodeFilter.SHOW_TEXT);
      while (texts.nextNode()) {
        range.selectNodeContents(texts.currentNode); // of an element it would give the padding too
        all.push(...range.getClientRects());
      }
      return all.filter(b => b.width);
    };
    for (const e of shown("h1, h2, h3, h4, summary, p, li, dt, dd")) {
      for (const b of lines(e)) block(box(b, 4, e.tagName === "LI" ? 22 : 4));
    }
    const boxes = ".row, .snippet, .wide, .warn, .demo";
    for (const e of shown(boxes)) block(box(e.getBoundingClientRect(), 1));

    const margin = parseFloat(getComputedStyle(main.querySelector(".body")).paddingLeft);
    small = margin < 40;
    const most = small ? 6.5 : 12;
    const free = (x, y, r) => {
      if (x < r || x > from.width - r || y < r) return false;
      for (let i = Math.floor((y - r) / step); i <= Math.floor((y + r) / step); i++) {
        for (const b of blocks.get(i) || []) {
          const dx = x - Math.max(b.l, Math.min(x, b.r)), dy = y - Math.max(b.t, Math.min(y, b.b));
          if (dx * dx + dy * dy < r * r - .5) return false;
        }
      }
      return true;
    };

    // Where it can stop: at headings and boxes, and at other text where those are far apart.
    const stops = [], taken = [];
    for (const [what, gap] of [["h2, h3, " + boxes, 60], ["summary, dt, p, li", 130]]) {
      for (const e of shown(what)) {
        const b = box(e.getBoundingClientRect());
        if (b.b === b.t || taken.some(y => Math.abs(y - b.t) < gap)) continue;
        taken.push(b.t);
        const r = most * (.76 + .24 * Math.min((b.b - b.t) / 240, 1));
        const line = e.matches(boxes) ? null : box(lines(e)[0] || e.getBoundingClientRect()), y = line ? (line.t + line.b) / 2 : b.t + r;
        const spots = [[most + .5, y, 0], [margin - 4.5 - most, y, .3]]; // the margin is always free
        if (!small) {
          if (/^H/.test(e.tagName)) {
            const end = box(lines(e).at(-1));
            spots.push([end.r + r + 8, (end.t + end.b) / 2, 3]);
          } else spots.push([b.l - r - 6, y, 2]);
          if (!line) for (const f of [.96, .7, .4]) spots.push([b.l + (b.r - b.l) * f, b.t - r - 1, 4]);
        }
        stops.push({ y: b.t, r, spots: spots.filter((p, i) => i < 1 || free(p[0], p[1], r)) });
        // Down the side of a long one.
        if (!line) for (let y = b.t + 300; y < b.b - 100; y += 300) {
          taken.push(y);
          stops.push({ y, r, spots: [spots[0], ...(small ? [] : [[b.l - r - 6, 0, 2]])].map(p => [p[0], y, p[2]]) });
        }
      }
    }
    stops.sort((a, b) => a.y - b.y);

    const curve = (a, b, r) => {
      const dx = b.x - a.x, drop = Math.abs(b.y - a.y);
      for (const hop of small ? [30] : [54, 30, 14]) {
        const y = Math.min(a.y, b.y) - hop, low = y + drop * .4;
        for (const [p, q] of [[.3, .85], [1, 1], [0, .1], [0, 1]]) {
          const c = [a.x, a.y, a.x + dx * p, a.y <= b.y ? y : low, a.x + dx * q, a.y <= b.y ? low : y, b.x, b.y];
          const n = Math.ceil((Math.abs(dx) + drop + 2 * hop) / 5);
          let i = 1;
          while (i < n && free(...point(c, i / n), r)) i++;
          if (i >= n) return c;
        }
      }
    };
    // The best chain of places that has a free curve from each to the next.
    let row = [];
    stops.forEach((s, i) => {
      row = s.spots.map(([x, y, worth]) => {
        const me = { x, y, r: s.r, read: s.y, score: i ? -1 : worth };
        for (const p of row) {
          const score = p.score + worth + Math.min(Math.abs(p.x - x) / 150, 2);
          if (score <= me.score) continue;
          const c = curve(p, me, most);
          if (c) Object.assign(me, { score, from: p, curve: c });
        }
        return me;
      }).filter(p => !i || p.from);
    });
    const y = places.length ? where()[1] : null;
    places = [];
    curves = [];
    for (let p = row.length && row.reduce((a, b) => b.score > a.score ? b : a); p; p = p.from) {
      places.unshift(p);
      if (p.curve) curves.unshift(p.curve);
    }
    // It goes on from where it is.
    at = y === null ? aim() : places.reduce((best, p, i) => Math.abs(p.y - y) < Math.abs(places[best].y - y) ? i : best, 0);
    speed = 0;
  }

  // The place being read. The line it is read at moves down the window with the page.
  function aim() {
    if (still.matches) return 0;
    const all = document.documentElement.scrollHeight - innerHeight;
    const line = scrollY - top + innerHeight * ((small ? .3 : .2) + .5 * (all > 0 ? scrollY / all : 0));
    return Math.max(places.findLastIndex(p => p.read <= line), 0);
  }
  const seen = y => y > scrollY - top - 40 && y < scrollY - top + innerHeight + 40;
  function where() {
    const i = Math.min(Math.floor(at), places.length - 2), t = at - i;
    const [x, y] = point(curves[i], t);
    return [x, y, places[i].r + (places[i + 1].r - places[i].r) * t];
  }
  function draw() {
    const [x, y, r] = where(), q = Math.max(-.12, Math.min(squash, .25)), size = r / 12;
    ball.style.transform = `translate(${x}px, ${y + r * q}px) scale(${size * (1 + q * .3)}, ${size * (1 - q)})`;
  }
  function move(now) {
    const to = aim();
    let left = Math.max(0, Math.min((now - last) / 1000, .05));
    last = now;
    // Out of sight it doesn't go all the way: it comes in from the nearest place outside.
    if (Math.abs(to - at) > 3 && !seen(where()[1])) {
      const back = Math.sign(at - to);
      let i = to;
      while (places[i + back] && seen(places[i].y)) i += back;
      if (Math.abs(i - to) < Math.abs(at - to)) at = i;
    }
    for (const dt = 1 / 240; left > 0; left -= dt) {
      const was = at;
      speed += ((to - at) * 70 - speed * 8.5) * dt;
      speed = Math.max(-14, Math.min(speed, 14));
      at += speed * dt;
      if (at < 0 || at > places.length - 1) { at = Math.max(0, Math.min(at, places.length - 1)); speed *= -.4; }
      // It lands wherever it passes a place.
      if (Math.floor(was) !== Math.floor(at)) squashing += Math.min(Math.abs(speed), 8) * .9;
      squashing += (-squash * 500 - squashing * 22) * dt;
      squash += squashing * dt;
    }
    const rest = Math.abs(to - at) < .002 && Math.abs(speed) < .02 && Math.abs(squash) < .004 && Math.abs(squashing) < .1;
    if (rest) { at = to; speed = squash = squashing = 0; }
    draw();
    frame = rest ? 0 : requestAnimationFrame(move);
  }
  function wake() {
    if (places.length < 2 || frame) return;
    if (still.matches) { at = 0; draw(); return; }
    if (aim() === at) return;
    last = performance.now();
    frame = requestAnimationFrame(move);
  }
  addEventListener("scroll", wake, { passive: true });
  still.addEventListener("change", wake);
  // Also when the fonts arrive, or the pool to try gets another row.
  const again = () => {
    measure();
    ball.hidden = places.length < 2;
    if (!ball.hidden) { draw(); wake(); }
  };
  new ResizeObserver(again).observe(main);
  addEventListener("layout", again);
}
