-- Keeps a tab in Rex for every orb: rex do watch.lua --all, always on.
-- A closed tab comes back with its shell still going; destroying or stopping the orb is
-- what ends it. Renaming a tab renames its orb, and the other way round.
-- This is the only thing that opens the tabs, and it does one thing at a time, so there
-- is never a second one. Run it once.
-- A new tab that someone opens in the session, with + or a key, becomes a new orb.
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

-- The session's ID, and its tabs by the orb they are for. The label of the pane says
-- which one that is; the tab's own label is what someone may have changed.
-- Last, the tabs that are to become an orb.
local function look()
  local all = rex.call("session.list")
  if not all then rex.stop(1) end -- the server went away
  for _, s in ipairs(all.sessions or {}) do
    if s.label == session then
      -- Calls about a session only work once attached to it.
      local a, err = rex.session.attach{ session_id = s.session_id }
      if not a then return nil, nil, err end
      local tabs, fresh = {}, {}
      for _, w in ipairs(a.view.windows or {}) do
        for _, layer in ipairs(w.layers or {}) do
          for _, b in ipairs(layer.blocks or {}) do
            tabs[b.label] = { window = w.window_id, label = w.label, block = b.block_id, orb = b.label }
            if #w.layers == 1 and #layer.blocks == 1 and is_new(b) then
              fresh[#fresh + 1] = { window = w.window_id, block = b.block_id }
            end
          end
        end
      end
      return s.session_id, tabs, nil, fresh
    end
  end
  return nil, {}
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

local function rename(name, new)
  local body = rex.json.encode{ name = new }
  local r, err = rex.exec({ orbs, "api", "PATCH", "/v1/orbs/" .. name, body }, { timeout = 25 })
  if r and r.ok then return rex.json.decode(r.stdout).name end
  log("rename " .. name, err or r.stderr)
  return name -- not a name an orb can have, or taken
end

local function keep_tabs(found)
  local id, tabs, err, fresh = look()
  if err then return log("session " .. session, err) end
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
