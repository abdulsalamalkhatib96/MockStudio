package studio

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func obj(v any) map[string]any { x, _ := v.(map[string]any); return x }
func arr(v any) []any          { x, _ := v.([]any); return x }
func str(v any) string         { x, _ := v.(string); return x }
func asJSON(v any) string      { b, _ := json.MarshalIndent(v, "", "  "); return string(b) }
func importRules(format string, b []byte) ([]Rule, error) {
	var v map[string]any
	if e := json.Unmarshal(b, &v); e != nil {
		return nil, e
	}
	out := []Rule{}
	add := func(method, path, name string, status int, body string) {
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		if status < 200 || status > 599 {
			status = 200
		}
		out = append(out, Rule{ID: id(), Name: name, Method: strings.ToUpper(method), Path: path, Response: Response{Status: status, Body: body, Headers: map[string]string{"Content-Type": "application/json"}}})
	}
	switch format {
	case "openapi":
		for path, ops := range obj(v["paths"]) {
			for method, operation := range obj(ops) {
				switch method {
				case "get", "post", "put", "patch", "delete", "head", "options":
				default:
					continue
				}
				o := obj(operation)
				responses := obj(o["responses"])
				status := 200
				var response any
				for _, code := range []string{"200", "201", "202", "204", "default"} {
					if x, ok := responses[code]; ok {
						response = x
						if n, e := strconv.Atoi(code); e == nil {
							status = n
						}
						break
					}
				}
				body := "{}"
				content := obj(obj(response)["content"])
				media := obj(content["application/json"])
				if ex, ok := media["example"]; ok {
					body = asJSON(ex)
				} else if ex, ok := obj(media["schema"])["example"]; ok {
					body = asJSON(ex)
				}
				if status == 204 {
					body = ""
				}
				add(method, path, str(o["summary"]), status, body)
			}
		}
	case "postman":
		var walk func([]any)
		walk = func(items []any) {
			for _, item := range items {
				i := obj(item)
				if nested := arr(i["item"]); len(nested) > 0 {
					walk(nested)
					continue
				}
				req := obj(i["request"])
				method := str(req["method"])
				if method == "" {
					continue
				}
				raw := str(req["url"])
				if raw == "" {
					raw = str(obj(req["url"])["raw"])
				}
				path := raw
				if u, e := url.Parse(strings.ReplaceAll(raw, "{{baseUrl}}", "http://mock.local")); e == nil && u.Path != "" {
					path = u.Path
				}
				body := "{}"
				status := 200
				if responses := arr(i["response"]); len(responses) > 0 {
					res := obj(responses[0])
					body = str(res["body"])
					if n, ok := res["code"].(float64); ok {
						status = int(n)
					}
				}
				add(method, path, str(i["name"]), status, body)
			}
		}
		walk(arr(v["item"]))
	case "har":
		for _, entry := range arr(obj(v["log"])["entries"]) {
			e := obj(entry)
			req, res := obj(e["request"]), obj(e["response"])
			u, err := url.Parse(str(req["url"]))
			if err != nil {
				continue
			}
			status, _ := res["status"].(float64)
			content := obj(res["content"])
			if str(content["encoding"]) == "base64" {
				continue
			}
			add(str(req["method"]), u.Path, str(req["method"])+" "+u.Path, int(status), str(content["text"]))
		}
	default:
		return nil, fmt.Errorf("format must be openapi, postman or har")
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no supported endpoints found")
	}
	return out, nil
}
