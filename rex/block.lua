-- The orbs as a Rex block, which orbs.lua declares. People see what each orb uses. Agents
-- call its methods, which are the orbs API one to one:
--
--   b=$(rex block new dev.orbs.orbs -b "$REX_BLOCK" --focus=false)
--   rex block inspect "$b" --json
--   rex block call -b "$b" create '{"name":"xyz"}'
local orbs = "@orbs@"

local function exec(argv, timeout)
  local r, err = rex.exec(argv, { timeout = timeout })
  if not r then error(err, 0) end
  return r
end

-- What the API answers, or its error. Empty lists have to be marked, or they turn into {}.
local function api(method, path, body)
  -- env gives the API log a name for this plugin, in place of "orbs api".
  local r = exec({ "env", "ORBS_CLIENT=rex-orbs", orbs, "api", method, "/v1/" .. path, body and rex.json.encode(body) }, 60)
  if r.timed_out then error("No answer within 60 seconds. It may still be going on.", 0) end
  if not r.ok then error((r.stderr:gsub("^orbs: ", ""):gsub("%s+$", "")), 0) end
  return rex.json.decode(r.stdout)
end

local function escape(text)
  return (text:gsub("[^%w-]", function(c) return ("%%%02X"):format(c:byte()) end))
end

local function orb(name, rest) return "orbs/" .. escape(name) .. (rest or "") end

local function setting(s)
  if s.type == "list" then s.value, s.default = rex.json.array(s.value or {}), rex.json.array(s.default or {}) end
  return s
end

local methods = {}
local function method(name, args, description, run)
  methods[name] = { description = description, args = args, run = function(_, a) return run(a) end }
end

method("list", {}, "All orbs. An orb has id, name, state (running, stopped, creating, updating, login, failed, stopping, restarting or destroying), url (to open when the state is login), error, priority (low, normal or high) and gc_left (seconds until it is destroyed, 0 if it isn't marked).",
  function() return rex.json.array(api("GET", "orbs")) end)
method("get", { name = "string", log = "integer?" }, "One orb, with the progress log of what is being done to it now, from line `log`.",
  function(a)
    local o = api("GET", orb(a.name, "?log=" .. (a.log or 0)))
    o.log = rex.json.array(o.log or {})
    return o
  end)
method("create", { name = "string?", pattern = "string?", priority = "string?", ["for"] = "string?" },
  "Make an orb, a disposable NixOS machine. xyz makes orb-xyz. Without a name it gets one, from pattern if there is one, such as bug-{noun}: use the name in the answer. priority is low, normal or high, and for is how long that lasts, such as 30m. Answers at once with the state creating: call get until it is running.",
  function(a) return api("POST", "orbs", { name = a.name, pattern = a.pattern, priority = a.priority, ["for"] = a["for"] }) end)
-- What create takes, and clone and move too: one list, so that a new option is added once.
local new_orb = { name = "string?", pattern = "string?", priority = "string?", ["for"] = "string?" }
local session = { from = "string?", session = "string?", folder = "string?", agent = "string?", to = "string?" }

local function arguments(extra)
  local args = {}
  for _, list in ipairs{ new_orb, session, extra or {} } do
    for name, kind in pairs(list) do args[name] = kind end
  end
  return args
end

-- The body of clone and move: what the method got, without what the API doesn't know.
local function session_body(a)
  local body = {}
  for name in pairs(arguments{ count = true }) do body[name] = a[name] end
  return body
end

