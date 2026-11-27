package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// A small, explicit stdio MCP adapter; no arbitrary URL or shell tool.
func mcp(args []string) {
	f := flag.NewFlagSet("mcp", flag.ExitOnError)
	base := f.String("url", "http://127.0.0.1:18880", "local admin URL")
	token := f.String("token", os.Getenv("MOCKSTUDIO_TOKEN"), "admin token")
	f.Parse(args)
	u, e := url.Parse(*base)
	if e != nil || u.Scheme != "http" || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") || *token == "" {
		fmt.Fprintln(os.Stderr, "MCP requires a local admin URL and MOCKSTUDIO_TOKEN")
		os.Exit(1)
	}
	mcpLoop(os.Stdin, os.Stdout, *base, *token)
}
func mcpLoop(in io.Reader, out io.Writer, base, token string) {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 4096), 16<<20)
	enc := json.NewEncoder(out)
	c := http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	schema := func(properties map[string]any, required []string) map[string]any {
		return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	}
	str := map[string]string{"type": "string"}
	object := map[string]string{"type": "object"}
	tools := []map[string]any{{"name": "list_services", "description": "List local mock services and endpoint counts (no recordings or secrets).", "inputSchema": schema(map[string]any{}, []string{})}, {"name": "upsert_service", "description": "Create or replace a complete local mock service. Explicitly changes its rules.", "inputSchema": schema(map[string]any{"service": object}, []string{"service"})}, {"name": "send_mock_request", "description": "Execute a request against a local mock service. May change simulation state or contact its configured upstream in record mode.", "inputSchema": schema(map[string]any{"service": str, "method": str, "path": str, "headers": object, "body": str}, []string{"service", "method", "path"})}, {"name": "verify_requests", "description": "Verify exact count and ordered subsequence in the recent journal.", "inputSchema": schema(map[string]any{"service": str, "method": str, "path": str, "count": map[string]string{"type": "integer"}, "ordered": map[string]any{"type": "array", "items": str}}, []string{"count"})}}
	for sc.Scan() {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if e := json.Unmarshal(sc.Bytes(), &req); e != nil {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "Parse error"}})
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		fail := func(code int, msg string) { reply["error"] = map[string]any{"code": code, "message": msg} }
		switch req.Method {
		case "initialize":
			var init struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &init)
			version := "2024-11-05"
			if init.ProtocolVersion == "2025-03-26" || init.ProtocolVersion == "2025-06-18" {
				version = init.ProtocolVersion
			}
			reply["result"] = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "MockStudio", "version": "1.0.0"}}
		case "ping":
			reply["result"] = map[string]any{}
		case "tools/list":
			reply["result"] = map[string]any{"tools": tools}
		case "tools/call":
			var p struct {
				Name      string                     `json:"name"`
				Arguments map[string]json.RawMessage `json:"arguments"`
			}
			if e := json.Unmarshal(req.Params, &p); e != nil {
				fail(-32602, "Invalid parameters")
				break
			}
			method, path := "GET", "/api/project"
			var body []byte
			switch p.Name {
			case "list_services":
			case "upsert_service":
				method, path = "POST", "/api/services"
				body = p.Arguments["service"]
			case "send_mock_request":
				method, path = "POST", "/api/try"
				body, _ = json.Marshal(p.Arguments)
			case "verify_requests":
				method, path = "POST", "/api/verify"
				body, _ = json.Marshal(p.Arguments)
			default:
				fail(-32602, "Unknown tool")
			}
			if reply["error"] != nil {
				break
			}
			r, e := http.NewRequest(method, strings.TrimRight(base, "/")+path, bytes.NewReader(body))
			var message string
			isError := false
			if e == nil {
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				var res *http.Response
				res, e = c.Do(r)
				if e == nil {
					b, er := io.ReadAll(io.LimitReader(res.Body, 16<<20))
					res.Body.Close()
					e = er
					message = string(b)
					isError = res.StatusCode >= 400
					if p.Name == "list_services" && !isError {
						var project struct {
							Services []struct {
								ID, Name, Mode, Workspace string
								Rules                     []json.RawMessage
							}
						}
						if e = json.Unmarshal(b, &project); e == nil {
							summary := []map[string]any{}
							for _, s := range project.Services {
								summary = append(summary, map[string]any{"id": s.ID, "name": s.Name, "mode": s.Mode, "workspace": s.Workspace, "rules": len(s.Rules)})
							}
							x, _ := json.Marshal(summary)
							message = string(x)
						}
					}
				}
			}
			if e != nil {
				message = e.Error()
				isError = true
			}
			reply["result"] = map[string]any{"content": []map[string]string{{"type": "text", "text": message}}, "isError": isError}
		default:
			fail(-32601, "Method not found")
		}
		_ = enc.Encode(reply)
	}
}
