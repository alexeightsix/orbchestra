-- Your own Lua, run after something happened to an orb. watch.lua loads this and calls the
-- function that it returns with the orbs, after each look at them.
--
-- The hooks are in orbs-hooks.lua, in Rex's configuration folder. Without that file nothing
-- happens. A hook comes after the event: it can't stop or change a step.
--
-- An event is found once, in the API log, which has every step in order, also when several
-- come between two looks. Only what the log doesn't say comes from the state of the orbs:
-- an orb that someone woke by opening a shell or running a command, and a login link.
local events = {
  "creating", "ready", "failed", "login", "started", "stopped", "renamed", "updated",
  "destroyed", "marked", "kept", "priority", "any",
}
local window = "10m" -- of the API log that is read each time
local seconds = 20 -- that a hook may take

local config = os.getenv("XDG_CONFIG_HOME") or os.getenv("HOME") .. "/.config"
local path = config .. "/rex/orbs-hooks.lua"

local function has(list, wanted)
  for _, item in ipairs(list) do
    if item == wanted then return true end
  end
  return false
end

-- The event of a line of the API log, with what it adds. Nothing for a line that is not
-- one, or that failed.
local function event_of(line)
  local operation, params = line.operation, line.params or {}
  if operation == "createEnded" or operation == "updateEnded" then
    if line.error then return "failed", line.error end
    return operation == "createEnded" and "ready" or "updated"
  end
  if line.error or (line.status or 0) >= 400 then return end
  if operation == "renameOrb" then
    local old = line.path:match("[^/]+$")
    return "renamed", old:find("^orb%-") and old or "orb-" .. old
  elseif operation == "setPriority" then
    return "priority", params.priority
  elseif operation == "priorityEnded" then
    return "priority", "normal"
  elseif operation == "deleteOrbLater" then
    return "marked", params["in"]
  end
  local simple = {
    createOrb = "creating", startOrb = "started", stopOrb = "stopped", deleteOrb = "destroyed",
    orbCollected = "destroyed", keepOrb = "kept",
  }
  return simple[operation]
end

local function key_of(line)
  return table.concat({ line.time, line.operation or "", line.path or "", line.orb or "", line.job or "" }, " ")
end

