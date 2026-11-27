package studio

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"
)

type request struct {
	Method, Path string
	Query        url.Values
	Headers      http.Header
	Body         any
	Raw          string
	Params       map[string]string
	Vars         map[string]string
	State        string
}

func splitPath(p string) []string { return strings.Split(strings.Trim(p, "/"), "/") }
func matchPath(pattern, path string) (map[string]string, bool) {
	a, b := splitPath(pattern), splitPath(path)
	m := map[string]string{}
	for i, x := range a {
		if x == "*" && i == len(a)-1 {
			m["wildcard"] = strings.Join(b[i:], "/")
			return m, true
		}
		if i >= len(b) {
			return nil, false
		}
		if strings.HasPrefix(x, ":") {
			m[x[1:]] = b[i]
		} else if strings.HasPrefix(x, "{") && strings.HasSuffix(x, "}") {
			m[x[1:len(x)-1]] = b[i]
		} else if x != b[i] {
			return nil, false
		}
	}
	return m, len(a) == len(b)
}
func get(v any, path string) (any, bool) {
	path = strings.TrimPrefix(strings.TrimPrefix(path, "$"), ".")
	if path == "" {
		return v, v != nil
	}
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			v, ok = x[k]
			if !ok {
				return nil, false
			}
		case []any:
			i, e := strconv.Atoi(k)
			if e != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}