method("sessions", { name = "string?", folder = "string?", agent = "string?" },
  "The coding sessions (Claude Code, Codex) that move and clone can take, newest first for each agent: agent, id, folder. Of the orb `name`, or of the host computer without one.",
  function(a)
    local query = {}
    for _, k in ipairs{ "folder", "agent" } do
      if a[k] then query[#query + 1] = k .. "=" .. escape(a[k]) end
    end
    if a.name then query[#query + 1] = "orb=" .. escape(a.name) end
    return rex.json.array(api("GET", "sessions" .. (#query > 0 and "?" .. table.concat(query, "&") or "")))
  end)
method("clone", arguments{ count = "integer?" },
  "Make new orbs in which a coding session goes on, from the same point: its conversation, and its project folder with git history, branch and changes that are not committed (not what git ignores). The original keeps working. `from` is the orb to take it from, without one the host computer. Takes what create takes. Answers a list of orbs at once with the state creating: call get for each until it is running.",
  function(a) return rex.json.array(api("POST", "sessions/clone", session_body(a))) end)
method("move", arguments(),
  "Like clone, but one orb, and the agent where it was ends and its orb stops (it is not deleted), after everything has arrived. If something fails, the original goes on as before.",
  function(a) return rex.json.array(api("POST", "sessions/move", session_body(a))) end)
method("name", { pattern = "string?" }, "A free name, as an orb made without one gets. It isn't kept for you.",
  function(a) return api("GET", "name" .. (a.pattern and "?pattern=" .. escape(a.pattern) or "")) end)
method("start", { name = "string" }, "Start a stopped orb.", function(a) return api("POST", orb(a.name, "/start")) end)
method("stop", { name = "string" }, "Stop an orb. Its files stay.", function(a) return api("POST", orb(a.name, "/stop")) end)
method("rename", { name = "string", new = "string" }, "Rename an orb.",
  function(a) return api("PATCH", orb(a.name), { name = a.new }) end)
-- Titles live in a file that watch.lua reads: it puts them on the tabs.
local titles_path = os.getenv("HOME") .. "/.local/state/orbs/rex-titles.json"
method("set_title", { name = "string", title = "string", details = "string?" },
  "Name the tab of an orb for what its agent is doing now: a few words (at most 40 characters), such as `fix login redirect`. Call it when the work starts, and again whenever the scope changes. `details` is one or two sentences shown when the mouse is over the tab. An empty title puts the orb's name back. The orb keeps its name.",
  function(a)
    local title = (a.title:gsub("%c", " "):gsub("^%s+", ""):gsub("%s+$", ""))
    if #title > 40 then title = title:sub(1, 39) .. "…" end
    local all = {}
    local f = io.open(titles_path)
    if f then
      all = rex.json.decode(f:read("*a")) or {}
      f:close()
    end
    local id = api("GET", orb(a.name)).id -- stable, unlike the name
    if not id or id == "" then error("No ID for " .. a.name, 0) end
    all[id] = { title = title, details = (a.details or ""):gsub("%c", " "):sub(1, 300) }
    exec{ "mkdir", "-p", (titles_path:gsub("/[^/]*$", "")) }
    local out, err = io.open(titles_path, "w")
    if not out then error(tostring(err), 0) end
    out:write(rex.json.encode(all))
    out:close()
    return { name = a.name, title = title }
  end)
method("update", { name = "string" }, "Apply the newest NixOS config. Answers at once with the state updating: call get until it is running.",
  function(a) return api("POST", orb(a.name, "/update")) end)
method("restart", { name = "string" }, "Stop an orb and start it again. It keeps its name, priority and mark.",
  function(a) return api("POST", orb(a.name, "/restart")) end)
method("destroy", { name = "string", force = "boolean?" }, "Delete an orb and everything in it, for good. One that runs is refused unless force is true.",
  function(a) return api("DELETE", orb(a.name, a.force and "?force=true" or "")) end)
method("priority", { name = "string", priority = "string", ["for"] = "string?" },
  "Set how much of the pool an orb gets beside others: low, normal or high. for is how long low or high lasts, such as 30m; without it, until it is changed.",
  function(a) return api("POST", orb(a.name, "/priority"), { priority = a.priority, ["for"] = a["for"] }) end)
method("gc", { name = "string", ["in"] = "string?" }, "Mark an orb to be destroyed after a while, 1h if `in` is left out. Not while its shell is open. Marking it again replaces the time.",
  function(a) return api("POST", orb(a.name, "/gc"), { ["in"] = a["in"] }) end)
method("keep", { name = "string" }, "Take that mark away.", function(a) return api("DELETE", orb(a.name, "/gc")) end)
method("exec", { name = "string", command = "array", root = "boolean?", timeout = "integer?" },
  'Run a command in an orb, such as ["uname","-a"], without a shell. Answers stdout, stderr, code and timed_out. timeout is in seconds, 30 by default and at most 120. Give rex a longer --timeout too: its own is 10s.',
  function(a)
    -- The daemon runs it: it has the rights to the driver, and a Rex plugin may not.
    local r = api("POST", orb(a.name, "/run"), { command = a.command, root = a.root, timeout = a.timeout })
    return { stdout = r.stdout, stderr = r.stderr, code = r.code, timed_out = r.timed_out or false }
  end)
method("logs", { name = "string" }, "The log of how an orb was made or updated, also after it failed, as text in log.",
  function(a)
    local r = exec({ "env", "ORBS_CLIENT=rex-orbs", orbs, "api", "GET", "/v1/" .. orb(a.name, "/logs") }, 60)
    if not r.ok then error((r.stderr:gsub("^orbs: ", ""):gsub("%s+$", "")), 0) end
    return { log = r.stdout }
  end)
method("pool", {}, "The cores and MiB of memory that the orbs share, and what each one uses and may use.",
  function() return api("GET", "pool") end)
method("config_get", {}, "All settings: key, type, value, default, set (false is the default), description, and any choices, min and max.",
  function()
    local all = api("GET", "config")
    for _, s in ipairs(all) do setting(s) end
    return rex.json.array(all)
  end)
method("config_set", { key = "string", value = "any?" }, "Change a setting. Without a value, it goes back to the default.",
  function(a) return setting(api("PATCH", "config", { key = a.key, value = a.value == nil and rex.json.null or a.value })) end)

local function prompt(provider) return "prompt" .. (provider and "/" .. escape(provider) or "") end

method("prompt_get", { provider = "string?" }, "The base prompt that agents in the orbs get: text, and default (true if it was not changed). With a provider, such as claude, the part only that one gets. Without, also lists the providers.",
  function(a) return api("GET", prompt(a.provider)) end)
method("prompt_set", { text = "string", provider = "string?" }, "Change the base prompt, or a provider's part of it.",
  function(a) return api("PUT", prompt(a.provider), { text = a.text }) end)
method("prompt_reset", { provider = "string?" }, "Put the base prompt, or a provider's part of it, back to the default.",
  function(a) return api("DELETE", prompt(a.provider)) end)
method("schema", {}, "The whole orbs API as OpenAPI 3.1.", function() return api("GET", "schema") end)

-- The picture: what all orbs here use at the top, then a card for each. Colors are the
-- theme's own, by name.
local style = rex.tui.style
local bold, dim, line = style{ bold = true }, style{ dim = true }, style{ fg = "bright_black" }
local color = { cpu = style{ fg = "blue" }, memory = style{ fg = "magenta" }, load = style{ fg = "yellow" } }
local hot, good, off = style{ fg = "red", bold = true }, style{ fg = "green" }, style{ fg = "bright_black" }

local EVERY = 5 -- seconds: the daemon looks as often
local KEEP = 180 -- looks in a graph, at most: 15 minutes
local CARD = 9 -- rows, with the empty one below

local function clip(text, width)
  local out, n = {}, 0
  for c in text:gmatch("[%z\1-\127\194-\244][\128-\191]*") do
    n = n + 1
    if n > width then
      out[#out] = "…"
      break
    end
    out[n] = c
  end
  return table.concat(out), math.min(n, width)
end

-- A thin line, full for what is in use; up to the limit it could still grow.
local function gauge(value, limit, total, width, paint)
  if total <= 0 then return line(("─"):rep(width)) end
  local a = math.min(width, math.floor(value / total * width + 0.5))
  if value > 0 and a == 0 then a = 1 end
  local b = math.min(width, math.max(a, math.floor(limit / total * width + 0.5)))
  if value >= limit * 0.9 then paint = hot end
  return paint(("━"):rep(a)), line(("━"):rep(b - a) .. ("╌"):rep(width - b))
end

local steps = { "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█" }

-- A graph of the last looks, `rows` high, the newest one at the right.
local function graph(frame, x, y, width, rows, values, top, paint)
  for row = 1, rows do
    local out = {}
    for i = 1, width do
      local v = values[#values - width + i]
      local level = v and math.max(1, math.floor(math.min(v / top, 1) * rows * 8 + 0.5)) or 0
      local here = level - (rows - row) * 8
      out[i] = here <= 0 and " " or steps[math.min(8, here)]
    end
    frame:print(x, y + row - 1, paint(table.concat(out)))
  end
end

local function age(seconds)
  if not seconds or seconds <= 0 then return "" end
  if seconds < 3600 then return ("%dm"):format(math.max(1, math.floor(seconds / 60))) end
  if seconds < 172800 then return ("%dh"):format(math.floor(seconds / 3600)) end
  return ("%dd"):format(math.floor(seconds / 86400))
end

local function gb(mib) return mib / 1024 end

local function peak(values, least)
  for _, v in ipairs(values) do least = math.max(least, v) end
  return least
end

-- The top: three gauges, and what they add up to.
local function draw_total(frame, s)
  local pool, width = s.pool, frame.width - 4
  local cores, memory, load = 0, 0, 0
  for _, m in pairs(pool.machines or {}) do
    cores, memory, load = cores + m.cores, memory + m.memory, load + (m.load or 0)
  end
  local count = #s.orbs == 1 and "1 orb" or #s.orbs .. " orbs"
  local busy = (pool.busy or "") ~= "" and "  fewer cores while " .. pool.busy .. " is open" or ""
  frame:print(3, 2, color.cpu("◆ "), bold("Total"), dim("  " .. count .. " on " .. (s.host or "this machine") .. busy))
  local bar = width - 9 - 24
  if bar < 6 then bar = 0 end
  local function one(y, name, value, limit, text, paint)
    frame:print(3, y, dim(("%-9s"):format(name)))
    if bar > 0 then frame:print(12, y, gauge(value, limit, limit, bar, paint)) end
    local share = limit > 0 and value / limit * 100 or 0
    frame:print(12 + bar + (bar > 0 and 2 or 0), y, bold(text), dim(("  %d%%"):format(share + 0.5)))
  end
  one(4, "CPU", cores, pool.cores, ("%.1f / %g cores"):format(cores, pool.cores), color.cpu)
  one(5, "Memory", memory, pool.memory, ("%.1f / %.1f GB"):format(gb(memory), gb(pool.memory)), color.memory)
  one(6, "Load", load, pool.cores, ("%.1f"):format(load), color.load)
  local disk = pool.disk
  if disk and disk.limit > 0 then
    local paint = disk.warning ~= "" and hot or color.memory
    one(7, "Disk", disk.used, disk.limit, ("%.0f / %.0f GB"):format(gb(disk.used), gb(disk.limit)), paint)
    if disk.warning ~= "" then frame:print(3, 8, hot("● "), disk.warning) end
  end
end

local function draw_card(frame, x, y, width, o, m, past, pool)
  local inner = width - 4
  local name, n = clip((o.name:gsub("^orb%-", "")), width - 16)
  local running = m and o.state == "running"
  local up = running and age(o.uptime) or ""
  local fill = width - 7 - n - (#up > 0 and #up + 2 or 0)
  frame:print(x, y, line("╭─ "), (running and good or off)("● "), bold(name), " ", line(("─"):rep(math.max(0, fill))),
    #up > 0 and dim(" " .. up .. " ") or "", line("╮"))
  for i = 1, CARD - 3 do
    frame:print(x, y + i, line("│"))
    frame:print(x + width - 1, y + i, line("│"))
  end
  frame:print(x, y + CARD - 2, line("╰" .. ("─"):rep(width - 2) .. "╯"))
  x = x + 2
  if not running then
    local text = clip(o.error and o.error ~= "" and o.state .. ": " .. o.error or o.state, inner)
    frame:print(x, y + 3, (o.state == "failed" and hot or dim)(text))
    return
  end
  past = past or { cpu = {}, load = {} }
  local side = 17 -- the numbers, at the right
  local wide = inner - side
  if wide < 6 then
    frame:print(x, y + 2, color.cpu("CPU    "), ("%.1f / %g"):format(m.cores, m.max_cores))
    frame:print(x, y + 3, color.memory("Memory "), ("%.1f / %.1f"):format(gb(m.memory), gb(m.max_memory)))
    frame:print(x, y + 4, color.load("Load   "), ("%.1f"):format(m.load or 0))
    return
  end
  local at = x + wide + 2
  graph(frame, x, y + 1, wide, 2, past.cpu, peak(past.cpu, 1), color.cpu)
  frame:print(at, y + 1, color.cpu("CPU"))
  frame:print(at, y + 2, bold(("%.1f"):format(m.cores)), dim((" / %g cores"):format(m.max_cores)))
  frame:print(x, y + 4, gauge(m.memory, m.max_memory, pool.memory, wide, color.memory))
  frame:print(at, y + 3, color.memory("Memory"))
  frame:print(at, y + 4, bold(("%.1f"):format(gb(m.memory))), dim((" / %.1f GB"):format(gb(m.max_memory))))
  local load = m.load or 0
  graph(frame, x, y + 5, wide, 2, past.load, peak(past.load, 1), color.load)
  frame:print(at, y + 5, color.load("Load"))
  frame:print(at, y + 6, (load > m.max_cores and hot or bold)(("%.1f"):format(load)))
end

-- Where the cards go: how many beside each other, and how wide.
local function columns(width, count)
  local n = math.max(1, math.min(4, math.floor((width - 2) / 44), math.max(count, 1)))
  return n, math.min(76, math.floor((width - 4 - (n - 1) * 2) / n))
end

-- Not in a pcall: Rex can't wait inside one.
local function ask(path)
  local r, err = rex.exec({ "env", "ORBS_CLIENT=rex-orbs", orbs, "api", "GET", "/v1/" .. path }, { timeout = 60 })
  if not r then return nil, tostring(err) end
  if not r.ok then return nil, (r.stderr:gsub("^orbs: ", ""):gsub("%s+$", "")) end
  return rex.json.decode(r.stdout)
end

local function add(list, value)
  list[#list + 1] = value
  while #list > KEEP do table.remove(list, 1) end
  return list
end

local function look(self)
  local all, err = ask("orbs")
  local pool = ask("pool")
  if type(pool) ~= "table" then pool = nil end
  local past = {}
  for name, m in pairs(pool and pool.machines or {}) do
    local p = (self.state.past or {})[name] or { cpu = {}, load = {} }
    past[name] = { cpu = add(p.cpu or {}, m.cores), load = add(p.load or {}, m.load or 0) }
  end
  self.state.error, self.state.orbs, self.state.pool, self.state.past = err, all or {}, pool, past
end

-- The tab of the orb whose card is at (x, y).
local function open_card(self, e)
  local c = self.cache.cards
  if not c or e.y < c.top then return end
  local column = math.floor((e.x - 3) / (c.width + 2))
  if e.x < 3 or column >= c.columns then return end
  local o = self.state.orbs[(math.floor((e.y - c.top) / CARD) + (self.state.scroll or 0)) * c.columns + column + 1]
  if not o then return end
  for _, b in ipairs((rex.call("session.list_blocks", { session_id = self.session_id }) or {}).blocks or {}) do
    if b.label == o.name and b.window_id then
      rex.call("session.focus_block", { session_id = self.session_id, block_id = b.block_id })
      return
    end
  end
end

local function scroll(self, by)
  local c = self.cache.cards
  if c then self.state.scroll = math.max(0, math.min(c.most, (self.state.scroll or 0) + by)) end
end

rex.block_type{
  name = "dev.orbs.orbs",
  title = "Orbs",
  description = "Disposable NixOS machines (orbs) for agents to work in. Shows what each one uses, live. Its methods make, run commands in, and destroy them.",
  methods = methods,
  create = function(self)
    local r = rex.exec({ "hostname" }, { timeout = 5 })
    self.state.host = r and r.ok and r.stdout:match("^[^.%s]+") or "This machine"
    self:after(0, look)
    self:every(EVERY, look)
  end,
  keys = {
    j = function(self) scroll(self, 1) end,
    down = function(self) scroll(self, 1) end,
    k = function(self) scroll(self, -1) end,
    up = function(self) scroll(self, -1) end,
  },
  on = {
    mouse = function(self, e)
      if e.kind == "press" and e.button == "left" then open_card(self, e) end
      if e.kind == "wheel" then scroll(self, e.dy) end
    end,
  },
  draw = function(self, frame)
    local s = self.state
    frame:fill()
    self.cache.cards = nil
    if s.error then
      frame:print(3, 2, hot("● "), s.error)
      return
    end
    if not s.orbs then return end
    local top = 2
    if s.pool then
      draw_total(frame, s)
      local disk = s.pool.disk
      top = 8 + (disk and disk.limit > 0 and 1 or 0) + (disk and disk.warning ~= "" and 1 or 0)
    end
    if #s.orbs == 0 then
      frame:print(3, top, dim("No orbs yet. A new tab in this session makes one."))
      return
    end
    local n, width = columns(frame.width, #s.orbs)
    local rows = math.max(1, math.floor((frame.height - top + 2) / CARD))
    local most = math.max(0, math.ceil(#s.orbs / n) - rows)
    local skip = math.min(s.scroll or 0, most)
    self.cache.cards = { top = top, columns = n, width = width, most = most }
    for i = 1, math.min(rows * n, #s.orbs - skip * n) do
      local o = s.orbs[skip * n + i]
      local x, y = 3 + ((i - 1) % n) * (width + 2), top + math.floor((i - 1) / n) * CARD
      draw_card(frame, x, y, width, o, s.pool and (s.pool.machines or {})[o.name], (s.past or {})[o.name], s.pool)
    end
    if most > 0 then frame:print_right(2, dim(("%d of %d  "):format(math.min((skip + rows) * n, #s.orbs), #s.orbs))) end
  end,
}
