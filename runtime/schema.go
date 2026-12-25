package runtime

import (
	"encoding/json"
	"reflect"
	"strings"
)

// Schema describes the API as an OpenAPI document, made from the routes and the types.
func Schema() any {
	types := map[string]any{}
	paths := map[string]map[string]any{}
	failed := content("What is wrong: 400 the request, 404 no such orb, 409 not in its present state, 500 anything else.",
		schemaOf(reflect.TypeFor[problem](), types))
	for _, route := range routes() {
		method, path, _ := strings.Cut(route.call, " ")
		call := map[string]any{
			"summary":   route.about,
			"responses": map[string]any{"200": content("Done.", schemaOf(reflect.TypeOf(route.answer), types)), "default": failed},
		}
		var parameters []any
		if _, rest, ok := strings.Cut(path, "{"); ok {
			name, _, _ := strings.Cut(rest, "}")
			about := "An orb. xyz is the same as orb-xyz."
			text := map[string]any{"type": "string"}
			if name == "provider" {
				about, text["enum"] = "The agent that the prompt is for.", Providers
			}
			parameters = append(parameters, map[string]any{"name": name, "in": "path", "required": true, "description": about, "schema": text})
		}
		if name, about, ok := strings.Cut(route.query, ": "); ok {
			parameters = append(parameters, map[string]any{"name": name, "in": "query", "description": about, "schema": map[string]any{"type": "string"}})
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
		"info": map[string]any{"title": "orbs", "version": "1",
			"description": "Disposable NixOS machines for coding agents. The API is on a unix socket that only its user can open: ~/.local/state/orbs/api.sock, or what ORBS_SOCKET says. `orbs api METHOD PATH [JSON]` calls it. GET /v1/config describes the settings."},
		"servers":    []any{map[string]any{"url": "http://orbs", "description": "Any host name will do on the socket."}},
		"paths":      paths,
		"components": map[string]any{"schemas": types},
	}
}

type problem struct {
	Error string `json:"error"`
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
	return map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{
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
	return schema
}

func schemaOf(t reflect.Type, types map[string]any) map[string]any {
	if t == nil {
		return map[string]any{"type": "null"}
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		return map[string]any{}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return schemaOf(t.Elem(), types)
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int:
		return map[string]any{"type": "integer"}
	case reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), types)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), types)}
	case reflect.Struct:
		if types[t.Name()] == nil {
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
			types[t.Name()] = map[string]any{"type": "object", "properties": properties, "required": required}
		}
		return map[string]any{"$ref": "#/components/schemas/" + t.Name()}
	}
	return map[string]any{} // anything
}
