package mcpserver

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// plainSchemas gives tools/list's schemas in the plainest JSON Schema that says the same.
// The SDK's generator writes a field of any type as the boolean schema true, which strict
// clients refuse where they expect a schema object, and with it the whole tool list.
// They also want every object schema to name its properties, if none. So true becomes
// {}, false becomes {"not": {}}, and an object schema without properties gets an empty
// set. Nothing else changes, and the tools' own schemas, which check what callers send,
// are left as they are: they mean the same.
func (s *Server) plainSchemas(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)

		list, ok := res.(*mcp.ListToolsResult)
		if err != nil || !ok || list == nil {
			return res, err
		}

		plain := *list
		plain.Tools = make([]*mcp.Tool, len(list.Tools))

		for i, t := range list.Tools {
			c := *t // the server's own tools are shared: change a copy

			c.InputSchema = s.plainSchema(ctx, t.Name, t.InputSchema)
			if t.OutputSchema != nil {
				c.OutputSchema = s.plainSchema(ctx, t.Name, t.OutputSchema)
			}

			plain.Tools[i] = &c
		}

		return &plain, nil
	}
}

// plainSchema is schema as plainSchemas gives it, or as it was if it cannot be read.
func (s *Server) plainSchema(ctx context.Context, tool string, schema any) any {
	data, err := json.Marshal(schema)
	if err != nil {
		s.log.Error(ctx, "MCP tool schema not made plain", "tool", tool, "error", err)
		return schema
	}

	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		s.log.Error(ctx, "MCP tool schema not made plain", "tool", tool, "error", err)
		return schema
	}

	return plain(v)
}

// The keywords whose value is a schema, a list of schemas, or schemas by name.
var (
	subschema  = []string{"items", "not", "if", "then", "else", "contains", "propertyNames", "unevaluatedItems"}
	subschemas = []string{"prefixItems", "anyOf", "oneOf", "allOf"}
	byName     = []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"}
)

// plain is the schema v with its boolean subschemas as objects and its object schemas
// with properties. additionalProperties and unevaluatedProperties keep their booleans:
// those are what every client takes there.
func plain(v any) any {
	switch s := v.(type) {
	case bool:
		if s {
			return map[string]any{}
		}

		return map[string]any{"not": map[string]any{}}
	case map[string]any:
		for _, k := range subschema {
			if sub, ok := s[k]; ok {
				s[k] = plain(sub)
			}
		}

		for _, k := range subschemas {
			if list, ok := s[k].([]any); ok {
				for i, sub := range list {
					list[i] = plain(sub)
				}
			}
		}

		for _, k := range byName {
			if named, ok := s[k].(map[string]any); ok {
				for name, sub := range named {
					named[name] = plain(sub)
				}
			}
		}

		for _, k := range []string{"additionalProperties", "unevaluatedProperties"} {
			if sub, ok := s[k].(map[string]any); ok {
				s[k] = plain(sub)
			}
		}

		if _, ok := s["properties"]; !ok && isObject(s["type"]) {
			s["properties"] = map[string]any{}
		}

		return s
	default:
		return v
	}
}

// isObject says whether a schema's type is object, alone or among others.
func isObject(t any) bool {
	switch t := t.(type) {
	case string:
		return t == "object"
	case []any:
		return slices.Contains(t, any("object"))
	default:
		return false
	}
}
