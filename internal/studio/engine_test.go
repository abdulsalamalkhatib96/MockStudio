package studio

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func start(t *testing.T, file string) *Studio {
	t.Helper()
	s, e := New(file, "test-token", false)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s
}
func demo(t *testing.T, s *Studio) {
	t.Helper()
	b, _ := ui.ReadFile("ui/demo.json")
	var v Service
	if e := json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	if e := s.Upsert(v); e != nil {
		t.Fatal(e)
	}
}
func call(s *Studio, m, p, b, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(m, "http://localhost/s/"+p, strings.NewReader(b))
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	s.Mock(w, r)
	return w
}
func assert(t *testing.T, w *httptest.ResponseRecorder, code int, contains string) {
	t.Helper()
	if w.Code != code || !strings.Contains(w.Body.String(), contains) {
		t.Fatalf("got %d %s; want %d %s", w.Code, w.Body.String(), code, contains)
	}
}
func TestPaymentLifecycleAndPersistence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.json")
	s := start(t, file)
	demo(t, s)
	assert(t, call(s, "GET", "payments/payments/A", "", ""), 404, "not found")
	body := `{"reference":"A","amount":500,"currency":"AED"}`
	assert(t, call(s, "POST", "payments/payments", body, "key-1"), 201, "pending")
	assert(t, call(s, "POST", "payments/payments/A/refund", "", ""), 409, "invalid state")
	assert(t, call(s, "POST", "payments/payments/A/confirm", "", "confirm"), 200, "completed")
	assert(t, call(s, "POST", "payments/payments", body, "key-1"), 201, "pending")
	assert(t, call(s, "POST", "payments/payments", strings.Replace(body, "500", "501", 1), "key-1"), 409, "idempotency")
	s.Close()
	s2 := start(t, file)
	assert(t, call(s2, "GET", "payments/payments/A", "", ""), 200, "completed")
	assert(t, call(s2, "POST", "payments/payments/A/refund", "", "refund"), 200, "refunded")
	assert(t, call(s2, "GET", "payments/payments/A", "", ""), 200, "refunded")
}
func TestConcurrentIdempotency(t *testing.T) {
	s := start(t, "")
	demo(t, s)
	var wg sync.WaitGroup
	errs := make(chan string, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := call(s, "POST", "payments/payments", `{"reference":"concurrent","amount":100,"currency":"AED"}`, "same")
			if w.Code != 201 {
				errs <- w.Body.String()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	p := s.Snapshot()
	if len(p.Data) != 1 || len(p.Cache) != 1 {
		t.Fatalf("duplicate state: %+v", p)
	}
	n := 0
	for _, e := range p.Journal {
		if e.Detail == "matched" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("actual executions %d", n)
	}
}
func TestSequenceAndCondition(t *testing.T) {
	s := start(t, "")
	demo(t, s)
	for _, n := range []int{503, 429, 200, 200} {
		assert(t, call(s, "GET", "payments/unstable", "", ""), n, "")
	}
	assert(t, call(s, "POST", "payments/payments", `{"reference":"X","amount":0}`, ""), 422, "positive")
}
func TestAtomicRollback(t *testing.T) {
	s := start(t, "")
	r := Rule{ID: "bad", Method: "GET", Path: "/bad", Response: Response{Status: 200, Body: `{{ .Body.missing }}`}, NextState: "done", Actions: []Action{{Collection: "items", Key: "x", Operation: "put", Value: `{"a":1}`}}}
	if e := s.Upsert(Service{ID: "x", Name: "X", Mode: "mock", Rules: []Rule{r}}); e != nil {
		t.Fatal(e)
	}
	assert(t, call(s, "GET", "x/bad", "", ""), 500, "")
	p := s.Snapshot()
	if len(p.Data)+len(p.States) != 0 {
		t.Fatal("partial state mutation")
	}
}
func TestRecordReplayAndImport(t *testing.T) {
	s := start(t, "")
	hits := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"path":%q,"body":%q}`, r.URL.Path, string(b))
	}))
	defer up.Close()
	v := Service{ID: "r", Name: "Record", Mode: "record", Upstream: up.URL}
	if e := s.Upsert(v); e != nil {
		t.Fatal(e)
	}
	assert(t, call(s, "POST", "r/create?q=1", `{"a":1}`, ""), 201, "/create")
	v.Mode = "replay"
	if e := s.Upsert(v); e != nil {
		t.Fatal(e)
	}
	assert(t, call(s, "POST", "r/create?q=1", `{"a":1}`, ""), 201, "/create")
	assert(t, call(s, "POST", "r/create?q=2", `{"a":1}`, ""), 404, "no matching")
	if hits != 1 {
		t.Fatal("replay contacted upstream")
	}
	for _, x := range []struct{ format, doc string }{{"openapi", `{"paths":{"/pets/{id}":{"get":{"responses":{"200":{"content":{"application/json":{"example":{"ok":true}}}}}}}}}`}, {"postman", `{"item":[{"name":"test","request":{"method":"GET","url":"http://example.test/a"},"response":[{"code":200,"body":"{}"}]}]}`}, {"har", `{"log":{"entries":[{"request":{"method":"GET","url":"http://example.test/a"},"response":{"status":200,"content":{"text":"{}"}}}]}}`}} {
		r, e := importRules(x.format, []byte(x.doc))
		if e != nil || len(r) != 1 {
			t.Fatalf("%s: %v %v", x.format, r, e)
		}
	}
}
func TestWebhookRetrySignature(t *testing.T) {
	s := start(t, "")
	var mu sync.Mutex
	hits := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h := hmac.New(sha256.New, []byte("secret"))
		h.Write(b)
		if r.Header.Get("X-MockStudio-Signature") != hex.EncodeToString(h.Sum(nil)) {
			t.Error("invalid signature")
		}
		mu.Lock()
		defer mu.Unlock()
		hits++
		if hits == 1 {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	defer up.Close()
	r := Rule{ID: "x", Method: "POST", Path: "/go", Response: Response{Status: 200, Body: "{}"}, Webhook: &Webhook{URL: up.URL, Body: `{"event":"paid"}`, Secret: "secret", Attempts: 3}}
	if e := s.Upsert(Service{ID: "w", Name: "Hooks", Mode: "mock", Rules: []Rule{r}}); e != nil {
		t.Fatal(e)
	}
	assert(t, call(s, "POST", "w/go", "", ""), 200, "{}")
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		p := s.Snapshot()
		if len(p.Deliveries) == 1 && p.Deliveries[0].Status == "delivered" {
			if p.Deliveries[0].Attempts != 2 {
				t.Fatal("wrong attempt count")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("delivery not completed")
}
func TestAdminAuthAndVerification(t *testing.T) {
	s := start(t, "")
	demo(t, s)
	h := s.Admin("http://127.0.0.1:18881")
	req := httptest.NewRequest("GET", "http://localhost/api/project", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert(t, w, 401, "token")
	req = httptest.NewRequest("GET", "http://evil.example/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert(t, w, 403, "Host")
	call(s, "GET", "payments/unstable", "", "")
	req = httptest.NewRequest("POST", "http://localhost/api/verify", bytes.NewBufferString(`{"service":"payments","count":1,"ordered":["GET /unstable"]}`))
	req.Header.Set("Authorization", "Bearer test-token")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert(t, w, 200, `"passed":true`)
}
func TestRemoteBlocked(t *testing.T) {
	s := start(t, "")
	v := Service{ID: "r", Name: "Record", Mode: "record", Upstream: "http://192.0.2.1"}
	if e := s.Upsert(v); e != nil {
		t.Fatal(e)
	}
	assert(t, call(s, "GET", "r/", "", ""), 502, "non-loopback")
}