return function(orbs, warn)
  local hooks = {} -- the functions of each event, in the order of the file
  local source -- the text of the file at the last look, also when it had an error
  local primed = false -- what there is now is known, and not told
  local seen = {} -- the lines of the API log that were handled
  local known = {} -- the orbs at the last look, by name
  local up = {} -- whether an orb is running or in login, by name, as far as it is known
  local waiting = {} -- the orbs in login, by name
  local doubted = {} -- the orbs that don't show what is known of them, for the first time

  local methods = {}
  -- Runs a command in the orb, and returns what rex.exec does.
  function methods:run(...) return rex.exec({ orbs, "exec", self.name, ... }) end
  -- Gives the agent in the orb a task, and doesn't wait for it. Claude Code has to be
  -- installed there, and logged in.
  function methods:tell(task)
    return rex.exec.start(
      { orbs, "exec", self.name, "claude", "-p", task },
      { detach = true, stdout = false, stderr = false }
    )
  end

  -- Lua can't be stopped from outside, but what a hook waits for can: the commands and
  -- sleeps of a hook end when its time is over.
  local function protected(fn, ...)
    local deadline = os.time() + seconds
    local exec, sleep = rex.exec, rex.sleep
    local function left()
      if os.time() >= deadline then error("it took more than " .. seconds .. " seconds", 0) end
      return deadline - os.time()
    end
    rex.exec = setmetatable({}, {
      __index = exec,
      __call = function(_, argv, options)
        options = options or {}
        options.timeout = math.min(options.timeout or left(), left())
        return exec(argv, options)
      end,
    })
    rex.sleep = function(time) return sleep(math.min(time, left())) end
    local ok, err = pcall(fn, ...)
    rex.exec, rex.sleep = exec, sleep
    return ok, err
  end

  local function tell(event, orb, ...)
    setmetatable(orb, { __index = methods })
    for _, hook in ipairs(hooks[event] or {}) do
      local ok, err = protected(hook, orb, ...)
      if not ok then warn("hook " .. event .. " of " .. orb.name, err) end
    end
    for _, hook in ipairs(hooks.any or {}) do
      local ok, err = protected(hook, event, orb, ...)
      if not ok then warn("hook any (" .. event .. ") of " .. orb.name, err) end
    end
  end

  -- The hooks that a file asks for, or nil and what is wrong with it.
  local function compile(text)
    local found = {}
    local api = {}
    -- Rex's error level 2 doesn't say the line of the file, so this does.
    local function mistake(text) error("orbs-hooks.lua:" .. debug.getinfo(3, "l").currentline .. ": " .. text, 0) end
    function api.on(event, hook)
      if not has(events, event) then
        mistake("there is no event " .. tostring(event) .. ". The events are " .. table.concat(events, ", ") .. ".")
      end
      if type(hook) ~= "function" then mistake("orbs.on(" .. event .. ", FUNCTION) needs a function.") end
      found[event] = found[event] or {}
      table.insert(found[event], hook)
    end
    local chunk, err = loadstring(text, "orbs-hooks.lua")
    if not chunk then return nil, err end
    local ok
    ok, err = protected(chunk, api)
    if not ok then return nil, err end
    return found
  end

  -- Reads the file again when it changed. Hooks that are not valid leave the old ones.
  local function reload()
    local file = io.open(path)
    local text = file and file:read("*a")
    if file then file:close() end
    if text == source then return end
    source = text
    if not text then
      hooks, primed = {}, false
      return
    end
    local found, err = compile(text)
    if not found then return warn("hooks file", err) end
    hooks = found
  end

  local function read_log()
    local r = rex.exec({ orbs, "api", "GET", "/v1/logs/api?limit=10000&since=" .. window }, { timeout = 25 })
    if r and r.ok then return rex.json.decode(r.stdout) end
  end

  -- The lines that are not handled yet.
  local function new_lines(lines)
    local now, fresh = {}, {}
    for _, line in ipairs(lines) do
      local key = key_of(line)
      now[key] = true
      if not seen[key] then table.insert(fresh, line) end
    end
    seen = now
    return fresh
  end

  local function by_name(found)
    local named = {}
    for _, o in ipairs(found) do named[o.name] = o end
    return named
  end

  local function is_up(o) return o.state == "running" or o.state == "login" end
  local function steady(o) return is_up(o) or o.state == "stopped" end

  -- What a step does to what is known of the orbs. Not knowing whether an orb is up says
  -- that its state is looked at before anything is told of it: a new one may be either.
  local function remember(event, name, extra)
    if event == "started" then
      up[name] = true
    elseif event == "stopped" then
      up[name] = false
    elseif event == "renamed" then
      up[name], up[extra], known[extra] = up[extra], nil, nil
    elseif event == "destroyed" then
      up[name], known[name], waiting[name] = nil, nil, nil
    else
      up[name] = nil
    end
  end

  local function handle_lines(lines, current)
    local touched = {}
    for _, line in ipairs(new_lines(lines)) do
      local event, extra = event_of(line)
      if event and line.orb then
        local orb = current[line.orb] or known[line.orb] or { name = line.orb }
        remember(event, line.orb, extra)
        touched[line.orb] = true
        tell(event, orb, extra)
      end
    end
    return touched
  end

  -- What no line says, and the orbs show: they were woken, or need a login. A step changes
  -- the state before its line is written, so a change is only told when it is still there
  -- at the next look and no line was about it. Not for the orbs that a line was about now:
  -- they were looked at before that line.
  local function handle_states(found, touched)
    local now, wondering = {}, {}
    for _, o in ipairs(found) do
      if o.state == "login" then
        now[o.name] = true
        if not waiting[o.name] then tell("login", o) end
      end
      if steady(o) and up[o.name] == nil then up[o.name] = is_up(o) end
      if not touched[o.name] and steady(o) and up[o.name] ~= is_up(o) then
        if doubted[o.name] then
          up[o.name] = is_up(o)
          tell(is_up(o) and "started" or "stopped", o)
        else
          wondering[o.name] = true
        end
      end
    end
    waiting, doubted = now, wondering
  end

  local function prime(found)
    local lines = read_log()
    if not lines then return end
    new_lines(lines)
    for _, o in ipairs(found) do
      if o.state == "login" then waiting[o.name] = true end
      if steady(o) then up[o.name] = is_up(o) end
    end
    known, primed = by_name(found), true
  end

  return function(found)
    reload()
    if next(hooks) == nil then
      primed = false
      return
    end
    if not primed then return prime(found) end
    local lines = read_log()
    if not lines then return end
    local current = by_name(found)
    handle_states(found, handle_lines(lines, current))
    known = current
  end
end
