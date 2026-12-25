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
    local started = api("POST", orb(a.name, "/exec"), { command = a.command, root = a.root })
    local r = exec(started.argv, math.max(1, math.min(a.timeout or 30, 120)))
    -- The API log says how it ended. A command that timed out has no code, and a failure here is no reason to fail.
    if r.code then pcall(api, "POST", orb(a.name, "/exec/" .. started.id), { code = r.code }) end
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

local style = rex.tui.style
local used, dim, bold = style{ fg = "cyan" }, style{ dim = true }, style{ bold = true }

-- Solid for what is in use, light for what may still be taken.
local function bar(now, limit, total, width)
  local a = math.min(width, math.floor(now / total * width + 0.5))
  local b = math.min(width, math.max(a, math.floor(limit / total * width + 0.5)))
  return used(("█"):rep(a)), dim(("▒"):rep(b - a) .. ("·"):rep(width - b))
end

local function look(self)
  local ok, all = pcall(api, "GET", "orbs")
  local fine, pool = pcall(api, "GET", "pool")
  self.state.error = not ok and tostring(all) or nil
  self.state.orbs = ok and all or {}
  self.state.pool = fine and pool or nil
end

rex.block_type{
  name = "dev.orbs.orbs",
  title = "Orbs",
  description = "Disposable NixOS machines (orbs) for agents to work in. Shows what each one uses, live. Its methods make, run commands in, and destroy them.",
  methods = methods,
  create = function(self)
    self:after(0, look)
    self:every(2, look)
  end,
  draw = function(self, frame)
    local s, pool = self.state, self.state.pool
    if s.error then
      frame:print(2, 2, s.error)
      return
    end
    if pool then
      local busy = (pool.busy or "") ~= "" and " while " .. pool.busy .. " is open" or ""
      frame:print(2, 2, bold(("%g cores and %g GB to share%s"):format(pool.cores, pool.memory / 1024, busy)))
    end
    if #(s.orbs or {}) == 0 then frame:print(2, 4, dim("No orbs.")) end
    local width = math.max(4, math.min(30, math.floor((frame.width - 48) / 2)))
    for i, o in ipairs(s.orbs or {}) do
      local y, m = i + 3, pool and (pool.machines or {})[o.name]
      local x = frame:print(2, y, ("%-15.14s"):format((o.name:gsub("^orb%-", ""))))
      if not m or o.state ~= "running" then
        frame:print(x, y, dim(o.state))
      else
        x = frame:print(x, y, bar(m.cores, m.max_cores, pool.cores, width))
        x = frame:print(x, y, (" %4.1f/%-4g "):format(m.cores, m.max_cores))
        x = frame:print(x, y, bar(m.memory, m.max_memory, pool.memory, width))
        frame:print(x, y, (" %4.1f/%.1f GB"):format(m.memory / 1024, m.max_memory / 1024))
      end
    end
  end,
}
