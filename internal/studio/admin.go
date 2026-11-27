package studio

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

//go:embed ui/*
var ui embed.FS

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func failure(w http.ResponseWriter, status int, e any) {
	writeJSON(w, status, map[string]any{"error": fmt.Sprint(e)})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	if e := d.Decode(v); e != nil {
		return e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return fmt.Errorf("expected one JSON value")
	}
	return nil
}
func (s *Studio) Admin(mockURL string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		b, _ := ui.ReadFile("ui/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		token, _ := json.Marshal(s.token)
		base, _ := json.Marshal(mockURL)
		page := strings.ReplaceAll(strings.ReplaceAll(string(b), "__TOKEN__", string(token)), "__MOCK_URL__", string(base))
		_, _ = io.WriteString(w, page)
	})
	for _, name := range []string{"app.js", "style.css", "icon.svg"} {
		name := name
		mux.HandleFunc("/"+name, func(w http.ResponseWriter, r *http.Request) {
			b, _ := ui.ReadFile("ui/" + name)
			switch name {
			case "app.js":
				w.Header().Set("Content-Type", "text/javascript")
			case "style.css":
				w.Header().Set("Content-Type", "text/css")
			case "icon.svg":
				w.Header().Set("Content-Type", "image/svg+xml")
			}
			_, _ = w.Write(b)
		})
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1 {
			failure(w, 401, "missing or invalid API token")
			return
		}
		s.api(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, e := strings.Cut(host, ":"); e {
			host = h
		}
		if host != "localhost" && host != "127.0.0.1" {
			failure(w, 403, "local Host required")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}
func (s *Studio) api(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	switch {
	case path == "demo" && r.Method == "POST":
		b, _ := ui.ReadFile("ui/demo.json")
		var v Service
		if e := json.Unmarshal(b, &v); e != nil {
			failure(w, 500, e)
			return
		}
		if e := s.Upsert(v); e != nil {
			failure(w, 400, e)
			return
		}
		writeJSON(w, 200, v)
	case path == "try" && r.Method == "POST":
		var v struct {
			Service, Method, Path, Body string
			Headers                     map[string]string
		}
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		if !slug.MatchString(v.Service) || !strings.HasPrefix(v.Path, "/") {
			failure(w, 400, "invalid service or path")
			return
		}
		u, e := url.ParseRequestURI(v.Path)
		if e != nil || u.IsAbs() {
			failure(w, 400, "invalid request path")
			return
		}
		req, e := http.NewRequestWithContext(r.Context(), v.Method, "http://127.0.0.1/s/"+v.Service+v.Path, strings.NewReader(v.Body))
		if e != nil {
			failure(w, 400, e)
			return
		}
		for k, x := range v.Headers {
			req.Header.Set(k, x)
		}
		rec := httptest.NewRecorder()
		start := time.Now()
		s.Mock(rec, req)
		writeJSON(w, 200, map[string]any{"status": rec.Code, "headers": rec.Header(), "body": rec.Body.String(), "duration_ms": time.Since(start).Milliseconds()})
	case path == "health" && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"ok": true, "version": "1.0.0"})
	case path == "project" && r.Method == "GET":
		writeJSON(w, 200, s.Snapshot())
	case path == "services" && r.Method == "POST":
		var v Service
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		if e := s.Upsert(v); e != nil {
			failure(w, 400, e)
			return
		}
		writeJSON(w, 200, v)
	case strings.HasPrefix(path, "services/") && r.Method == "DELETE":
		key := strings.TrimPrefix(path, "services/")
		s.mutate(w, func(p *Project) error {
			for i, v := range p.Services {
				if v.ID == key {
					p.Services = append(p.Services[:i], p.Services[i+1:]...)
					resetService(p, key)
					p.Recordings = filterRecords(p.Recordings, key)
					return nil
				}
			}
			return fmt.Errorf("service not found")
		})
	case path == "reset" && r.Method == "POST":
		var v struct {
			Service string `json:"service"`
		}
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		s.mutate(w, func(p *Project) error {
			if v.Service == "" {
				return fmt.Errorf("service required")
			}
			resetService(p, v.Service)
			return nil
		})
	case path == "journal" && r.Method == "DELETE":
		s.mutate(w, func(p *Project) error { p.Journal = []Entry{}; return nil })
	case path == "project" && r.Method == "PUT":
		var p Project
		if e := decode(w, r, &p); e != nil {
			failure(w, 400, e)
			return
		}
		normalize(&p)
		seen := map[string]bool{}
		for _, v := range p.Services {
			if e := validateService(v); e != nil {
				failure(w, 400, e)
				return
			}
			if seen[v.ID] {
				failure(w, 400, "duplicate service")
				return
			}
			seen[v.ID] = true
		}
		for _, d := range p.Deliveries {
			if e := validateURL(d.URL); e != nil {
				failure(w, 400, e)
				return
			}
		}
		s.mutate(w, func(q *Project) error { *q = p; return nil })
	case path == "webhooks" && r.Method == "POST":
		var v Delivery
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		if e := validateURL(v.URL); e != nil {
			failure(w, 400, e)
			return
		}
		if v.MaxAttempts < 1 || v.MaxAttempts > 10 {
			failure(w, 400, "max_attempts must be 1–10")
			return
		}
		v.ID = id()
		v.Status = "pending"
		v.Attempts = 0
		if v.Due.IsZero() {
			v.Due = time.Now()
		}
		s.mutate(w, func(p *Project) error { p.Deliveries = append(p.Deliveries, v); return nil })
	case strings.HasPrefix(path, "webhooks/") && r.Method == "POST":
		key := strings.TrimPrefix(path, "webhooks/")
		s.mutate(w, func(p *Project) error {
			for _, v := range p.Deliveries {
				if v.ID == key {
					v.ID = id()
					v.Status = "pending"
					v.Attempts = 0
					v.LastError = ""
					v.Due = time.Now()
					p.Deliveries = append(p.Deliveries, v)
					return nil
				}
			}
			return fmt.Errorf("delivery not found")
		})
	case path == "data" && r.Method == "PUT":
		var v struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		if len(strings.SplitN(v.Key, "/", 3)) != 3 || !json.Valid(v.Value) {
			failure(w, 400, "key must be service/collection/id; value must be JSON")
			return
		}
		s.mutate(w, func(p *Project) error { p.Data[v.Key] = v.Value; return nil })
	case path == "data" && r.Method == "DELETE":
		s.mutate(w, func(p *Project) error { delete(p.Data, r.URL.Query().Get("key")); return nil })
	case path == "verify" && r.Method == "POST":
		var v struct {
			Service string   `json:"service"`
			Method  string   `json:"method"`
			Path    string   `json:"path"`
			Count   int      `json:"count"`
			Ordered []string `json:"ordered"`
		}
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		p := s.Snapshot()
		count, index := 0, 0
		for _, x := range p.Journal {
			if v.Service != "" && v.Service != x.Service {
				continue
			}
			if (v.Method == "" || strings.EqualFold(v.Method, x.Method)) && (v.Path == "" || v.Path == x.Path) {
				count++
			}
			if index < len(v.Ordered) && v.Ordered[index] == x.Method+" "+x.Path {
				index++
			}
		}
		writeJSON(w, 200, map[string]any{"passed": count == v.Count && index == len(v.Ordered), "actual": count, "expected": v.Count, "ordered_matched": index})
	case path == "import" && r.Method == "POST":
		var v struct {
			Format   string          `json:"format"`
			Service  string          `json:"service"`
			Document json.RawMessage `json:"document"`
		}
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		rules, e := importRules(v.Format, v.Document)
		if e != nil {
			failure(w, 400, e)
			return
		}
		s.mutate(w, func(p *Project) error {
			for i, svc := range p.Services {
				if svc.ID == v.Service {
					svc.Rules = append(svc.Rules, rules...)
					if e := validateService(svc); e != nil {
						return e
					}
					p.Services[i] = svc
					return nil
				}
			}
			return fmt.Errorf("select existing service")
		})
	case path == "recordings" && r.Method == "DELETE":
		s.mutate(w, func(p *Project) error {
			p.Recordings = filterRecords(p.Recordings, r.URL.Query().Get("service"))
			return nil
		})
	case path == "recordings/promote" && r.Method == "POST":
		var v struct {
			ID string `json:"id"`
		}
		if e := decode(w, r, &v); e != nil {
			failure(w, 400, e)
			return
		}
		s.mutate(w, func(p *Project) error {
			for _, rec := range p.Recordings {
				if rec.ID != v.ID {
					continue
				}
				for i, svc := range p.Services {
					if svc.ID != rec.Service {
						continue
					}
					rule := Rule{ID: id(), Name: "Recorded " + rec.Method + " " + rec.Path, Method: rec.Method, Path: rec.Path, Priority: 10, Response: rec.Response}
					if rec.RequestBody != "" {
						rule.Conditions = append(rule.Conditions, Condition{Source: "raw", Op: "eq", Value: rec.RequestBody})
					}
					q, _ := url.ParseQuery(rec.Query)
					for k, vs := range q {
						if len(vs) > 0 {
							rule.Conditions = append(rule.Conditions, Condition{Source: "query", Key: k, Op: "eq", Value: vs[0]})
						}
					}
					svc.Rules = append(svc.Rules, rule)
					if e := validateService(svc); e != nil {
						return e
					}
					p.Services[i] = svc
					return nil
				}
			}
			return fmt.Errorf("recording not found")
		})
	default:
		failure(w, 404, "unknown admin endpoint")
	}
}
func (s *Studio) mutate(w http.ResponseWriter, fn func(*Project) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := clone(s.p)
	if e := fn(&p); e != nil {
		failure(w, 400, e)
		return
	}
	if e := s.commit(p); e != nil {
		failure(w, 500, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func resetService(p *Project, key string) {
	prefix := key + "/"
	for k := range p.States {
		if strings.HasPrefix(k, prefix) {
			delete(p.States, k)
		}
	}
	for k := range p.Data {
		if strings.HasPrefix(k, prefix) {
			delete(p.Data, k)
		}
	}
	for k := range p.Counters {
		if strings.HasPrefix(k, prefix) {
			delete(p.Counters, k)
		}
	}
	for k := range p.Cache {
		if strings.HasPrefix(k, prefix) {
			delete(p.Cache, k)
		}
	}
	for i := range p.Deliveries {
		if p.Deliveries[i].Service == key && (p.Deliveries[i].Status == "pending" || p.Deliveries[i].Status == "sending") {
			p.Deliveries[i].Status = "cancelled"
		}
	}
}
func filterRecords(v []Recording, key string) []Recording {
	out := []Recording{}
	for _, r := range v {
		if r.Service != key {
			out = append(out, r)
		}
	}
	return out
}
