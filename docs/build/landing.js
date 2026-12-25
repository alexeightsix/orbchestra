/* The picture at the top: orbs finish and the one that is left may use more, as in TestWeights and TestLimits. */
{
  const scene = document.getElementById("hero-scene"), still = matchMedia("(prefers-reduced-motion: reduce)");
  const lanes = [...scene.querySelectorAll(".lane")];
  // What each orb may use, in a pool of 10 cores. Priorities 4, 2 and 1 share as 6, 3 and 1.
  const steps = [
    [["high · 6", 6], ["normal · 3", 3], ["low · 1", 1]],
    [["high · 10", 10], ["done", 0], ["done", 0]],
  ];
  let step = 0, timer;
  function show() {
    lanes.forEach((lane, i) => {
      const [text, cores] = steps[step][i];
      lane.style.setProperty("--may", cores);
      lane.classList.toggle("done", cores === 0);
      lane.querySelector("em").textContent = text;
    });
  }
  function tick() {
    if (document.hidden) return;
    step = (step + 1) % steps.length;
    show();
  }
  function wake() {
    clearInterval(timer);
    if (still.matches) { step = 0; show(); return; }
    timer = setInterval(tick, 3200);
  }
  still.addEventListener("change", wake);
  wake();
}
