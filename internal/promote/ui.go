package promote

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The page holds no rollout state of its own. Every load asks the hub for the
// current review, so reopening after any interruption shows what remains.
type page struct {
	app   App
	order string
	token string

	mu      sync.Mutex
	busy    bool
	phase   string
	failure string
	results []StageResult
	ended   string
}

func (a App) Serve(listen, order string) error {
	if Page == nil {
		return fmt.Errorf("the review page is shown by cub mini, in the confighub mini package, which this program is not")
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil || (host != "127.0.0.1" && host != "localhost") {
		return fmt.Errorf("the review page listens on loopback only")
	}
	b := make([]byte, 16)
	if _, err = rand.Read(b); err != nil {
		return err
	}
	p := &page{app: a, order: order, token: hex.EncodeToString(b)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.handle)
	fmt.Println("Review this update at http://" + listen + "/")
	return (&http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe()
}

func (p *page) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/status.json" && r.URL.Path != "/rollout" {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost {
		p.post(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
		return
	}
	p.mu.Lock()
	state := map[string]any{"busy": p.busy, "phase": p.phase, "failure": p.failure, "results": p.results, "ended": p.ended, "token": p.token}
	busy := p.busy
	p.mu.Unlock()
	if !busy {
		review, err := p.app.Review(p.order)
		if err != nil {
			state["unavailable"] = err.Error()
		} else {
			state["review"], state["hash"], state["pending"] = review, review.Hash(), review.Pending()
		}
	}
	if r.URL.Path == "/status.json" {
		delete(state, "token")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
		return
	}
	if busy {
		w.Header().Set("Refresh", "3")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = Page(w, state)
}

func (p *page) post(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	site := r.Header.Get("Sec-Fetch-Site")
	if r.URL.Path != "/rollout" || r.ParseForm() != nil || r.PostForm.Get("token") != p.token || (site != "" && site != "same-origin") {
		http.Error(w, "Open the review page and use its button.", http.StatusForbidden)
		return
	}
	reason := strings.TrimSpace(r.PostForm.Get("reason"))
	approved := r.PostForm.Get("approved")
	p.mu.Lock()
	if p.busy {
		p.mu.Unlock()
		http.Error(w, "A rollout is already running.", http.StatusConflict)
		return
	}
	// The approval must match what the hub says now, not what an older page showed.
	review, err := p.app.Review(p.order)
	if err != nil || approved == "" || approved != review.Hash() || reason == "" {
		p.mu.Unlock()
		http.Error(w, "The review changed. Open it again.", http.StatusConflict)
		return
	}
	p.busy, p.phase, p.failure, p.results, p.ended = true, "Starting", "", nil, ""
	p.mu.Unlock()
	go func() {
		results, err := p.app.RollOut(review, approved, reason, func(phase string) {
			p.mu.Lock()
			p.phase = phase
			p.mu.Unlock()
		})
		p.mu.Lock()
		defer p.mu.Unlock()
		p.busy, p.results, p.ended = false, results, time.Now().UTC().Format(time.RFC3339)
		if err != nil {
			p.failure = err.Error()
		}
	}()
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
