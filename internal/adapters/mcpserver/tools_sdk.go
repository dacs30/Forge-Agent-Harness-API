package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"

	"haas/pkg/sdk"
)

// sdkTools names the tools whose definition and behaviour come from the Go SDK
// dispatcher, so both surfaces share one implementation. MCP adds user_id.
var sdkTools = map[string]bool{
	"haas_register_skill": true,
	"haas_list_skills":    true,
	"haas_get_skill":      true,
	"haas_delete_skill":   true,
	"haas_install_skill":  true,
	"haas_get_snapshot":   true,
}

func (s *Server) registerSDKTools() {
	for _, def := range sdk.Tools() {
		if !sdkTools[def.Name] {
			continue
		}
		tool := mcp.NewTool(def.Name, mcp.WithDescription(def.Description))
		if err := json.Unmarshal(def.InputSchema, &tool.InputSchema); err != nil {
			panic(fmt.Sprintf("invalid input schema for %s: %v", def.Name, err)) // static data, covered by tests
		}
		userIDParam(&tool)
		s.mcp.AddTool(tool, s.handleSDKTool)
	}

	s.mcp.AddTool(
		mcp.NewTool("haas_list_tenant_skills",
			mcp.WithDescription("List all registered skills across every end-user under this API key. Useful for service owners to get a full view of all skills regardless of which user registered them."),
		),
		s.handleListTenantSkills,
	)
}

// sdkClient adapts the REST client to the SDK, keeping its key and user scope.
func (c *haasClient) sdkClient() *sdk.Client {
	return sdk.New(c.baseURL, c.apiKey, sdk.WithHTTPClient(c.httpClient)).ForUser(c.userID)
}

func (s *Server) handleSDKTool(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	input, err := json.Marshal(req.GetArguments())
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("invalid arguments: %s", err)), nil
	}
	text, err := s.scopedClient(ctx, req).sdkClient().Dispatch(ctx, req.Params.Name, input)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("%s failed: %s", req.Params.Name, err)), nil
	}
	return mcp.NewToolResultText(text), nil
}

func (s *Server) handleListTenantSkills(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	skills, err := s.clientFromContext(ctx).sdkClient().ListTenantSkills(ctx)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("failed to list tenant skills: %s", err)), nil
	}

	if len(skills) == 0 {
		return mcp.NewToolResultText("No skills found across all users."), nil
	}

	data, err := json.MarshalIndent(skills, "", "  ")
	if err != nil {
		return mcp.NewToolResultError("failed to encode skills"), nil
	}
	return mcp.NewToolResultText(string(data)), nil
}

// envVarsArg reads the env_vars object argument, formatting values as strings.
func envVarsArg(req mcp.CallToolRequest) map[string]string {
	raw, ok := req.GetArguments()["env_vars"].(map[string]any)
	if !ok {
		return nil
	}
	vars := make(map[string]string, len(raw))
	for k, v := range raw {
		vars[k] = fmt.Sprintf("%v", v)
	}
	return vars
}
