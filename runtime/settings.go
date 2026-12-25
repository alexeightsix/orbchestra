package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/alexeightsix/orbchestra/driver"
)

// The settings are the fields of Config: their tags say what else there is to know.

// Setting is what the API answers about one.
type Setting struct {
	Key         string   `json:"key" about:"As in config.toml, with dots: orbstack.cpu"`
	Type        string   `json:"type" enum:"string bool int list table" about:"A table has a line for each entry, with a key of its own."`
	Value       any      `json:"value" about:"In effect. Of the setting's type; a table is an object."`
	Default     any      `json:"default" about:"What it is when it isn't set."`
	Set         bool     `json:"set" about:"It is in config.toml."`
	Description string   `json:"description" about:"What it does."`
	Choices     []string `json:"choices,omitempty" about:"The only values it can have, if there are such."`
	Min         int      `json:"min,omitempty" about:"The least it can be, if there is a range."`
	Max         int      `json:"max,omitempty" about:"The most it can be, if there is a range."`
	Zero        string   `json:"zero,omitempty" about:"What 0 means, if it can be 0 outside that range."`

	old   any // before a change
	path  toml.Key
	field reflect.Value
	tag   reflect.StructTag
}

var types = map[reflect.Kind]string{
	reflect.String: "string", reflect.Bool: "bool", reflect.Int: "int", reflect.Slice: "list", reflect.Map: "table",
}

// settings lists those of c. Their fields are c's own, so they can be changed.
func settings(c *Config, defined []toml.Key) (all []Setting) {
	preset := defaults()
	var walk func(value, preset reflect.Value, path toml.Key)
	walk = func(value, preset reflect.Value, path toml.Key) {
		for i := range value.NumField() {
			field, value, preset := value.Type().Field(i), value.Field(i), preset.Field(i)
			name := field.Tag.Get("toml")
			if name == "" {
				name = strings.ToLower(field.Name)
			}
			path := append(slices.Clone(path), name)
			if field.Type.Kind() == reflect.Struct {
				walk(value, preset, path)
				continue
			}
			s := Setting{Type: types[field.Type.Kind()], Value: value.Interface(), Default: preset.Interface(),
				Description: field.Tag.Get("about"), path: path, field: value, tag: field.Tag}
			s.Min, _ = strconv.Atoi(field.Tag.Get("min"))
			s.Max, _ = strconv.Atoi(field.Tag.Get("max"))
			s.Zero = field.Tag.Get("zero")
			if name == "driver" {
				for _, d := range driver.Drivers {
					s.Choices = append(s.Choices, d.Name)
				}
			}
			all = append(all, s)
			if entries, ok := s.Value.(map[string]string); ok {
				for _, source := range slices.Sorted(maps.Keys(entries)) {
					all = append(all, entry(s, source))
				}
			}
		}
	}
	walk(reflect.ValueOf(c).Elem(), reflect.ValueOf(&preset).Elem(), nil)
	for i, s := range all {
		all[i].Key = s.path.String()
		all[i].Set = slices.ContainsFunc(defined, s.at)
	}
	return all
}

// entry is one line of a table.
func entry(table Setting, name string) Setting {
	value, _ := table.Value.(map[string]string)
	return Setting{Type: "string", Value: value[name], Default: "", Description: table.Description,
		path: append(slices.Clone(table.path), name), field: table.field}
}

// at says whether the setting is what a key in the file is about. Like the decoder, it
// takes capitals too, but not in the names of a table's entries.
func (s Setting) at(key toml.Key) bool {
	return slices.EqualFunc(s.path, key, func(a, b string) bool {
		return a == b || !s.isEntry() && strings.EqualFold(a, b)
	})
}

func (s Setting) isEntry() bool { return s.field.Kind() == reflect.Map && s.Type == "string" }

func parseConfig(text string) (*Config, []Setting, error) {
	c := defaults()
	meta, err := toml.Decode(text, &c)
	if err != nil {
		return nil, nil, fmt.Errorf("config.toml: %w", err)
	}
	return &c, settings(&c, meta.Keys()), nil
}

