package runtime

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

// SchemaText is Schema as it is written to docs/openapi.json.
func SchemaText() ([]byte, error) {
	text, err := json.MarshalIndent(Schema(), "", "  ")
	return append(text, '\n'), err
}

// Schema describes the API as an OpenAPI document, made from the routes and the types.
func Schema() any {
	types := map[string]any{}
	paths := map[string]map[string]any{}
	failed := map[string]any{}
	for status, about := range errorStatuses {
		failed[status] = content(about, schemaOf(reflect.TypeFor[problem](), types))
	}
	for _, route := range routes() {
		method, path, _ := strings.Cut(route.call, " ")
		answer := schemaOf(reflect.TypeOf(route.answer), types)
		if reflect.TypeOf(route.answer) != nil && reflect.TypeOf(route.answer).Kind() == reflect.Pointer {
			answer = map[string]any{"oneOf": []any{answer, map[string]any{"type": "null"}}}
		}
		done := content("Done.", answer)
		if route.media != "" {
			done = map[string]any{"description": "Done. With follow=true it goes on, until the client goes.",
				"content": map[string]any{route.media: map[string]any{"schema": map[string]any{"type": "string"}}}}
		}
		if route.follows != "" {
			done["content"].(map[string]any)[route.follows] = map[string]any{"schema": map[string]any{"type": "string", "description": "With follow=true: one JSON object of LogLine a line."}}
		}
		responses := map[string]any{"200": done}
		for _, status := range route.fails(method, path) {
			responses[status] = failed[status]
		}
		group := strings.Split(path, "/")[2]
		if group == "name" || group == "ssh" {
			group = "orbs"
		}
		call := map[string]any{"operationId": route.id, "tags": []string{group}, "responses": responses}
		summary, more, ok := strings.Cut(route.about, ". ")
		if call["summary"] = summary; ok {
			call["summary"], call["description"] = summary+".", more
		}
		if route.cli != "" {
			call["x-cli"] = route.cli
		}
		var parameters []any
		for _, part := range strings.Split(path, "{")[1:] {
			name, _, _ := strings.Cut(part, "}")
			text, about := map[string]any{"type": "string"}, "An orb. xyz is the same as orb-xyz."
			switch name {
			case "provider":
				about, text["enum"] = "The agent that the prompt is for.", Providers
			case "id":
				about = "The id that the call which began it answered."
			}
			parameters = append(parameters, map[string]any{"name": name, "in": "path", "required": true, "description": about, "schema": text})
		}
		for line := range strings.Lines(route.query) {
			name, about, _ := strings.Cut(strings.TrimSpace(line), ": ")
			kind := map[string]any{"type": "string"}
			switch name {
			case "log":
				kind = map[string]any{"type": "integer", "minimum": 0}
			case "limit":
				kind = map[string]any{"type": "integer", "minimum": 1, "maximum": 10000}
			case "all", "failed", "follow", "force":
				kind = map[string]any{"type": "boolean"}
			}
			about = strings.ToUpper(about[:1]) + about[1:] + "."
			parameters = append(parameters, map[string]any{"name": name, "in": "query", "description": about, "schema": kind})
		}
		if parameters != nil {
			call["parameters"] = parameters
		}
		if route.takes != "" {
			call["requestBody"] = takes(route.takes, types)
		}
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][strings.ToLower(method)] = call
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{"title": "Orbchestra API", "version": "1",
			"description": "Disposable NixOS machines for coding agents. The API is on a unix socket that only its user can open: ~/.local/state/orbs/api.sock, or what ORBS_SOCKET says. `orbs api METHOD PATH [JSON]` calls it. GET /v1/config describes the settings. A string with the format go-duration is like 30m, 2h or 1h30m."},
		"servers":    []any{map[string]any{"url": "http://orbs", "description": "Any host name will do on the socket."}},
		"paths":      paths,
		"components": map[string]any{"schemas": types},
	}
}

type problem struct {
	Error string `json:"error" about:"One sentence for a person."`
}

var errorStatuses = map[string]string{
	"400": "The request is wrong: the error says what.",
	"404": "There is no such orb, no log of it, or no such run.",
	"409": "Not possible as things are now, such as an orb that is being made or a name that is taken.",
	"500": "Anything else, such as a command of the driver that failed.",
	"503": "The driver is off, so nobody knows if there is such an orb.",
	"507": "The orbs use all of their disk space: no new one until some are deleted.",
}

// fails lists the statuses other than 200 that a call can have.
func (r route) fails(method, path string) []string {
	statuses := []string{"500"}
	if r.takes != "" || r.query != "" || strings.Contains(path, "{") {
		statuses = append(statuses, "400")
	}
	if strings.Contains(path, "{name}") || strings.HasPrefix(path, "/v1/sessions") || strings.HasPrefix(path, "/v1/base") {
		statuses = append(statuses, "404")
		if !strings.HasSuffix(path, "/logs") {
			statuses = append(statuses, "503")
		}
	}
	if method != "GET" && !strings.Contains(path, "prompt") || path == "/v1/name" {
		statuses = append(statuses, "409")
	}
	if strings.HasPrefix(r.takes, newOrbFields) {
		statuses = append(statuses, "507")
	}
	return statuses
}

func content(about string, schema any) map[string]any {
	return map[string]any{"description": about, "content": map[string]any{"application/json": map[string]any{"schema": schema}}}
}

// takes is the body of a call, with only the fields that it reads. Those with a ? may be
// left out.
func takes(fields string, types map[string]any) any {
	properties, required := map[string]any{}, []string{}
	all := reflect.TypeFor[body]()
	for name := range strings.FieldsSeq(fields) {
		name, optional := strings.CutSuffix(name, "?")
		if !optional {
			required = append(required, name)
		}
		for i := range all.NumField() {
			if field := all.Field(i); field.Tag.Get("json") == name {
				properties[name] = property(field, types)
			}
		}
	}
	return map[string]any{"required": len(required) > 0, "content": map[string]any{"application/json": map[string]any{
		"schema": map[string]any{"type": "object", "properties": properties, "required": required}}}}
}

func property(field reflect.StructField, types map[string]any) any {
	schema := schemaOf(field.Type, types)
	if about := field.Tag.Get("about"); about != "" {
		schema["description"] = about
	}
	if values := field.Tag.Get("enum"); values != "" {
		schema["enum"] = strings.Fields(values)
	}
	if format := field.Tag.Get("format"); format != "" {
		schema["format"] = format
	}
	return schema
}

func schemaOf(t reflect.Type, types map[string]any) map[string]any {
	if t == nil {
		return map[string]any{"type": "null"}
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		return map[string]any{}
	}
	if t == reflect.TypeFor[time.Time]() {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return schemaOf(t.Elem(), types)
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), types)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), types)}
	case reflect.Struct:
		name := strings.ToUpper(t.Name()[:1]) + t.Name()[1:]
		if types[name] == nil {
			properties, required := map[string]any{}, []string{}
			for i := range t.NumField() {
				field := t.Field(i)
				name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
				if name == "" {
					continue
				}
				properties[name] = property(field, types)
				if options != "omitempty" {
					required = append(required, name)
				}
			}
			types[name] = map[string]any{"type": "object", "properties": properties, "required": required}
		}
		return map[string]any{"$ref": "#/components/schemas/" + name}
	}
	return map[string]any{} // anything
}
