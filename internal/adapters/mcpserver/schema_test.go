package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlain(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"true is any value", `true`, `{}`},
		{"false is none", `false`, `{"not":{}}`},
		{"an array of anything", `{"type":"array","items":true}`, `{"type":"array","items":{}}`},
		{
			"a setting's default, deep in a list",
			`{"type":"object","properties":{"settings":{"type":["null","array"],"items":{"type":"object","properties":{"default":true}}}}}`,
			`{"type":"object","properties":{"settings":{"type":["null","array"],"items":{"type":"object","properties":{"default":{}}}}}}`,
		},
		{
			"an object without properties gets none",
			`{"type":"object","additionalProperties":false}`,
			`{"type":"object","additionalProperties":false,"properties":{}}`,
		},
		{
			"a map keeps its values' schema",
			`{"type":"object","additionalProperties":{"type":"array","items":true}}`,
			`{"type":"object","additionalProperties":{"type":"array","items":{}},"properties":{}}`,
		},
		{"a nullable object", `{"type":["null","object"]}`, `{"type":["null","object"],"properties":{}}`},
		{"in a choice", `{"anyOf":[true,{"type":"string"}]}`, `{"anyOf":[{},{"type":"string"}]}`},
		{"in definitions", `{"$defs":{"x":true},"$ref":"#/$defs/x"}`, `{"$defs":{"x":{}},"$ref":"#/$defs/x"}`},
		{
			"what is plain already stays",
			`{"type":"object","properties":{"id":{"type":"string"},"answer":{"description":"any"}},"required":["id"],"additionalProperties":true}`,
			`{"type":"object","properties":{"id":{"type":"string"},"answer":{"description":"any"}},"required":["id"],"additionalProperties":true}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var in any
			require.NoError(t, json.Unmarshal([]byte(c.in), &in))

			got, err := json.Marshal(plain(in))
			require.NoError(t, err)
			assert.JSONEq(t, c.want, string(got))
		})
	}
}

// Every tool's schemas, as tools/list gives them, are plain: no boolean where a schema
// object goes, and every object schema names its properties.
func TestToolListSchemasArePlain(t *testing.T) {
	s := &Server{}
	srv := mcp.NewServer(&mcp.Implementation{Name: "polythought", Version: "test"}, nil)
	srv.AddReceivingMiddleware(s.plainSchemas)

	add(s, srv, Tool[struct{}, whoamiResult]{Name: "whoami", ReadOnly: true, Handle: whoami})

	for _, tools := range []func(*mcp.Server){
		s.addWorkflowTools, s.addEditTools, s.addTestTools, s.addCustomNodeTools, s.addCredentialTools,
		s.addCatalogTools, s.addLibraryTools, s.addConfirmationTools, s.addTradeTools, s.addAdminTools,
		s.addConfigTools, s.addPluginTools, s.addTaskTools, s.addMarketTools, s.addMoneyTools,
		s.addStatsTools, s.addHistoryTools, s.addOversightTools, s.addDataTools, s.addBacktestTools,
	} {
		tools(srv)
	}

	ctx := context.Background()
	clientEnd, serverEnd := mcp.NewInMemoryTransports()

	_, err := srv.Connect(ctx, serverEnd, nil)
	require.NoError(t, err)

	session, err := mcp.NewClient(&mcp.Implementation{Name: "strict-client", Version: "1"}, nil).Connect(ctx, clientEnd, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	listed := 0

	for tool, err := range session.Tools(ctx, nil) {
		require.NoError(t, err)

		listed++

		assert.Empty(t, notPlain(tool.InputSchema, "inputSchema"), tool.Name)

		if tool.OutputSchema != nil {
			assert.Empty(t, notPlain(tool.OutputSchema, "outputSchema"), tool.Name)
		}
	}

	assert.Greater(t, listed, 80, "every group's tools are listed")
}

// notPlain lists where a schema is not plain: a boolean where a schema object goes, or an
// object schema without properties.
func notPlain(schema any, at string) []string {
	data, _ := json.Marshal(schema)

	var v any
	_ = json.Unmarshal(data, &v)

	var found []string

	var walk func(v any, at string)
	walk = func(v any, at string) {
		s, ok := v.(map[string]any)
		if !ok {
			found = append(found, fmt.Sprintf("%s: %v, not a schema object", at, v))
			return
		}

		if isObject(s["type"]) {
			if _, ok := s["properties"]; !ok {
				found = append(found, at+": an object schema without properties")
			}
		}

		for _, k := range subschema {
			if sub, ok := s[k]; ok {
				walk(sub, at+"."+k)
			}
		}

		for _, k := range subschemas {
			list, _ := s[k].([]any)
			for i, sub := range list {
				walk(sub, fmt.Sprintf("%s.%s[%d]", at, k, i))
			}
		}

		for _, k := range byName {
			named, _ := s[k].(map[string]any)
			for name, sub := range named {
				walk(sub, at+"."+k+"."+name)
			}
		}

		if sub, ok := s["additionalProperties"].(map[string]any); ok {
			walk(sub, at+".additionalProperties")
		}
	}

	walk(v, at)

	return found
}
