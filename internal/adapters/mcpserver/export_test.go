package mcpserver

import "github.com/mark3labs/mcp-go/server"

// MCP gives tests in package mcpserver_test the registered tools. Those tests
// run against the assembled server, which imports this package.
func (s *Server) MCP() *server.MCPServer { return s.mcp }

var SDKTools = sdkTools