// Settings are the ones in effect, or only the one called key.
func Settings(key string) ([]Setting, error) {
	text, err := os.ReadFile(configPath("config.toml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	_, all, err := parseConfig(string(text))
	if err != nil || key == "" {
		return all, err
	}
	s, err := findSetting(all, key)
	s.Key = s.path.String()
	return []Setting{s}, err
}

// findSetting returns the setting that someone means by key, also a new entry of a table.
func findSetting(all []Setting, key string) (Setting, error) {
	path, err := parseKey(key)
	if err != nil {
		path = strings.SplitN(key, ".", 2) // copy.~/a, when a shell took the quotes
	}
	for _, s := range all {
		if s.at(path) {
			return s, nil
		}
	}
	for _, s := range all {
		if s.Type == "table" && len(path) > 1 && s.at(path[:1]) {
			if len(path) > 2 { // copy.~/a.txt, the same
				path = strings.SplitN(key, ".", 2)
			}
			return entry(s, path[1]), nil
		}
	}
	return Setting{}, fail(400, "There is no setting %q. `orbs config ls` lists them.", key)
}

func parseKey(key string) (toml.Key, error) {
	if strings.ContainsAny(key, "\n#=") {
		return nil, errors.New("not a key")
	}
	var any map[string]any
	meta, err := toml.Decode(key+" = 0", &any)
	if err != nil {
		return nil, err
	}
	return meta.Keys()[len(meta.Keys())-1], nil
}

// parse reads a value for the setting and says what is wrong with it. Text will do for
// every type: that is all a command line has.
func (s Setting) parse(value json.RawMessage) (any, error) {
	if s.Type == "table" {
		return nil, fail(400, "%s is a table. Set one line of it: %s.\"NAME\"", s.path, s.path)
	}
	var text string
	if isText := json.Unmarshal(value, &text) == nil; isText && s.Type != "string" {
		value = json.RawMessage(text)
	}
	wants := map[string]string{"string": "text", "bool": "true or false", "int": "a whole number", "list": `a list, like ["a", "b"]`}[s.Type]
	into := reflect.New(reflect.TypeFor[string]())
	if !s.isEntry() {
		into = reflect.New(s.field.Type())
	}
	if json.Unmarshal(value, into.Interface()) != nil {
		return nil, fail(400, "%s must be %s.", s.path, wants)
	}
	parsed := into.Elem().Interface()
	switch v := parsed.(type) {
	case int:
		if s.Max > 0 && !(s.Zero != "" && v == 0) && (v < s.Min || v > s.Max) {
			also := ""
			if s.Zero != "" {
				also = ", or 0: " + s.Zero
			}
			return nil, fail(400, "%s must be from %d to %d%s.", s.path, s.Min, s.Max, also)
		}
	case string:
		if pattern := s.tag.Get("match"); pattern != "" && !regexp.MustCompile(pattern).MatchString(v) {
			return nil, fail(400, "%s can't be %q.", s.path, v)
		}
		if s.path.String() == "module" {
			if _, err := moduleFiles(v); err != nil {
				return nil, err
			}
		}
		if s.Choices != nil && !slices.Contains(s.Choices, v) {
			return nil, fail(400, "%s must be %s.", s.path, strings.Join(s.Choices, " or "))
		}
		if source := s.path[len(s.path)-1]; s.isEntry() && (v == "" || !strings.HasPrefix(source, "~/") && !filepath.IsAbs(source)) {
			return nil, fail(400, "Copy from a path that starts with ~/ or /, to one in the orb's home.")
		}
	}
	return parsed, nil
}

var writing sync.Mutex

// seen is what the settings in config.toml were at the last look, to find what someone
// changes in an editor. nil before the first one. For who holds writing.
var seen map[string]string

func (r *Runtime) watchConfig() {
	writing.Lock()
	defer writing.Unlock()
	all, err := Settings("")
	if err != nil {
		return // being edited
	}
	now := map[string]string{}
	for _, s := range all {
		if s.Set && s.Type != "table" {
			text, _ := json.Marshal(s.Value)
			now[s.Key] = string(text)
		}
	}
	if seen != nil {
		keys := maps.Clone(now)
		maps.Copy(keys, seen)
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			if before, ok := seen[key]; before != now[key] || !ok {
				r.did(LogLine{Operation: "settingEdited", Setting: key}, nil)
			}
		}
	}
	seen = now
}

// SetSetting changes one line of config.toml, or removes it if value is null.
func SetSetting(key string, value json.RawMessage) (Setting, error) {
	writing.Lock()
	defer writing.Unlock()
	path := configPath("config.toml")
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Setting{}, err
	}
	want, all, err := parseConfig(string(old))
	if err != nil {
		return Setting{}, fail(400, "Correct the file first. %v", err)
	}
	s, err := findSetting(all, key)
	if err != nil {
		return s, err
	}
	before := s.Value
	s.old = before
	var line string
	if string(value) == "null" {
		if s.Type == "table" {
			_, err := s.parse(value)
			return s, err
		}
		if s.isEntry() {
			delete(want.Copy, s.path[1])
		} else {
			s.field.Set(reflect.ValueOf(s.Default))
		}
	} else {
		parsed, err := s.parse(value)
		if err != nil {
			return s, err
		}
		if s.isEntry() {
			want.Copy[s.path[1]] = parsed.(string)
		} else {
			s.field.Set(reflect.ValueOf(parsed))
		}
		text, err := toml.Marshal(map[string]any{"x": parsed})
		if err != nil {
			return s, err
		}
		_, line, _ = strings.Cut(strings.TrimSpace(string(text)), " = ")
	}
	if s.path[0] == "names" {
		if err := want.Names.check(); err != nil {
			return s, err
		}
	}
	unsafe := fail(409, "%s is written in a way that can't be changed safely from here. Edit %s.", s.path, path)
	text, ok := edit(string(old), s, line)
	if !ok {
		return s, unsafe
	}
	got, now, err := parseConfig(text)
	if err != nil || !same(got, want) {
		return s, unsafe
	}
	if s, err = findSetting(now, key); err != nil || s.Set != (line != "") {
		return s, unsafe
	}
	s.Key, s.old = s.path.String(), before
	if text != string(old) {
		err = rewrite(path, []byte(text))
	}
	if err == nil && seen != nil {
		if delete(seen, s.Key); s.Set {
			text, _ := json.Marshal(s.Value)
			seen[s.Key] = string(text)
		}
	}
	return s, err
}

