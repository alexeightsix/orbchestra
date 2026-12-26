-- Keeps a tab in Rex for every orb: rex do watch.lua --all, always on.
-- A closed tab comes back with its shell still going; destroying or stopping the orb is
-- what ends it. Renaming a tab renames its orb, and the other way round.
-- This is the only thing that opens the tabs, and it does one thing at a time, so there
-- is never a second one. Run it once.
-- A new tab that someone opens in the session, with + or a key, becomes a new orb. When a
-- session with other tabs in it gets the name, those move to a session with the old name.
-- The session always has a tab Resources too: what the orbs of this machine use. The same
-- numbers, from the same API, go to each orb's own tab, where Rex shows them on hover.
-- It also runs the hooks in orbs-hooks.lua, see hooks.lua.
local orbs = "@orbs@"
local session = "Orbs" -- also in orbs.lua and open
local every = 2 -- seconds

local here = debug.getinfo(1, "S").source:match("^@?(.-)[^/]*$")
if here:sub(1, 1) ~= "/" then here = os.getenv("PWD") .. "/" .. here end

-- The orbs' names at the last look, by ID, kept so that a rename is noticed even if this
-- wasn't running at the time.
local path = os.getenv("HOME") .. "/.local/state/orbs/rex-names.json"
local names = {}
local file = io.open(path)
if file then
  names = rex.json.decode(file:read("*a")) or {}
  file:close()
end

local usable = { running = true, creating = true, updating = true, login = true }
local seen = {} -- when each orb last had a tab

local function log(what, err) rex.log("warn", what .. ": " .. tostring(err)) end

local down
local function list()
  local r, err = rex.exec({ orbs, "api", "GET", "/v1/orbs" }, { timeout = 25 })
  if r and r.ok then
    down = nil
    return rex.json.decode(r.stdout)
  end
  err = err or r.stderr
  if err ~= down then log("orbs api GET /v1/orbs", err) end
  down = err
end

-- A plain shell, a few seconds old. The time is in the ID (UUIDv7), so a pane that is moved
-- here, or that was here before this started, is never taken for a new one.
local tried = {}
local function is_new(b)
  if b.label ~= "shell" or tried[b.block_id] then return false end
  local ms = tonumber((b.block_id:gsub("^block:", ""):gsub("-", ""):sub(1, 12)), 16)
  return ms ~= nil and math.abs(os.time() - ms / 1000) < 10
end

local current -- the session's ID at the last look: another one may get the same name
local labels = {} -- every session's name then
local function find(all)
  local id, renamed -- from what
  for _, s in ipairs(all) do
    if s.label == session and (not id or s.session_id == current) then id = s.session_id end
  end
  renamed = id and labels[id] ~= session and labels[id] or nil
  current, labels = id, {}
  for _, s in ipairs(all) do labels[s.session_id] = s.label end
  return id, renamed
end

