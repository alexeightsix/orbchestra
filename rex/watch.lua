-- Keeps a tab in Rex for every orb: rex do watch.lua --all, always on.
-- A closed tab comes back with its shell still going; destroying or stopping the orb is
-- what ends it. Renaming a tab renames its orb, and the other way round.
-- This is the only thing that opens the tabs, and it does one thing at a time, so there
-- is never a second one. Run it once.
-- A new tab that someone opens in the session, with + or a key, becomes a new orb. When a
-- session with other tabs in it gets the name, those move to a session with the old name.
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

local function relabel(id, tab, name)
  rex.call("session.set_block_label", { session_id = id, block_id = tab.block, label = name })
  rex.call("session.set_window_label", { session_id = id, window_id = tab.window, label = name })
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

local function keep_tabs(found)
  local id, tabs, err, fresh, others = look()
  if err then return log("session " .. session, err) end
  if others then
    -- A session ends with its last tab, so it gets those of the orbs first.
    local stays = false
    for name in pairs(tabs) do stays = stays or name:match("^orb%-") ~= nil end
    for _, o in ipairs(found) do
      if usable[o.state] and not tabs[o.name] then
        open(id, o.name)
        seen[o.name], stays = os.time(), true
      end
    end
    if not stays then
      local r, why = rex.exec({ orbs, "api", "POST", "/v1/orbs", "{}" }, { timeout = 25 })
      if not (r and r.ok) then
        labels[id] = others.from
        return log("first orb", why or r.stderr)
      end
      local name = rex.json.decode(r.stdout).name
      open(id, name)
      seen[name] = os.time()
    end
    move_out(id, others)
    return -- what was found is from before
  end
  if fresh and #fresh > 0 then
    for _, tab in ipairs(fresh) do make(id, tab) end
    return -- what was found is from before them
  end

  local now, before = {}, names
  local function handle(o)
    local tab = tabs[before[o.id] or o.name] or tabs[o.name]
    if tab then
      tabs[tab.orb] = nil -- a new orb may have this one's old name
      if tab.orb ~= o.name then
        relabel(id, tab, o.name)
      elseif tab.label ~= o.name then
        o.name = rename(o.name, tab.label)
        relabel(id, tab, o.name)
      end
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