// rewrite replaces a file of the user's own. If it is a link, that stays one.
func rewrite(path string, data []byte) error {
	mode := fs.FileMode(0o600)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	} else if _, err := os.Lstat(path); err == nil {
		return fail(409, "%s is a link to a file that isn't there.", path)
	}
	if strings.HasPrefix(path, "/nix/store/") {
		return fail(409, "%s is managed by Nix, so it can't be changed here. Change it in your Nix config.", filepath.Base(path))
	}
	if mode&0o200 == 0 {
		return fail(409, "%s is read-only.", path)
	}
	err := replaceFile(path, data, mode)
	if errors.Is(err, fs.ErrPermission) {
		return fail(409, "%s can't be written: %v", path, err)
	}
	return err
}

func same(a, b *Config) bool {
	one, _ := json.Marshal(a)
	two, _ := json.Marshal(b)
	return string(one) == string(two)
}

// edit puts the value on the line of the setting, or removes that if value is empty. The
// caller checks that the result means what it should.
func edit(text string, s Setting, value string) (string, bool) {
	lines := strings.SplitAfter(text, "\n")
	if last := len(lines) - 1; lines[last] == "" {
		lines = lines[:last]
	} else {
		lines[last] += "\n"
	}
	table, name := s.path[:len(s.path)-1], s.path[len(s.path)-1]
	in := toml.Key{}    // the table that the line is in
	first := len(lines) // the first line of a table
	after := -1         // where a new line of the setting's table goes
	if len(table) == 0 {
		after = 0
	}
	assigned := false
	for i := 0; i < len(lines); i++ {
		start := strings.TrimSpace(lines[i])
		if start == "" || start[0] == '#' {
			continue
		}
		// An entry may take more lines than one.
		var any map[string]any
		var meta toml.MetaData
		end, err := i, error(nil)
		for ; end < len(lines); end++ {
			if meta, err = toml.Decode(strings.Join(lines[i:end+1], ""), &any); err == nil {
				break
			}
		}
		if err != nil || len(meta.Keys()) == 0 {
			return "", false
		}
		if start[0] == '[' {
			in = meta.Keys()[len(meta.Keys())-1]
			first = min(first, i)
			if (Setting{path: table}).at(in) && len(table) > 0 {
				after = i + 1
			}
			continue
		}
		key := append(slices.Clone(in), assignedKey(meta)...)
		if s.at(key) {
			if end > i {
				return "", false
			}
			if value == "" {
				return strings.Join(slices.Delete(lines, i, i+1), ""), true
			}
			from, to, ok := valueIn(lines[i])
			if !ok {
				return "", false
			}
			lines[i] = lines[i][:from] + value + lines[i][to:]
			return strings.Join(lines, ""), true
		}
		if (Setting{path: table}).at(in) || len(table) == 0 && len(in) == 0 {
			after, assigned = end+1, true
		}
		i = end
	}
	if value == "" {
		return strings.Join(lines, ""), true
	}
	line := toml.Key{name}.String() + " = " + value + "\n"
	if len(table) == 0 && !assigned {
		// Above the first table, and what is said about it.
		for after = first; after > 0 && after < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[after-1]), "#"); after-- {
		}
		if after < len(lines) {
			line += "\n"
		}
	}
	if after < 0 {
		after = len(lines)
		line = "[" + table.String() + "]\n" + line
		if after > 0 {
			line = "\n" + line
		}
	}
	return strings.Join(slices.Insert(lines, after, line), ""), true
}

// assignedKey is the key of a line's assignment, not those inside its value.
func assignedKey(meta toml.MetaData) toml.Key {
	for _, key := range meta.Keys() {
		if kind := meta.Type(key...); kind != "Hash" {
			return key
		}
	}
	return meta.Keys()[0]
}

// valueIn finds the value in `key = value # comment`.
func valueIn(line string) (from, to int, ok bool) {
	quote, equals := byte(0), -1
	to = len(strings.TrimRight(line, " \t\r\n"))
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case quote == '"' && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '=' && equals < 0:
			equals = i
		case c == '#':
			to = len(strings.TrimRight(line[:i], " \t"))
			i = len(line)
		}
	}
	if equals < 0 {
		return 0, 0, false
	}
	from = equals + 1
	from += len(line[from:]) - len(strings.TrimLeft(line[from:], " \t"))
	return from, to, from < to
}
