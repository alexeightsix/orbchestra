/* Copy: only the commands, if there is also what they print. */
if (navigator.clipboard) for (const box of document.querySelectorAll(".snippet")) {
  const pre = box.querySelector("pre"), button = document.createElement("button");
  let timer;
  const say = (text, done) => {
    button.textContent = text;
    button.classList.toggle("done", done);
    clearTimeout(timer);
    if (done) timer = setTimeout(say, 1800, "Copy", false);
  };
  button.type = "button";
  button.setAttribute("aria-live", "polite");
  button.onclick = async () => {
    const code = pre.cloneNode(true);
    for (const out of code.querySelectorAll(".out")) out.remove();
    try { await navigator.clipboard.writeText(code.textContent.trim()); say("Copied", true); }
    catch { getSelection().selectAllChildren(pre); say("Selected", true); }
  };
  say("Copy", false);
  box.append(button);
}