-- The session's ID, and its tabs by the orb they are for. The label of the pane says
-- which one that is; the tab's own label is what someone may have changed.
-- Then the tabs that are to become an orb, and what is to move out.
local function look()
  local all = rex.call("session.list")
  if not all then rex.stop(1) end -- the server went away
  local id, renamed = find(all.sessions or {})
  if not id then return nil, {} end
  -- Calls about a session only work once attached to it.
  local a, err = rex.session.attach{ session_id = id }
  if not a then
    if renamed then labels[id] = renamed end -- for the next look
    return nil, nil, err
  end
  local tabs, fresh, others = {}, {}, {}
  for _, w in ipairs(a.view.windows or {}) do
    local blocks = {}
    for _, layer in ipairs(w.layers or {}) do
      for _, b in ipairs(layer.blocks or {}) do blocks[#blocks + 1] = b end
    end
    local has_orb = false
    for _, b in ipairs(blocks) do
      if b.flavor == "dev.orbs.orbs" then has_orb, tabs.resources = true, true end
      tabs[b.label] = { window = w.window_id, label = w.label, block = b.block_id, orb = b.label }
      if b.label:match("^orb%-") then has_orb = true end
    end
    if renamed and not has_orb then
      others[#others + 1] = { window = w.window_id, label = w.label, blocks = blocks }
      for _, b in ipairs(blocks) do tried[b.block_id] = true end
    elseif #blocks == 1 and is_new(blocks[1]) then
      fresh[#fresh + 1] = tabs[blocks[1].label]
    end
  end
  return id, tabs, nil, fresh, #others > 0 and { from = renamed, windows = others } or nil
end

local function open(id, name)
  local layout = { block = {
    flavor = "com.superlogical.terminal.shell",
    label = name,
    options = { command = { here .. "tab", name } },
  } }
  local ok, err
  if id then
    ok, err = rex.call("session.new_window", { session_id = id, window_label = name, focus = false, layout = layout })
  else
    ok, err = rex.call("session.create", { label = session, initial_windows = { { window_label = name, layout = layout } } })
    id = ok and ok.session_id
    if id then rex.session.attach{ session_id = id } end
  end
  if not ok then log("tab for " .. name, err) end
  return id
end

-- The tab with what all orbs here use, before the others. Says whether it is there.
local tried_resources = 0
local function show_resources(id, tabs)
  if tabs.resources then return true end
  if os.time() - tried_resources < 10 then return false end
  tried_resources = os.time()
  local w, err = rex.call("session.new_window", { session_id = id, window_label = "Resources", focus = false,
    layout = { block = { flavor = "dev.orbs.orbs", label = "Resources" } } })
  if not w then
    log("tab Resources", err)
    return false
  end
  local view = rex.call("session.view", { session_id = id })
  local windows = view and (view.view or view).windows or {}
  local mine = windows[#windows]
  for _, one in ipairs(windows) do
    if one.label == "Resources" then mine = one end
  end
  if #windows > 1 and windows[1].window_id ~= mine.window_id then
    rex.call("session.move_window", { session_id = id, window_id = mine.window_id, before_window_id = windows[1].window_id })
  end
  tabs.resources = true
  return true
end

-- The titles agents gave their tabs (block.lua, method title), by orb ID: a rename keeps them.
local ids = {} -- orb name -> ID, from the last list
local titles_path = os.getenv("HOME") .. "/.local/state/orbs/rex-titles.json"
local titles = {}
local function load_titles()
  local f = io.open(titles_path)
  titles = f and rex.json.decode(f:read("*a")) or {}
  if f then f:close() end
end
local function save_titles()
  local out = io.open(titles_path, "w")
  if out then out:write(rex.json.encode(titles)) out:close() end
end
-- What the tab says: the title if there is one. The block keeps the orb's name.
local function shown(name)
  local t = titles[ids[name]]
  return t and t.title ~= "" and t.title or name
end

local function relabel(id, tab, name)
  rex.call("session.set_block_label", { session_id = id, block_id = tab.block, label = name })
  rex.call("session.set_window_label", { session_id = id, window_id = tab.window, label = shown(name) })
end

-- The shell in the tab becomes the orb's, so the tab stays where it is and in front.
local function make(id, tab)
  tried[tab.block] = true
  local r, err = rex.exec({ orbs, "api", "POST", "/v1/orbs", "{}" }, { timeout = 25 })
  if not (r and r.ok) then return log("orb for a new tab", err or r.stderr) end
  local name = rex.json.decode(r.stdout).name
  relabel(id, tab, name)
  seen[name] = os.time()
  local ok, why = rex.call("block.method", {
    session_id = id,
    block_id = tab.block,
    method = "write",
    args = { data = "\21 clear; exec '" .. here .. "tab' " .. name .. "\r" },
  })
  if not ok then log("tab for " .. name, why) end
end

-- What a tab is called, as far as one can tell.
local function describe(id, w)
  local b = w.blocks[1]
  if not b then return "a tab" end
  local function get(method)
    return rex.call("block.method", { session_id = id, block_id = b.block_id, method = method, args = {} }) or {}
  end
  local p, title = get("process"), get("title").title
  local label = w.label and not w.label:match("^Window %x+$") and w.label
  local name = label or title and title ~= "" and title or p.foreground and p.foreground.name or b.label
  return name, p.child and p.child.pid
end

-- Shows a notification from a pane's own terminal (OSC 777), so a click on it goes there.
local function tell(pid, title, text)
  local function clean(s) return (s:gsub("%c", " ")) end
  local r, err = rex.exec({ "sh", "-c", [[tty=$(ps -o tty= -p "$1" | tr -d ' ')
case $tty in '' | \?*) echo "no terminal" >&2; exit 1 ;; esac
printf '\033]777;notify;%s;%s\033\\' "$2" "$3" >"/dev/$tty"]], "--", tostring(pid), (clean(title):gsub(";", ",")), clean(text) }, { timeout = 5 })
  if not (r and r.ok) then log("notification", err or r.stderr) end
end

-- Moves the tabs that aren't orbs to a session of their own, with what runs in them.
local function move_out(id, others)
  local name, n = others.from, 1
  local taken = {}
  for _, label in pairs(labels) do taken[label] = true end
  while taken[name] do
    n = n + 1
    name = others.from .. " " .. n
  end
  local s, err = rex.call("session.create", { label = name })
  if not s then
    labels[id] = others.from -- again at the next look
    return log("session " .. name, err)
  end
  labels[s.session_id] = name
  rex.session.attach{ session_id = s.session_id }
  local moved, pid = {}, nil
  for _, w in ipairs(others.windows) do
    local what, its = describe(id, w)
    local ok, why = rex.call("session.transfer_window", { session_id = id, window_id = w.window, to_session_id = s.session_id })
    if ok then
      moved[#moved + 1], pid = what, pid or its
    else
      log("moving " .. what, why)
    end
  end
  if #moved == 0 then return end
  local count = #moved == 1 and "1 tab" or #moved .. " tabs"
  if pid then
    tell(pid, count .. " moved to " .. name, "The session " .. session .. " is only for orbs. Still running, in "
      .. name .. ": " .. table.concat(moved, ", "))
  end
end

local function rename(name, new)
  local body = rex.json.encode{ name = new }
  local r, err = rex.exec({ orbs, "api", "PATCH", "/v1/orbs/" .. name, body }, { timeout = 25 })
  if r and r.ok then return rex.json.decode(r.stdout).name end
  log("rename " .. name, err or r.stderr)
  return name -- not a name an orb can have, or taken
end

local latest -- the orbs' tabs at the last look

-- Tells each orb's tab what the orb uses: a line of its own beside what the agent says
-- (OSC 7501), so it changes nothing about that. Only what is new, as an agent draws there too.
local told = {}
local function report()
  if not latest or not latest.id or not next(latest.tabs) then return end
  local r = rex.exec({ orbs, "api", "GET", "/v1/pool" }, { timeout = 25 })
  local pool = r and r.ok and rex.json.decode(r.stdout)
  if type(pool) ~= "table" then return end
  local now, args = {}, {}
  for name, tab in pairs(latest.tabs) do
    local m = (pool.machines or {})[name]
    if m then
      local text = ("CPU %.1f of %g cores · Memory %.1f of %.1f GB · Load %.1f"):format(
        m.cores, m.max_cores, m.memory / 1024, m.max_memory / 1024, m.load or 0)
      local t = titles[ids[name]] or {}
      local task = (t.title or "") .. "\n" .. (t.details or "")
      local old = told[tab.block]
      if old and old.text == text and old.task == task and os.time() - old.at < 60 then
        now[tab.block] = old
      else
        local p = rex.call("block.method", { session_id = latest.id, block_id = tab.block, method = "process", args = {} })
        if p and p.child then
          args[#args + 1], args[#args + 2] = tostring(p.child.pid), text
          args[#args + 1], args[#args + 2] = t.title or "", t.details or ""
          now[tab.block] = { text = text, task = task, at = os.time() }
        end
      end
    end
  end
  told = now
  if #args == 0 then return end
  local done, err = rex.exec({ "sh", "-c", [[b() { printf %s "$1" | base64 | tr -d '\n'; }
while [ $# -gt 3 ]; do
  tty=$(ps -o tty= -p "$1" | tr -d ' ')
  case $tty in '' | \?*) ;; *) printf '\033]7501;state=idle:id=orb:title=%s:msg=%s\033\\' "$(b Resources)" "$(b "$2")" >"/dev/$tty"
    if [ -n "$3" ]; then printf '\033]7501;state=idle:id=task:title=%s:msg=%s\033\\' "$(b "$3")" "$(b "${4:-$3}")" >"/dev/$tty"; fi ;; esac
  shift 4
done]], "--", unpack(args) }, { timeout = 10 })
  if not (done and done.ok) then log("resources in the tabs", err or done.stderr) end
end

local function keep_tabs(found)
  local id, tabs, err, fresh, others = look()
  if err then return log("session " .. session, err) end
  if others then
    -- A session ends with its last tab, so it gets its own first.
    local stays = show_resources(id, tabs)
    for name in pairs(tabs) do stays = stays or name:match("^orb%-") ~= nil end
    for _, o in ipairs(found) do
      if usable[o.state] and not tabs[o.name] then
        open(id, o.name)
        seen[o.name], stays = os.time(), true
      end
    end
    if not stays then
      labels[id] = others.from -- again at the next look
      return
    end
    move_out(id, others)
    return -- what was found is from before
  end
  if fresh and #fresh > 0 then
    for _, tab in ipairs(fresh) do make(id, tab) end
    return -- what was found is from before them
  end

  if id then show_resources(id, tabs) end
  latest = { id = id, tabs = {} }
  for name, tab in pairs(tabs) do
    if name:match("^orb%-") then latest.tabs[name] = tab end
  end

  load_titles()
  local live = {}
  ids = {}
  for _, o in ipairs(found) do live[o.id], ids[o.name] = true, o.id end
  for id in pairs(titles) do
    if not live[id] then titles[id] = nil end
  end
  local now, before = {}, names
  local function handle(o)
    local tab = tabs[before[o.id] or o.name] or tabs[o.name]
    if tab then
      tabs[tab.orb] = nil -- a new orb may have this one's old name
      if tab.orb ~= o.name then
        relabel(id, tab, o.name)
      elseif tab.label ~= shown(o.name) then
        if tab.label == o.name or (titles[o.id] or {}).title == "" then
          relabel(id, tab, o.name) -- a new or cleared title
        else
          titles[o.id] = nil -- someone renamed the tab: that is the orb's name
          o.name = rename(o.name, tab.label)
          relabel(id, tab, o.name)
        end
      end
      if titles[o.id] and titles[o.id].title == "" then titles[o.id] = nil end
      seen[o.name] = os.time()
    elseif usable[o.state] and os.time() - (seen[o.name] or 0) > 3 then
      -- Not at once, or a shell that can't start would open tabs without end.
      id = open(id, o.name)
      seen[o.name] = os.time()
    end
    if o.id ~= "" then now[o.id] = o.name end
  end
  for _, o in ipairs(found) do if before[o.id] then handle(o) end end
  for _, o in ipairs(found) do if not before[o.id] then handle(o) end end

  save_titles()
  names = now
  local text = rex.json.encode(now)
  if text ~= rex.json.encode(before) then
    rex.exec{ "mkdir", "-p", (path:gsub("/[^/]*$", "")) }
    local out, why = io.open(path, "w")
    if not out then return log(path, why) end
    out:write(text)
    out:close()
  end
end

local hooks = dofile(here .. "hooks.lua")(orbs, log)

local function sync()
  local found = list()
  if not found then return end
  keep_tabs(found)
  hooks(found)
end

sync()
rex.every(every, sync)
rex.every(10, report)
