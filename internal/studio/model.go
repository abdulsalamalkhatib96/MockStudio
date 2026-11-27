package studio

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const MaxBody = 2 << 20
const MaxJournal = 300
const MaxRecords = 100

type Condition struct {
	Source string `json:"source"`
	Key    string `json:"key"`
	Op     string `json:"op"`
	Value  any    `json:"value"`
}
type Response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	DelayMS int               `json:"delay_ms"`
}
type Action struct {
	Collection string `json:"collection"`
	Key        string `json:"key"`
	Operation  string `json:"operation"`
	Value      string `json:"value"`
}
type Webhook struct {
	URL      string `json:"url"`
	Body     string `json:"body"`
	Secret   string `json:"secret,omitempty"`
	DelayMS  int    `json:"delay_ms"`
	Attempts int    `json:"attempts"`
}
type Rule struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Method        string      `json:"method"`
	Path          string      `json:"path"`
	Priority      int         `json:"priority"`
	Disabled      bool        `json:"disabled"`
	Conditions    []Condition `json:"conditions"`
	Any           bool        `json:"any"`
	Scope         string      `json:"scope"`
	RequiredState string      `json:"required_state"`
	NextState     string      `json:"next_state"`
	Response      Response    `json:"response"`
	Sequence      []Response  `json:"sequence"`
	Actions       []Action    `json:"actions"`
	Idempotency   bool        `json:"idempotency"`
	Webhook       *Webhook    `json:"webhook,omitempty"`
}
type Service struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Workspace string            `json:"workspace"`
	Mode      string            `json:"mode"`
	Upstream  string            `json:"upstream"`
	Rules     []Rule            `json:"rules"`
	Variables map[string]string `json:"variables"`
}
type Entry struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Service    string    `json:"service"`
	Rule       string    `json:"rule"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	DurationMS int64     `json:"duration_ms"`
	Detail     string    `json:"detail"`
}
type Recording struct {
	ID          string    `json:"id"`
	Service     string    `json:"service"`
	Method      string    `json:"method"`
	Path        string    `json:"path"`
	Query       string    `json:"query"`
	RequestBody string    `json:"request_body"`
	Response    Response  `json:"response"`
	Time        time.Time `json:"time"`
}
type Cached struct {
	Hash     string   `json:"hash"`
	Response Response `json:"response"`
}
type Delivery struct {
	ID          string    `json:"id"`
	Service     string    `json:"service"`
	URL         string    `json:"url"`
	Body        string    `json:"body"`
	Secret      string    `json:"secret,omitempty"`
	Due         time.Time `json:"due"`
	Attempts    int       `json:"attempts"`
	MaxAttempts int       `json:"max_attempts"`
	Status      string    `json:"status"`
	LastError   string    `json:"last_error"`
}
type Project struct {
	Services   []Service                  `json:"services"`
	States     map[string]string          `json:"states"`
	Data       map[string]json.RawMessage `json:"data"`
	Counters   map[string]int             `json:"counters"`
	Cache      map[string]Cached          `json:"cache"`
	Journal    []Entry                    `json:"journal"`
	Recordings []Recording                `json:"recordings"`
	Deliveries []Delivery                 `json:"deliveries"`
}
type Studio struct {
	mu          sync.Mutex
	p           Project
	file        string
	token       string
	allowRemote bool
	client      *http.Client
	closing     chan struct{}
	closeOnce   sync.Once
	workers     sync.WaitGroup
}

func id() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func fresh() Project {
	return Project{Services: []Service{}, States: map[string]string{}, Data: map[string]json.RawMessage{}, Counters: map[string]int{}, Cache: map[string]Cached{}, Journal: []Entry{}, Recordings: []Recording{}, Deliveries: []Delivery{}}
}
func normalize(p *Project) {
	if p.Services == nil {
		p.Services = []Service{}
	}
	if p.States == nil {
		p.States = map[string]string{}
	}
	if p.Data == nil {
		p.Data = map[string]json.RawMessage{}
	}
	if p.Counters == nil {
		p.Counters = map[string]int{}
	}
	if p.Cache == nil {
		p.Cache = map[string]Cached{}
	}
	if p.Journal == nil {
		p.Journal = []Entry{}
	}
	if p.Recordings == nil {
		p.Recordings = []Recording{}
	}
	if p.Deliveries == nil {
		p.Deliveries = []Delivery{}
	}
}
func New(file, token string, allowRemote bool) (*Studio, error) {
	s := &Studio{p: fresh(), file: file, token: token, allowRemote: allowRemote, closing: make(chan struct{})}
	s.client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(r *http.Request, v []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{Proxy: nil, DialContext: s.dial}}
	if file != "" {
		b, e := os.ReadFile(file)
		if e == nil {
			if e = json.Unmarshal(b, &s.p); e != nil {
				return nil, e
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	normalize(&s.p)
	for _, svc := range s.p.Services {
		if e := validateService(svc); e != nil {
			return nil, e
		}
	}
	for i := range s.p.Deliveries {
		if s.p.Deliveries[i].Status == "sending" {
			s.p.Deliveries[i].Status = "pending"
		}
	}
	s.workers.Add(1)
	go s.worker()
	return s, nil
}
func (s *Studio) Close() { s.closeOnce.Do(func() { close(s.closing); s.workers.Wait() }) }
func (s *Studio) save() error {
	if s.file == "" {
		return nil
	}
	b, e := json.Marshal(s.p)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(s.file), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(s.file), ".studio-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(f.Name(), s.file)
}
func clone(p Project) Project {
	b, _ := json.Marshal(p)
	var q Project
	_ = json.Unmarshal(b, &q)
	normalize(&q)
	return q
}
func (s *Studio) commit(p Project) error {
	old := s.p
	s.p = p
	if e := s.save(); e != nil {
		s.p = old
		return e
	}
	return nil
}
func (s *Studio) Snapshot() Project { s.mu.Lock(); defer s.mu.Unlock(); return clone(s.p) }
func validateURL(v string) error {
	u, e := url.Parse(v)
	if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("invalid HTTP URL: %s", v)
	}
	return nil
}

var slug = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func validateService(v Service) error {
	if !slug.MatchString(v.ID) || strings.TrimSpace(v.Name) == "" {
		return errors.New("service ID must be a slug and name is required")
	}
	if v.Mode != "mock" && v.Mode != "record" && v.Mode != "replay" {
		return errors.New("mode must be mock, record or replay")
	}
	if v.Mode == "record" || v.Upstream != "" {
		if e := validateURL(v.Upstream); e != nil {
			return e
		}
	}
	ids := map[string]bool{}
	for _, r := range v.Rules {
		if !slug.MatchString(r.ID) || ids[r.ID] || r.Method == "" || !strings.HasPrefix(r.Path, "/") {
			return fmt.Errorf("invalid or duplicate rule %s", r.ID)
		}
		ids[r.ID] = true
		if strings.Contains(r.Path, "?") {
			return errors.New("path must not include query")
		}
		for _, c := range r.Conditions {
			switch c.Op {
			case "eq", "ne", "gt", "gte", "lt", "lte", "contains", "exists", "missing", "regex":
			default:
				return fmt.Errorf("unsupported condition %s", c.Op)
			}
			if c.Op == "regex" {
				if _, e := regexp.Compile(fmt.Sprint(c.Value)); e != nil {
					return e
				}
			}
		}
		for _, res := range append([]Response{r.Response}, r.Sequence...) {
			if res.Status < 200 || res.Status > 599 || res.DelayMS < 0 || res.DelayMS > 60000 {
				return errors.New("status must be 200–599 and delay 0–60000")
			}
		}
		for _, a := range r.Actions {
			if !slug.MatchString(a.Collection) || a.Key == "" || (a.Operation != "put" && a.Operation != "delete" && a.Operation != "merge") {
				return errors.New("invalid data action")
			}
		}
		if r.Webhook != nil {
			w := r.Webhook
			if e := validateURL(w.URL); e != nil {
				return e
			}
			if w.DelayMS < 0 || w.DelayMS > 86400000 || w.Attempts < 1 || w.Attempts > 10 {
				return errors.New("invalid webhook scheduling settings")
			}
		}
	}
	return nil
}
func (s *Studio) Upsert(v Service) error {
	if e := validateService(v); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := clone(s.p)
	for i, x := range p.Services {
		if x.ID == v.ID {
			p.Services[i] = v
			return s.commit(p)
		}
	}
	p.Services = append(p.Services, v)
	return s.commit(p)
}