func condition(c Condition, r request) bool {
	var v any
	var ok bool
	switch c.Source {
	case "body":
		v, ok = get(r.Body, c.Key)
	case "query":
		v, ok = r.Query[c.Key]
		if ok {
			v = r.Query.Get(c.Key)
		}
	case "header":
		a := r.Headers.Values(c.Key)
		ok = len(a) > 0
		if ok {
			v = a[0]
		}
	case "cookie":
		for _, line := range r.Headers.Values("Cookie") {
			for _, part := range strings.Split(line, ";") {
				k, x, found := strings.Cut(strings.TrimSpace(part), "=")
				if found && k == c.Key {
					v = x
					ok = true
				}
			}
		}
	case "path":
		v, ok = r.Params[c.Key]
	case "raw":
		v = r.Raw
		ok = true
	}
	if c.Op == "exists" {
		return ok
	}
	if c.Op == "missing" {
		return !ok
	}
	if !ok {
		return false
	}
	a, b := fmt.Sprint(v), fmt.Sprint(c.Value)
	switch c.Op {
	case "eq":
		return a == b
	case "ne":
		return a != b
	case "contains":
		return strings.Contains(a, b)
	case "regex":
		q, e := regexp.Compile(b)
		return e == nil && q.MatchString(a)
	}
	x, e := strconv.ParseFloat(a, 64)
	y, f := strconv.ParseFloat(b, 64)
	if e != nil || f != nil {
		return false
	}
	switch c.Op {
	case "gt":
		return x > y
	case "gte":
		return x >= y
	case "lt":
		return x < y
	case "lte":
		return x <= y
	}
	return false
}
func matches(r Rule, q request) bool {
	if len(r.Conditions) == 0 {
		return true
	}
	for _, c := range r.Conditions {
		ok := condition(c, q)
		if r.Any && ok {
			return true
		}
		if !r.Any && !ok {
			return false
		}
	}
	return !r.Any
}
func dataKey(service, collection, key string) string { return service + "/" + collection + "/" + key }
func render(src string, r request, p *Project, svc string) (string, error) {
	if !strings.Contains(src, "{{") {
		return src, nil
	}
	f := template.FuncMap{"uuid": func() string {
		x := id()
		return x[:8] + "-" + x[8:12] + "-4" + x[13:16] + "-a" + x[17:20] + "-" + x[20:]
	}, "seededInt": func(seed string, max int) (int, error) {
		if max <= 0 {
			return 0, fmt.Errorf("max must be positive")
		}
		h := sha256.Sum256([]byte(seed))
		return int(binary.BigEndian.Uint64(h[:8]) % uint64(max)), nil
	}, "now": func() string { return time.Now().UTC().Format(time.RFC3339Nano) }, "json": func(v any) (string, error) { b, e := json.Marshal(v); return string(b), e }, "lookup": func(c, k string) (any, error) {
		v, ok := p.Data[dataKey(svc, c, k)]
		if !ok {
			return nil, fmt.Errorf("record not found: %s/%s", c, k)
		}
		var a any
		e := json.Unmarshal(v, &a)
		return a, e
	}, "has": func(c, k string) bool { _, ok := p.Data[dataKey(svc, c, k)]; return ok }, "field": func(v any, k string) any { x, _ := get(v, k); return x }}
	t, e := template.New("response").Option("missingkey=error").Funcs(f).Parse(src)
	if e != nil {
		return "", e
	}
	var b bytes.Buffer
	e = t.Execute(&b, r)
	if b.Len() > MaxBody {
		return "", fmt.Errorf("rendered output too large")
	}
	return b.String(), e
}
func (s *Studio) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return nil, e
	}
	ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
	if e != nil {
		return nil, e
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		if !s.allowRemote && !ip.IP.IsLoopback() {
			continue
		}
		c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if e == nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("outbound connection refused or unavailable (non-loopback requires --allow-remote)")
}
func errResp(status int, detail string) Response {
	b, _ := json.Marshal(map[string]string{"error": detail})
	return Response{Status: status, Headers: map[string]string{"Content-Type": "application/json"}, Body: string(b)}
}
func addJournal(p *Project, e Entry) {
	p.Journal = append(p.Journal, e)
	if len(p.Journal) > MaxJournal {
		p.Journal = p.Journal[len(p.Journal)-MaxJournal:]
	}
}
func applyActions(p *Project, svc string, r Rule, q request) error {
	for _, a := range r.Actions {
		k, e := render(a.Key, q, p, svc)
		if e != nil {
			return e
		}
		key := dataKey(svc, a.Collection, k)
		if a.Operation == "delete" {
			delete(p.Data, key)
			continue
		}
		raw, e := render(a.Value, q, p, svc)
		if e != nil {
			return e
		}
		if !json.Valid([]byte(raw)) {
			return fmt.Errorf("data action must render JSON")
		}
		if a.Operation == "merge" {
			var x, y map[string]any
			if old, ok := p.Data[key]; ok {
				if e = json.Unmarshal(old, &x); e != nil {
					return e
				}
			}
			if e = json.Unmarshal([]byte(raw), &y); e != nil {
				return e
			}
			if x == nil {
				x = map[string]any{}
			}
			for k, v := range y {
				x[k] = v
			}
			b, _ := json.Marshal(x)
			raw = string(b)
		}
		p.Data[key] = json.RawMessage(raw)
	}
	return nil
}
func reqHash(q request) string {
	b, _ := json.Marshal([]any{q.Method, q.Path, q.Query, q.Raw})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (s *Studio) evaluate(p *Project, svc Service, q request) (Response, string, string, error) {
	rules := append([]Rule(nil), svc.Rules...)
	sort.SliceStable(rules, func(i, j int) bool { return rules[i].Priority > rules[j].Priority })
	for _, r := range rules {
		if r.Disabled || (r.Method != "*" && !strings.EqualFold(r.Method, q.Method)) {
			continue
		}
		params, ok := matchPath(r.Path, q.Path)
		if !ok {
			continue
		}
		q.Params = params
		q.Vars = svc.Variables
		if !matches(r, q) {
			continue
		}
		scope := r.Scope
		if scope == "" {
			scope = "global"
		}
		scope, e := render(scope, q, p, svc.ID)
		if e != nil {
			return Response{}, r.ID, "", e
		}
		sk := svc.ID + "/" + scope
		q.State = p.States[sk]
		if q.State == "" {
			q.State = "initial"
		}
		key := q.Headers.Get("Idempotency-Key")
		ck := svc.ID + "/" + r.ID + "/" + key
		if r.Idempotency && key != "" {
			if old, ok := p.Cache[ck]; ok {
				if old.Hash != reqHash(q) {
					return errResp(409, "idempotency key reused with different request"), r.ID, "idempotency conflict", nil
				}
				return old.Response, r.ID, "idempotent replay", nil
			}
		}
		if r.RequiredState != "" && r.RequiredState != q.State {
			continue
		}
		res := r.Response
		if len(r.Sequence) > 0 {
			n := p.Counters[sk+"/"+r.ID]
			if n >= len(r.Sequence) {
				n = len(r.Sequence) - 1
			}
			res = r.Sequence[n]
			p.Counters[sk+"/"+r.ID]++
		}
		if e = applyActions(p, svc.ID, r, q); e != nil {
			return Response{}, r.ID, "", e
		}
		if r.NextState != "" {
			p.States[sk] = r.NextState
		}
		res.Body, e = render(res.Body, q, p, svc.ID)
		if e != nil {
			return Response{}, r.ID, "", e
		}
		headers := map[string]string{}
		for k, v := range res.Headers {
			headers[k], e = render(v, q, p, svc.ID)
			if e != nil {
				return Response{}, r.ID, "", e
			}
		}
		res.Headers = headers
		if r.Idempotency && key != "" {
			p.Cache[ck] = Cached{reqHash(q), res}
		}
		if r.Webhook != nil {
			w := r.Webhook
			body, e := render(w.Body, q, p, svc.ID)
			if e != nil {
				return Response{}, r.ID, "", e
			}
			target, e := render(w.URL, q, p, svc.ID)
			if e != nil {
				return Response{}, r.ID, "", e
			}
			if e = validateURL(target); e != nil {
				return Response{}, r.ID, "", e
			}
			p.Deliveries = append(p.Deliveries, Delivery{ID: id(), Service: svc.ID, URL: target, Body: body, Secret: w.Secret, Due: time.Now().Add(time.Duration(w.DelayMS) * time.Millisecond), MaxAttempts: w.Attempts, Status: "pending"})
		}
		return res, r.ID, "matched", nil
	}
	return errResp(404, "no matching mock rule"), "", "unmatched", nil
}
func (s *Studio) Mock(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "cross-site browser requests disabled", 403)
		return
	}
	started := time.Now()
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/s/"), "/", 2)
	if !strings.HasPrefix(r.URL.Path, "/s/") || len(parts) == 0 {
		http.NotFound(w, r)
		return
	}
	service := parts[0]
	path := "/"
	if len(parts) == 2 {
		path += parts[1]
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if e != nil {
		http.Error(w, "body too large", 413)
		return
	}
	q := request{Method: r.Method, Path: path, Query: r.URL.Query(), Headers: r.Header.Clone(), Raw: string(b)}
	_ = json.Unmarshal(b, &q.Body)
	s.mu.Lock()
	var svc Service
	for _, v := range s.p.Services {
		if v.ID == service {
			svc = v
			break
		}
	}
	if svc.ID == "" {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	var res Response
	var rule, detail string
	var rec *Recording
	if svc.Mode == "record" {
		s.mu.Unlock()
		res, rec = s.record(r.Context(), svc, q)
		detail = "recorded upstream"
		if rec == nil {
			detail = "upstream failure"
		}
		s.mu.Lock()
	} else if svc.Mode == "replay" {
		res = errResp(404, "no matching recording")
		detail = "unmatched replay"
		for i := len(s.p.Recordings) - 1; i >= 0; i-- {
			x := s.p.Recordings[i]
			if x.Service == service && x.Method == q.Method && x.Path == q.Path && x.Query == q.Query.Encode() && x.RequestBody == q.Raw {
				res = x.Response
				rule = x.ID
				detail = "replayed"
				break
			}
		}
	}
	p := clone(s.p)
	if svc.Mode == "mock" {
		res, rule, detail, e = s.evaluate(&p, svc, q)
		if e != nil {
			p = clone(s.p)
			res = errResp(500, e.Error())
			detail = "render/action error"
		}
	}
	if rec != nil {
		p.Recordings = append(p.Recordings, *rec)
		if len(p.Recordings) > MaxRecords {
			p.Recordings = p.Recordings[len(p.Recordings)-MaxRecords:]
		}
	}
	addJournal(&p, Entry{id(), time.Now(), service, rule, q.Method, path, res.Status, time.Since(started).Milliseconds() + int64(res.DelayMS), detail})
	if e = s.commit(p); e != nil {
		res = errResp(500, "persistence failure")
	}
	s.mu.Unlock()
	if res.DelayMS > 0 {
		select {
		case <-time.After(time.Duration(res.DelayMS) * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}
	writeResponse(w, res)
}
func writeResponse(w http.ResponseWriter, res Response) {
	for k, v := range res.Headers {
		switch strings.ToLower(k) {
		case "connection", "content-length", "transfer-encoding", "upgrade", "trailer", "keep-alive", "proxy-authenticate", "proxy-authorization", "te":
			continue
		}
		w.Header().Set(k, v)
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(res.Status)
	_, _ = io.WriteString(w, res.Body)
}
func (s *Studio) record(ctx context.Context, svc Service, q request) (Response, *Recording) {
	if !utf8.ValidString(q.Raw) {
		return errResp(502, "binary request recording not supported"), nil
	}
	u, e := url.Parse(svc.Upstream)
	if e != nil {
		return errResp(502, e.Error()), nil
	}
	u.Path = strings.TrimRight(u.Path, "/") + q.Path
	u.RawPath = ""
	u.RawQuery = q.Query.Encode()
	r, e := http.NewRequestWithContext(ctx, q.Method, u.String(), strings.NewReader(q.Raw))
	if e != nil {
		return errResp(502, e.Error()), nil
	}
	for k, v := range q.Headers {
		switch strings.ToLower(k) {
		case "host", "connection", "content-length", "transfer-encoding", "upgrade", "proxy-authorization", "te", "trailer", "keep-alive":
			continue
		}
		r.Header[k] = v
	}
	rr, e := s.client.Do(r)
	if e != nil {
		return errResp(502, e.Error()), nil
	}
	defer rr.Body.Close()
	b, e := io.ReadAll(io.LimitReader(rr.Body, MaxBody+1))
	if e != nil || len(b) > MaxBody {
		return errResp(502, "upstream response exceeds limit or failed"), nil
	}
	if !utf8.Valid(b) {
		return errResp(502, "binary upstream response not supported in record mode"), nil
	}
	if !utf8.ValidString(q.Raw) {
		return errResp(502, "binary request recording not supported"), nil
	}
	h := map[string]string{}
	for k, v := range rr.Header {
		h[k] = strings.Join(v, ", ")
	}
	res := Response{rr.StatusCode, h, string(b), 0}
	return res, &Recording{id(), svc.ID, q.Method, q.Path, q.Query.Encode(), q.Raw, res, time.Now()}
}
func (s *Studio) worker() {
	defer s.workers.Done()
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.closing:
			return
		case <-t.C:
			s.deliver()
		}
	}
}
func (s *Studio) deliver() {
	s.mu.Lock()
	p := clone(s.p)
	var d Delivery
	for i, x := range p.Deliveries {
		if x.Status == "pending" && !x.Due.After(time.Now()) {
			p.Deliveries[i].Status = "sending"
			p.Deliveries[i].Attempts++
			d = p.Deliveries[i]
			break
		}
	}
	if d.ID == "" {
		s.mu.Unlock()
		return
	}
	if s.commit(p) != nil {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	r, e := http.NewRequest("POST", d.URL, strings.NewReader(d.Body))
	if e == nil {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-MockStudio-Event-ID", d.ID)
		if d.Secret != "" {
			h := hmac.New(sha256.New, []byte(d.Secret))
			h.Write([]byte(d.Body))
			r.Header.Set("X-MockStudio-Signature", hex.EncodeToString(h.Sum(nil)))
		}
		var rr *http.Response
		rr, e = s.client.Do(r)
		if e == nil {
			rr.Body.Close()
			if rr.StatusCode < 200 || rr.StatusCode >= 300 {
				e = fmt.Errorf("HTTP %d", rr.StatusCode)
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p = clone(s.p)
	for i, x := range p.Deliveries {
		if x.ID != d.ID || x.Status != "sending" {
			continue
		}
		if e == nil {
			p.Deliveries[i].Status = "delivered"
		} else {
			p.Deliveries[i].LastError = e.Error()
			if x.Attempts >= x.MaxAttempts {
				p.Deliveries[i].Status = "failed"
			} else {
				p.Deliveries[i].Status = "pending"
				p.Deliveries[i].Due = time.Now().Add(time.Duration(1<<min(x.Attempts, 6)) * time.Second)
			}
		}
	}
	_ = s.commit(p)
}
